// Package sources retrouve le dépôt GitHub d'une image (avis de sécurité, notes de release) SANS aucune connaissance
// écrite à la main : aucun nom d'image ni de dépôt dans le code. Les candidats viennent de l'image elle-même (étiquettes,
// nom sur ghcr.io) et de sa description Docker Hub ; un candidat n'est retenu que si GitHub le confirme, par une
// release qui porte la version de l'image. Mêmes entrées, même résultat (ordre fixe, aucun hasard).
package sources

import (
	"fmt"
	"net/url"
	"regexp"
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
	if !ownerRE.MatchString(owner) || !repoRE.MatchString(repo) || repo == "." || repo == ".." {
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

// GetFunc lit l'API GitHub : chemin (`/repos/o/r/releases/tags/v1`) -> code HTTP (0 : réseau) et JSON décodé.
type GetFunc func(path string) (int, any)

// Resolve valide les candidats auprès de GitHub.
//
//   - Certain : le dépôt publie une release dont l'étiquette est la version de l'image (`v1.2.3` ou `1.2.3`).
//     Si plusieurs candidats le sont, celui qui porte le nom de l'image l'emporte (voir sameName) ; à défaut, le premier
//     (source la plus fiable) est retenu au niveau Probable, les autres sont donnés dans Others : jamais d'accélération
//     sur un cas ambigu.
//   - Probable : version inconnue ou absente des releases ; premier candidat qui existe et publie des releases.
//   - None : aucun candidat valide (dépôt absent, ou sans aucune release : dépôt d'empaquetage, par exemple).
//
// Une erreur (réseau, limite de débit, réponse inattendue) n'est pas une réponse : à réessayer plus tard.
func Resolve(get GetFunc, image string, cands []Candidate, version string) (Result, error) {
	var confirmed []Result
	if version != "" {
		for _, c := range cands {
			for _, tag := range tagForms(version) {
				code, body := get("/repos/" + c.Repo + "/releases/tags/" + url.PathEscape(tag))
				if code == 404 {
					continue
				}
				if code != 200 {
					return Result{}, ghError(code)
				}
				confirmed = append(confirmed, Result{Repo: canonical(body, c.Repo), Level: Certain, Source: c.Source})
				break
			}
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
	for _, c := range cands {
		code, body := get("/repos/" + c.Repo + "/releases?per_page=1")
		if code == 404 {
			continue
		}
		if code != 200 {
			return Result{}, ghError(code)
		}
		list, ok := body.([]any)
		if !ok {
			return Result{}, fmt.Errorf("GitHub : réponse inattendue")
		}
		if len(list) == 0 {
			continue // dépôt sans release
		}
		return Result{Repo: canonical(list[0], c.Repo), Level: Probable, Source: c.Source}, nil
	}
	return Result{Level: None}, nil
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

// canonical : nom du dépôt d'après l'adresse de la release (GitHub suit les renommages) ; sinon le candidat.
func canonical(release any, fallback string) string {
	if m, ok := release.(map[string]any); ok {
		if u, ok := m["html_url"].(string); ok {
			if r, ok := GitHubRepo(u); ok {
				return r
			}
		}
	}
	return fallback
}

// GitHubError : GitHub n'a pas répondu (Code 0) ou a répondu autre chose que 200 / 404.
type GitHubError struct{ Code int }

func (e *GitHubError) Error() string {
	if e.Code == 0 {
		return "GitHub injoignable"
	}
	return fmt.Sprintf("GitHub : réponse HTTP %d", e.Code)
}

// Throttled : GitHub injoignable ou limite de débit atteinte (403, 429) ; insister ne servirait à rien.
func (e *GitHubError) Throttled() bool { return e.Code == 0 || e.Code == 403 || e.Code == 429 }

func ghError(code int) error { return &GitHubError{Code: code} }
