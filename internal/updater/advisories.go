package updater

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Failles : ce que la page montre d'un projet (service ou plugin). Trois sources, aucune autre :
// les avis publiés par le dépôt qui touchent la version en cours ; les identifiants (GHSA, CVE) cités par les notes des
// releases plus récentes ; pour un GHSA cité que le dépôt ne publie pas, la base globale de GitHub.

// Délais de la mémoire des avis de la base globale.
const (
	globalReread    = 86400
	globalMissRetry = 86400 // avis non publié (404) : redemandé au plus une fois par jour
	globalKeep      = 30 * 86400
	// maxGlobalLookups borne les requêtes de la base globale par passage : un identifiant au-delà reste « cité »,
	// sans détail, et sera cherché au passage suivant.
	maxGlobalLookups = 40
)

// Sources d'une faille.
const (
	VulnRepo   = "depot"  // avis publié par le dépôt du projet
	VulnGlobal = "global" // avis de la base globale de GitHub, cité par des notes de release
	VulnNotes  = "notes"  // identifiant cité par des notes, sans avis lisible (non publié, ou pas encore cherché)
)

// Vuln est une faille connue d'un projet. Tout texte venu de GitHub est déjà nettoyé et borné.
type Vuln struct {
	ID          string // GHSA-… ("" : seul un CVE est cité)
	Repo        string // VulnRepo : dépôt qui publie l'avis (pour son lien)
	CVE         string
	Sev         string // critical, high, medium, low ("" : inconnue)
	Summary     string // titre d'origine, 200 caractères au plus
	Pkg         string // paquet concerné (base globale seulement)
	Patched     string // première version qui corrige, pour la version en cours ("" : inconnue)
	Source      string // VulnRepo, VulnGlobal ou VulnNotes
	Unpublished bool   // VulnNotes : GitHub ne connaît pas cet avis (404)
	FixedTag    string // étiquette de la release la plus ancienne dont les notes citent l'avis ("" : aucune)
	FixedURL    string // lien de cette release, construit par l'outil
}

// citation : la release dont les notes citent un identifiant.
type citation struct{ Tag, URL string }

// ghsaKey : GHSA-xxxx-xxxx-xxxx en forme canonique (« GHSA » en majuscules, le reste en minuscules), ou "".
func ghsaKey(id string) string {
	id = strings.TrimSpace(id)
	if len(id) < 4 || !strings.EqualFold(id[:4], "GHSA") {
		return ""
	}
	id = "GHSA" + strings.ToLower(id[4:])
	if !textutil.GHSARE.MatchString(id) {
		return ""
	}
	return id
}

var cveKeyRE = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`)

// cveKey : CVE-AAAA-N… en majuscules, ou "".
func cveKey(id string) string {
	id = strings.ToUpper(strings.TrimSpace(id))
	if !cveKeyRE.MatchString(id) {
		return ""
	}
	return id
}

// globalStatus : verdict de la recherche d'un avis dans la base globale.
type globalStatus int

const (
	globalUnknown     globalStatus = iota // pas de réponse lisible (réseau, limite de débit) : redemandé plus tard
	globalFound                           // l'avis existe
	globalUnpublished                     // GitHub répond 404 : avis non publié
)

// globalAdvisory cherche un avis (GHSA) dans la base globale de GitHub : `GET /advisories/<GHSA>`. Mémorisé comme
// les flux : ETag, relu une fois par jour (un avis publié change peu) ; un 404 est gardé un jour. Un échec garde l'ancien
// contenu et réessaie plus tard. Seul un identifiant de forme valide entre dans l'adresse.
func (u *Updater) globalAdvisory(id string) (textutil.Advisory, globalStatus) {
	if id = ghsaKey(id); id == "" {
		return textutil.Advisory{}, globalUnknown
	}
	cache := u.state.GlobalAdvisories
	rec := cache[id]
	if rec == nil {
		rec = &state.Feed[textutil.Advisory]{}
	}
	now := u.now()
	result := func(r *state.Feed[textutil.Advisory]) (textutil.Advisory, globalStatus) {
		switch {
		case r.Ok && len(r.Items) == 1:
			return r.Items[0], globalFound
		case r.Err == 404:
			return textutil.Advisory{}, globalUnpublished
		}
		return textutil.Advisory{}, globalUnknown
	}
	age := now - rec.Fetched
	switch {
	case rec.Ok && age < globalReread:
		return result(rec)
	case rec.Err == 404 && age < globalMissRetry:
		return result(rec)
	case rec.Tried != 0 && now-rec.Tried < githubRetry:
		return result(rec) // limite de débit : on n'insiste pas
	case !u.mayAsk():
		return result(rec) // à la prochaine vérification
	}
	etag := ""
	if rec.Ok {
		etag = rec.Etag
	}
	code, body, newEtag := u.askGithub("/advisories/"+id, etag)
	switch {
	case code == 304 && rec.Ok:
		rec.Fetched, rec.Tried = now, 0
	case code == 200:
		adv, ok := textutil.CompactGlobalAdvisory(body)
		if ok && adv.ID == id {
			rec = &state.Feed[textutil.Advisory]{Ok: true, Fetched: now, Etag: newEtag, Items: []textutil.Advisory{adv}}
			break
		}
		u.log(fmt.Sprintf("  base globale d'avis : réponse illisible pour %s", id))
		cp := *rec
		cp.Fetched, cp.Err = now, 0
		rec = &cp
	case code == 404:
		rec = &state.Feed[textutil.Advisory]{Fetched: now, Err: 404, Items: []textutil.Advisory{}}
	default:
		// échec (réseau, limite de débit) : l'ancien contenu est gardé, on réessaie plus tard
		if rec.Err == 0 && !rec.Ok {
			u.log(fmt.Sprintf("  base globale d'avis : %s injoignable (HTTP %d) ; réessai plus tard", id, code))
		}
		cp := *rec
		cp.Tried = now
		if cp.Items == nil {
			cp.Items = []textutil.Advisory{}
		}
		if !cp.Ok {
			cp.Fetched = now // jamais lu : la date sert à l'oubli (pruneGlobal)
			if cp.Err != 404 {
				cp.Err = code
			}
		}
		rec = &cp
	}
	cache[id] = rec
	return result(rec)
}

// pruneGlobal oublie les avis de la base globale que plus aucune note ne cite (ni relus depuis 30 jours).
func (u *Updater) pruneGlobal() {
	horizon := u.now() - globalKeep
	for k, f := range u.state.GlobalAdvisories {
		if f.Fetched < horizon {
			delete(u.state.GlobalAdvisories, k)
		}
	}
}

// citedIn range, pour chaque identifiant (GHSA ou CVE, en forme canonique) cité par un motif fort des releases données
// (de la plus ancienne à la plus récente), la première release qui le cite : c'est celle qui le corrige.
func citedIn(releases []textutil.Release, urlOf func(tag string) string) map[string]citation {
	out := map[string]citation{}
	for _, r := range releases {
		for _, h := range r.Hits {
			if h.W {
				continue
			}
			key := ""
			switch h.K {
			case "GHSA":
				key = ghsaKey(h.T)
			case "CVE":
				key = cveKey(h.T)
			}
			if key == "" {
				continue
			}
			if _, dup := out[key]; !dup {
				out[key] = citation{Tag: r.Tag, URL: urlOf(r.Tag)}
			}
		}
	}
	return out
}

// vulnsOf donne les failles d'un projet pour sa version en cours (forme X.Y.Z). Pas de filtre de date ni de gravité :
// la page montre tout ce qui touche la version, même un vieil avis. Les avis du dépôt qui ne touchent pas la version,
// retirés ou à la plage illisible, ne sont pas des failles (et ne sont pas cherchés dans la base globale non plus).
func (u *Updater) vulnsOf(repos []string, current string, cited map[string]citation) []Vuln {
	var out []Vuln
	known := map[string]bool{} // tout avis du dépôt, touchant ou non : jamais cherché dans la base globale
	for _, repo := range repos {
		for _, a := range u.advisories(repo) {
			known[strings.ToLower(a.ID)] = true
			if a.CVE != "" {
				known[strings.ToLower(a.CVE)] = true
			}
			if a.Withdrawn || affects(a, current) != triTrue {
				continue
			}
			v := Vuln{ID: a.ID, CVE: a.CVE, Sev: a.Sev, Summary: a.Summary, Patched: a.PatchedFor(current), Source: VulnRepo, Repo: repo}
			v.fix(cited)
			out = append(out, v)
		}
	}
	keys := make([]string, 0, len(cited))
	for k := range cited {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	lookups := 0
	for _, key := range keys {
		if known[strings.ToLower(key)] || citedAsCVEOf(out, key) {
			continue
		}
		c := cited[key]
		if cve := cveKey(key); cve != "" {
			out = append(out, Vuln{CVE: cve, Source: VulnNotes, FixedTag: c.Tag, FixedURL: c.URL})
			continue
		}
		v := Vuln{ID: key, Source: VulnNotes, FixedTag: c.Tag, FixedURL: c.URL}
		if lookups < maxGlobalLookups {
			lookups++
			switch adv, status := u.globalAdvisory(key); status {
			case globalFound:
				if adv.Withdrawn {
					continue
				}
				v.CVE, v.Sev, v.Summary, v.Pkg, v.Source = adv.CVE, adv.Sev, adv.Summary, adv.Pkg, VulnGlobal
			case globalUnpublished:
				v.Unpublished = true
			}
		}
		out = append(out, v)
	}
	return out
}

// citedAsCVEOf : un CVE cité est déjà couvert quand un avis du dépôt le porte (même faille, deux identifiants).
func citedAsCVEOf(vulns []Vuln, key string) bool {
	for _, v := range vulns {
		if strings.EqualFold(v.CVE, key) || strings.EqualFold(v.ID, key) {
			return true
		}
	}
	return false
}

// fix complète une faille du dépôt avec la release dont les notes la citent (par GHSA, à défaut par CVE).
func (v *Vuln) fix(cited map[string]citation) {
	for _, key := range []string{ghsaKey(v.ID), cveKey(v.CVE)} {
		if c, ok := cited[key]; ok && key != "" {
			v.FixedTag, v.FixedURL = c.Tag, c.URL
			return
		}
	}
}
