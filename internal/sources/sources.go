// Package sources retrouve le dépôt GitHub d'une image (avis de sécurité, notes de release) SANS aucune connaissance
// écrite à la main : aucun nom d'image ni de dépôt dans le code. Les candidats viennent de l'image elle-même (étiquettes,
// nom sur ghcr.io) et de sa description Docker Hub ; un candidat n'est retenu que si GitHub le confirme, par une
// release qui porte la version de l'image. Mêmes entrées, même résultat (ordre fixe, aucun hasard).
package sources

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// Level est le niveau de confiance d'un dépôt détecté.
type Level string

// Niveaux : Certain permet le raccourci du délai de sécurité ; Probable, les alertes seulement ; None, rien.
const (
	Certain  Level = "certain"
	Probable Level = "probable"
	None     Level = "aucun"
)

// Sources des candidats, dans l'ordre de fiabilité (c'est aussi l'ordre d'examen).
const (
	FromOCILabel    = "étiquette de l'image"
	FromSchemaLabel = "étiquette label-schema de l'image"
	FromGHCR        = "nom de l'image sur ghcr.io"
	FromHub         = "description Docker Hub"
)

// Bornes : candidats examinés, liens retenus dans une description.
const (
	MaxCandidates = 5
	MaxHubLinks   = 3
)

// Candidate est un dépôt proposé par une source.
type Candidate struct {
	Repo   string // propriétaire/dépôt
	Source string
}

var (
	ownerRE   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	repoRE    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	hubLinkRE = regexp.MustCompile(`(?i)github\.com/([A-Za-z0-9-]{1,39})/([A-Za-z0-9_.-]{1,100})`)
)

// reserved : premiers mots d'une adresse que GitHub garde pour ses propres pages (images jointes, parrainages, organisations…).
// Aucun compte ne peut porter ces noms : ce qui suit n'est jamais un dépôt.
var reserved = []string{"apps", "collections", "features", "marketplace", "orgs", "settings", "sponsors", "stars", "topics",
	"user-attachments", "users"}

// GitHubRepo extrait « propriétaire/dépôt » d'une adresse GitHub (`https://github.com/o/r`, `…/r.git`,
// `git@github.com:o/r.git`, `github.com/o/r/tree/main`…). false si ce n'est pas un dépôt GitHub.
func GitHubRepo(s string) (string, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "git+")
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if strings.HasPrefix(strings.ToLower(s), "git@github.com:") {
		s = "github.com/" + s[len("git@github.com:"):]
	}
	s = strings.TrimPrefix(s, "www.")
	const host = "github.com/"
	if len(s) <= len(host) || !strings.EqualFold(s[:len(host)], host) {
		return "", false
	}
	parts := strings.Split(strings.Trim(s[len(host):], "/"), "/")
	if len(parts) < 2 {
		return "", false
	}
	return check(parts[0], parts[1])
}

func check(owner, repo string) (string, bool) {
	repo = strings.TrimSuffix(strings.TrimRight(repo, "."), ".git")
	if !ownerRE.MatchString(owner) || !repoRE.MatchString(repo) || repo == "." || repo == ".." || slices.Contains(reserved, strings.ToLower(owner)) {
		return "", false
	}
	return owner + "/" + repo, true
}

// Candidates rassemble les candidats dans l'ordre fixe : étiquette OCI `org.opencontainers.image.source`, étiquette
// `org.label-schema.vcs-url`, nom de l'image sur ghcr.io (`ghcr.io/o/r` → `o/r`), puis les liens GitHub de la
// description Docker Hub (les plus cités d'abord, puis par ordre d'apparition ; MaxHubLinks au plus). Sans doublon
// (casse ignorée), MaxCandidates au plus.
func Candidates(labels map[string]string, image, hubText string) []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	add := func(repo, source string) bool {
		key := strings.ToLower(repo)
		if repo == "" || seen[key] || len(out) >= MaxCandidates {
			return false
		}
		seen[key] = true
		out = append(out, Candidate{repo, source})
		return true
	}
	if r, ok := GitHubRepo(labels["org.opencontainers.image.source"]); ok {
		add(r, FromOCILabel)
	}
	if r, ok := GitHubRepo(labels["org.label-schema.vcs-url"]); ok {
		add(r, FromSchemaLabel)
	}
	if r, ok := ghcrRepo(image); ok {
		add(r, FromGHCR)
	}
	hub := 0
	for _, r := range hubLinks(hubText) {
		if hub == MaxHubLinks {
			break
		}
		if add(r, FromHub) {
			hub++
		}
	}
	return out
}

// ghcrRepo : `ghcr.io/propriétaire/nom[/…][:étiquette]` → `propriétaire/nom`.
func ghcrRepo(image string) (string, bool) {
	image = strings.TrimSpace(image)
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	if !strings.HasPrefix(strings.ToLower(image), "ghcr.io/") {
		return "", false
	}
	parts := strings.Split(image[len("ghcr.io/"):], "/")
	if len(parts) < 2 {
		return "", false
	}
	name := parts[1]
	if len(parts) == 2 {
		name, _, _ = strings.Cut(name, ":")
	}
	return check(parts[0], name)
}

// hubLinks : dépôts GitHub cités par une description, les plus cités d'abord (puis par ordre d'apparition). Candidates
// n'en garde que MaxHubLinks, une fois écartés ceux déjà proposés par l'image.
func hubLinks(text string) []string {
	type link struct {
		repo         string
		count, first int
	}
	byKey := map[string]*link{}
	var order []*link
	for i, m := range hubLinkRE.FindAllStringSubmatch(text, 200) {
		r, ok := check(m[1], m[2])
		if !ok {
			continue
		}
		key := strings.ToLower(r)
		if l, ok := byKey[key]; ok {
			l.count++
			continue
		}
		l := &link{repo: r, count: 1, first: i}
		byKey[key] = l
		order = append(order, l)
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].count != order[j].count {
			return order[i].count > order[j].count
		}
		return order[i].first < order[j].first
	})
	out := make([]string, len(order))
	for i, l := range order {
		out[i] = l.repo
	}
	return out
}

// Result est le dépôt retenu.
type Result struct {
	Repo   string // propriétaire/dépôt, nom canonique donné par GitHub (renommage suivi) ; "" si aucun
	Level  Level
	Source string   // source du candidat retenu
	Others []string // autres candidats confirmés eux aussi (ambiguïté : le niveau tombe à Probable)
}

// Listing : les dernières releases d'un dépôt. Vide : le dépôt n'existe pas, ou n'en publie aucune.
type Listing struct {
	Repo string   // nom canonique donné par GitHub (renommage suivi)
	Tags []string // leurs étiquettes, telles qu'écrites, sans les brouillons
	More bool     // il peut y en avoir de plus anciennes
}

// Reader lit GitHub. Une erreur (réseau, limite de requêtes, réponse inattendue) n'est pas une réponse : à réessayer plus tard.
type Reader interface {
	// Latest donne les dernières releases d'un dépôt.
	Latest(repo string) (Listing, error)
	// Tagged cherche une release par son étiquette, même ancienne, et donne le nom canonique du dépôt. "" : elle n'existe pas.
	Tagged(repo, tag string) (string, error)
}

// Resolve valide les candidats auprès de GitHub.
//
//   - Certain : le dépôt publie une release dont l'étiquette est la version de l'image (`v1.2.3` ou `1.2.3`).
//     Si plusieurs candidats le sont, celui qui porte le nom de l'image l'emporte (voir sameName) ; à défaut, le premier
//     (source la plus fiable) est retenu au niveau Probable, les autres sont donnés dans Others : jamais d'accélération
//     sur un cas ambigu. Tous les candidats sont donc examinés, même quand le premier convient.
//   - Probable : version inconnue ou absente des releases ; premier candidat qui existe et publie des releases.
//   - None : aucun candidat valide (dépôt absent, ou sans aucune release : dépôt d'empaquetage, par exemple).
//
// Une erreur de gh arrête la recherche et est rendue telle quelle.
func Resolve(gh Reader, image string, cands []Candidate, version string) (Result, error) {
	var confirmed []Result
	fallback := Result{Level: None}
	for _, c := range cands {
		l, err := gh.Latest(c.Repo)
		if err != nil {
			return Result{}, err
		}
		if len(l.Tags) == 0 && !l.More {
			continue
		}
		if fallback.Level == None {
			fallback = Result{Repo: l.Repo, Level: Probable, Source: c.Source}
		}
		if version == "" {
			break // rien à confirmer : les candidats suivants n'y changeraient rien
		}
		repo, err := publishes(gh, l, version)
		if err != nil {
			return Result{}, err
		}
		if repo != "" {
			confirmed = append(confirmed, Result{Repo: repo, Level: Certain, Source: c.Source})
		}
	}
	if r, ok := sameName(confirmed, image); ok {
		return r, nil
	}
	if len(confirmed) > 0 {
		r := confirmed[0]
		for _, o := range confirmed[1:] {
			if !strings.EqualFold(o.Repo, r.Repo) {
				r.Others = append(r.Others, o.Repo)
			}
		}
		if len(r.Others) > 0 {
			r.Level = Probable
		}
		return r, nil
	}
	return fallback, nil
}

// publishes donne le nom du dépôt s'il a publié une release pour cette version de l'image, sinon "". La liste déjà lue répond presque
// toujours ; une version plus ancienne est demandée par son étiquette.
func publishes(gh Reader, l Listing, version string) (string, error) {
	forms := tagForms(version)
	if slices.ContainsFunc(forms, func(tag string) bool { return slices.Contains(l.Tags, tag) }) {
		return l.Repo, nil
	}
	if !l.More {
		return "", nil
	}
	for _, tag := range forms {
		if repo, err := gh.Tagged(l.Repo, tag); repo != "" || err != nil {
			return repo, err
		}
	}
	return "", nil
}

// sameName départage plusieurs dépôts qui publient tous la version de l'image, par hasard : l'image « acme/agent » vient de
// « acme/agent », pas de « acme/serveur » que sa description cite aussi. Seulement entre dépôts d'un même propriétaire : celui
// d'un autre peut être le vrai logiciel, que l'image ne fait que ré-emballer sous les mêmes numéros. Et jamais contre un dépôt
// que l'image désigne elle-même dans ses étiquettes.
func sameName(confirmed []Result, image string) (Result, bool) {
	want := imageRepo(image)
	owner, _, _ := strings.Cut(want, "/")
	var found *Result
	for i, r := range confirmed {
		o, _, _ := strings.Cut(r.Repo, "/")
		switch {
		case want != "" && strings.EqualFold(r.Repo, want):
			if found == nil {
				found = &confirmed[i]
			}
		case !strings.EqualFold(o, owner), r.Source == FromOCILabel, r.Source == FromSchemaLabel:
			return Result{}, false
		}
	}
	if found == nil {
		return Result{}, false
	}
	return *found, true
}

// imageRepo : « propriétaire/nom » d'une image, sans registre, étiquette ni empreinte ; "" si elle n'a pas cette forme
// (« traefik », « registre.example/a/b/c »).
func imageRepo(image string) string {
	name, _, _ := textutil.SplitRef(strings.TrimSpace(image))
	parts := strings.Split(name, "/")
	if len(parts) > 1 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		parts = parts[1:]
	}
	if len(parts) != 2 {
		return ""
	}
	return strings.Join(parts, "/")
}

// coreRE : numéro « X.Y[.Z…] » suivi d'un suffixe de variante (`0.21.2-alpine` → `0.21.2`).
var coreRE = regexp.MustCompile(`^v?([0-9]+(?:\.[0-9]+)+)[-+_].+$`)

// tagForms : la version telle qu'écrite d'abord, puis avec ou sans « v » ; si elle porte un suffixe de variante,
// le numéro seul ensuite (une image `-alpine` reprend l'étiquette de la release sans le suffixe).
func tagForms(version string) []string {
	v := strings.TrimSpace(version)
	base := strings.TrimPrefix(v, "v")
	forms := []string{base, "v" + base}
	if strings.HasPrefix(v, "v") {
		forms = []string{v, base}
	}
	if m := coreRE.FindStringSubmatch(v); m != nil {
		forms = append(forms, m[1], "v"+m[1])
	}
	return forms
}
