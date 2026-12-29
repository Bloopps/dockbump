package textutil

import (
	"regexp"
	"strings"
	"time"
)

var (
	// GHSARE reconnaît un identifiant d'avis GitHub.
	GHSARE = regexp.MustCompile(`^GHSA(-[23456789cfghjmpqrvwx]{4}){3}$`)
	cveRE  = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`)
	// TagRE borne les étiquettes de release acceptées.
	TagRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,79}$`)
)

// Advisory est un avis GitHub réduit aux champs utiles, tel qu'il est mémorisé dans l'état. Les champs sont
// dans l'ordre alphabétique de leurs clés JSON.
type Advisory struct {
	CVE string `json:"cve"`
	ID  string `json:"id"`
	// Patched : première version corrigée de chaque plage de Ranges, dans le même ordre (« » : inconnue). Une
	// seule valeur serait fausse quand l'avis touche plusieurs branches (go-jose : 4.0.1, 3.0.3, 2.6.3). Omis
	// quand aucune plage n'en donne.
	Patched []string `json:"patched,omitempty"`
	// Pkg : paquet concerné (avis de la base globale seulement, omis sinon).
	Pkg       string   `json:"pkg,omitempty"`
	Pub       int64    `json:"pub"`
	Ranges    []string `json:"ranges"`
	Sev       string   `json:"sev"`
	Summary   string   `json:"summary"`
	Withdrawn bool     `json:"withdrawn"`
}

// PatchedFor : première version corrigée de la plage qui contient `version`, ou "". Plusieurs plages la contiennent
// (avis qui couvre plusieurs paquets dont les numéros se recoupent) avec des versions différentes, ou aucune n'en
// donne : "", jamais une version devinée.
func (a Advisory) PatchedFor(version string) string {
	found := ""
	for i, rng := range a.Ranges {
		if in, err := InRange(version, rng); err != nil || !in {
			continue
		}
		p := ""
		if i < len(a.Patched) {
			p = a.Patched[i]
		}
		if p == "" || (found != "" && found != p) {
			return ""
		}
		found = p
	}
	return found
}

// TrimContradictions : l'avis, où chaque plage qui se contredit s'arrête à sa version corrigée. latest : plus haute
// release stable publiée par le dépôt (X.Y.Z), "" si inconnue (rien ne change).
//
// Une plage se contredit quand elle dit touchées à la fois sa propre version corrigée et la dernière release, alors
// que cette version corrigée est déjà sortie. Cas réel : « >= 0.9.0, <= 1.19.0 », corrigé en 0.20.0, pour un logiciel
// en 0.21.2 (faute de frappe dans la plage : toutes les versions seraient touchées malgré le correctif). La plage
// devient « >= 0.9.0, <= 1.19.0, < 0.20.0 ». Dans tout autre cas la plage écrite fait foi : dernière release inconnue,
// version corrigée pas encore sortie ou illisible, plage qui ne la contient pas (une régression).
func (a Advisory) TrimContradictions(latest string) Advisory {
	last, ok := ParseVersion(latest)
	if !ok {
		return a
	}
	var ranges []string
	for i, rng := range a.Ranges {
		if i >= len(a.Patched) {
			break
		}
		fix, ok := ParseVersion(a.Patched[i])
		if !ok || fix.Compare(last) > 0 {
			continue
		}
		inFix, err1 := InRange(a.Patched[i], rng)
		inLast, err2 := InRange(latest, rng)
		if err1 != nil || err2 != nil || !inFix || !inLast {
			continue
		}
		if ranges == nil {
			ranges = append([]string(nil), a.Ranges...) // jamais la liste du cache
		}
		ranges[i] = rng + ", < " + a.Patched[i]
	}
	if ranges != nil {
		a.Ranges = ranges
	}
	return a
}

// Release est une release GitHub réduite aux champs utiles (la note elle-même n'est pas conservée).
type Release struct {
	// Breaking : première ligne de la note qui annonce une rupture (BreakingLine), omise s'il n'y en a pas.
	Breaking string `json:"breaking,omitempty"`
	Draft    bool   `json:"draft"`
	Hits     []Hit  `json:"hits"`
	Pre      bool   `json:"pre"`
	Pub      int64  `json:"pub"`
	Tag      string `json:"tag"`
}

// isoLayouts : formes ISO 8601 acceptées pour les dates GitHub (le « Z » final est lu comme +00:00).
var isoLayouts = []string{
	"2006-01-02T15:04:05Z07:00", "2006-01-02 15:04:05Z07:00", "2006-01-02T15:04:05-0700", "2006-01-02 15:04:05-0700",
	"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02",
}

// ParseISO lit une date ISO 8601 et renvoie son instant (secondes depuis 1970). Une date sans fuseau est lue
// en heure locale, comme `datetime.fromisoformat(...).timestamp()` en Python.
func ParseISO(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range isoLayouts {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.Unix(), true
		}
	}
	return 0, false
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// CompactAdvisory réduit un avis GitHub d'un dépôt (JSON décodé) aux champs utiles ; false si inutilisable.
func CompactAdvisory(a any) (Advisory, bool) { return compactAdvisory(a, false) }

// CompactGlobalAdvisory réduit un avis de la base globale de GitHub (`GET /advisories/<GHSA>`) : mêmes champs, plus le
// paquet concerné.
func CompactGlobalAdvisory(a any) (Advisory, bool) { return compactAdvisory(a, true) }

// patchedPkgRE : forme d'un nom de paquet gardé (nom Go, npm, PyPI, Maven…), borné.
var patchedPkgRE = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9@._/:+-]{0,99}$`)

// patchedVersion lit la version corrigée d'une plage : « v4.1.7 », « 4.0.1 », « >= 0.20.0 » (forme des avis d'un
// dépôt) ; "" si illisible (la base de GitHub accepte du texte libre : on ne devine pas).
func patchedVersion(s string) string {
	s = strings.TrimSpace(s)
	if rest, found := strings.CutPrefix(s, ">="); found {
		s = strings.TrimSpace(rest)
	}
	if _, ok := ParseReleaseVersion(s); !ok {
		return ""
	}
	return strings.TrimPrefix(s, "v")
}

// patchedVersions lit les versions corrigées d'une plage : une seule, ou une par branche (« 9.0.2, 8.1.6, 8.0.7 »).
// Une seule valeur illisible, et rien n'est lu : la liste dirait autre chose que ce qu'on en garde.
func patchedVersions(v any) []string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > maxBranches {
		return nil
	}
	for i, p := range parts {
		if parts[i] = patchedVersion(p); parts[i] == "" {
			return nil
		}
	}
	return parts
}

func compactAdvisory(a any, global bool) (Advisory, bool) {
	m, ok := asMap(a)
	if !ok {
		return Advisory{}, false
	}
	ghsa := PyStr(m["ghsa_id"])
	if !GHSARE.MatchString(ghsa) {
		return Advisory{}, false
	}
	pub, ok := ParseISO(strings.ReplaceAll(pubString(m["published_at"]), "Z", "+00:00"))
	if !ok {
		return Advisory{}, false
	}
	ranges := []string{}
	var patched []string
	pkg, anyPatched := "", false
	if vulns, ok := m["vulnerabilities"].([]any); ok {
		for _, v := range vulns {
			if vm, ok := asMap(v); ok {
				if r, ok := vm["vulnerable_version_range"].(string); ok && strings.TrimSpace(r) != "" {
					// avis d'un dépôt : « patched_versions » ; base globale : « first_patched_version »
					fixes := patchedVersions(vm["first_patched_version"])
					if fixes == nil {
						fixes = patchedVersions(vm["patched_versions"])
					}
					rs, ps := splitBranches(strings.TrimSpace(r), fixes)
					ranges, patched = append(ranges, rs...), append(patched, ps...)
					anyPatched = anyPatched || fixes != nil
				}
				if pm, ok := asMap(vm["package"]); ok && pkg == "" {
					if name, ok := pm["name"].(string); ok && patchedPkgRE.MatchString(name) {
						pkg = name
					}
				}
			}
		}
	}
	if !anyPatched {
		patched = nil
	}
	if !global {
		pkg = ""
	}
	cve := PyStr(m["cve_id"])
	if !cveRE.MatchString(cve) {
		cve = ""
	}
	return Advisory{
		ID: ghsa, CVE: cve, Sev: strings.ToLower(PyStr(m["severity"])), Pub: pub, Ranges: ranges, Patched: patched, Pkg: pkg,
		Summary: CleanValue(m["summary"], 200), Withdrawn: Truthy(m["withdrawn_at"]),
	}, true
}

// pubString reproduit `str(valeur)` d'une date absente (« None » : illisible) ou textuelle.
func pubString(v any) string {
	if v == nil {
		return "None"
	}
	return PyStr(v)
}

// CompactRelease réduit une release GitHub (JSON décodé) aux champs utiles ; false si inutilisable.
func CompactRelease(r any) (Release, bool) {
	m, ok := asMap(r)
	if !ok {
		return Release{}, false
	}
	tag, ok := m["tag_name"].(string)
	if !ok || !TagRE.MatchString(tag) {
		return Release{}, false
	}
	date := m["published_at"]
	if !Truthy(date) {
		date = m["created_at"]
	}
	pub, ok := ParseISO(strings.ReplaceAll(pubString(date), "Z", "+00:00"))
	if !ok {
		pub = 0
	}
	body, _ := m["body"].(string)
	hits := ScanNotes(body)
	if hits == nil {
		hits = []Hit{}
	}
	return Release{Tag: tag, Pub: pub, Draft: Truthy(m["draft"]), Pre: Truthy(m["prerelease"]), Hits: hits, Breaking: BreakingLine(body)}, true
}
