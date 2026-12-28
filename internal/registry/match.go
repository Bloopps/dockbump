package registry

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// ErrNoMatch : aucune étiquette versionnée ne porte cette empreinte (construction `main`, version reconstruite sous la
// même étiquette, étiquettes trop anciennes…). C'est une réponse définitive pour cette empreinte, pas une panne.
var ErrNoMatch = errors.New("aucun tag versionné ne porte cette empreinte")

// Match est une version retrouvée : la version (sans variante, telle qu'écrite : « v1.8.1 », « 2.45.5 ») et
// l'étiquette du registre qui la porte (« 0.21.2-alpine »).
type Match struct {
	Version string
	Tag     string
}

// versionTagRE : étiquette versionnée, avec une variante éventuelle (« v1.8.1 », « 2.45 », « 0.21.2-alpine »).
var versionTagRE = regexp.MustCompile(`^(v?)([0-9]{1,9}(?:\.[0-9]{1,9}){0,2})(?:-([A-Za-z0-9][A-Za-z0-9_.-]{0,63}))?$`)

// pattern : étiquettes versionnées qu'une étiquette (souvent flottante) peut désigner.
type pattern struct {
	prefix  []int  // composantes imposées (« 1 » → [1], « v3.6 » → [3 6]) ; vide : toutes
	variant string // variante imposée (« alpine ») ; "" : aucune
}

// patternOf : « latest », « main » → toute version sans variante ; « alpine » → toute version « -alpine » ;
// « 1 », « v3.6 », « 18-alpine » → versions de cette branche ; « v1.8.1 » → cette version exactement.
func patternOf(tag string) pattern {
	if m := versionTagRE.FindStringSubmatch(tag); m != nil {
		return pattern{prefix: numbers(m[2]), variant: m[3]}
	}
	head, rest, _ := strings.Cut(tag, "-")
	if textutil.IsFloating(head) {
		return pattern{variant: rest}
	}
	return pattern{variant: tag}
}

// TagVersion : version complète (X.Y.Z) portée par le nom d'une étiquette, sans sa variante (« v1.8.1 » → « v1.8.1 »,
// « 0.21.2-alpine » → « 0.21.2 ») ; "" pour une étiquette flottante ou incomplète (« latest », « 1 », « v3.6 »).
func TagVersion(tag string) string {
	m := versionTagRE.FindStringSubmatch(tag)
	if m == nil || strings.Count(m[2], ".") != 2 {
		return ""
	}
	return m[1] + m[2]
}

// Formes d'une étiquette de version, de la plus précise à la moins précise.
const (
	TagFull  = "full"  // X.Y.Z, avec ou sans « v » et variante : ne bougera jamais
	TagMinor = "minor" // X.Y : suit les correctifs de la branche
	TagMajor = "major" // N : suit la branche de la majeure
)

// TagForm donne la forme d'une étiquette de version ; "" pour une étiquette flottante (« latest », « main »…) ou
// qui n'est pas une version.
func TagForm(tag string) string {
	m := versionTagRE.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	switch strings.Count(m[2], ".") {
	case 2:
		return TagFull
	case 1:
		return TagMinor
	}
	return TagMajor
}

// NextTags : les étiquettes à essayer à la place de tag pour prendre la version d'une release : même forme (X.Y.Z, X.Y ou N) et
// même variante, d'abord avec ou sans « v » comme aujourd'hui, puis l'inverse. Une release et son image n'ont pas toujours le
// même « v » (release v3.10.0, image 3.10.0) : seul le registre dit laquelle existe. nil : rien de sûr à proposer.
func NextTags(tag, release string) []string {
	m, r := versionTagRE.FindStringSubmatch(tag), versionTagRE.FindStringSubmatch(release)
	if m == nil || r == nil || r[3] != "" {
		return nil
	}
	parts, n := strings.Split(r[2], "."), strings.Count(m[2], ".")+1
	if len(parts) < n {
		return nil
	}
	next := strings.Join(parts[:n], ".")
	if m[3] != "" {
		next += "-" + m[3]
	}
	if m[1] == "" {
		return []string{next, "v" + next}
	}
	return []string{"v" + next, next}
}

// FullTag : l'étiquette complète d'une release, écrite comme tag (« v4 », 4.0.1 → « v4.0.1 » ; « 18-alpine », 18.6 →
// « 18.6-alpine »). "" : l'une des deux est illisible.
func FullTag(tag, release string) string {
	m, r := versionTagRE.FindStringSubmatch(tag), versionTagRE.FindStringSubmatch(release)
	if m == nil || r == nil || r[3] != "" {
		return ""
	}
	if m[3] != "" {
		return m[1] + r[2] + "-" + m[3]
	}
	return m[1] + r[2]
}

func numbers(s string) []int {
	var out []int
	for _, p := range strings.Split(s, ".") {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
}

// candidate est une étiquette versionnée compatible avec le motif.
type candidate struct {
	tag     string
	version string // sans variante
	nums    []int
}

// accept dit si l'étiquette est une version (deux composantes au moins) compatible avec le motif.
func (p pattern) accept(tag string) (candidate, bool) {
	m := versionTagRE.FindStringSubmatch(tag)
	if m == nil || m[3] != p.variant {
		return candidate{}, false
	}
	nums := numbers(m[2])
	if len(nums) < 2 || len(nums) < len(p.prefix) {
		return candidate{}, false
	}
	for i, n := range p.prefix {
		if nums[i] != n {
			return candidate{}, false
		}
	}
	return candidate{tag: tag, version: m[1] + m[2], nums: nums}, true
}

// better : a avant b — version plus haute ; à égalité, la plus précise (« 2.45.5 » avant « 2.45 »).
func better(a, b candidate) bool {
	for i := 0; i < 3; i++ {
		x, y := at(a.nums, i), at(b.nums, i)
		if x != y {
			return x > y
		}
	}
	return len(a.nums) > len(b.nums)
}

func at(n []int, i int) int {
	if i < len(n) {
		return n[i]
	}
	return 0
}

func sortCandidates(c []candidate) {
	slices.SortStableFunc(c, func(a, b candidate) int {
		switch {
		case better(a, b):
			return -1
		case better(b, a):
			return 1
		}
		return 0
	})
}

// VersionOf retrouve la version d'une image d'après son empreinte : l'étiquette versionnée du même dépôt, compatible
// avec l'étiquette de la référence (même branche, même variante), qui porte la même empreinte sur le registre.
//
// Docker Hub : une requête à son API donne étiquettes et empreintes ; l'étiquette retenue est ensuite **confirmée par
// le registre** (HEAD), qui fait foi. Autres registres (ou Docker Hub injoignable) : liste des étiquettes, de la plus
// récente à la plus ancienne, HEAD jusqu'à la correspondance (MaxProbes au plus). Aucune image n'est téléchargée.
//
// ErrNoMatch : aucune étiquette ne correspond (réponse définitive). Autre erreur : panne (réseau, refus), à réessayer.
func (c *Client) VersionOf(image, digest string) (Match, error) {
	r, ok := ParseRef(image)
	if !ok {
		return Match{}, fmt.Errorf("référence d'image illisible")
	}
	if !digestRE.MatchString(digest) {
		return Match{}, fmt.Errorf("empreinte invalide")
	}
	p := patternOf(r.Tag)
	if r.Host == "docker.io" {
		m, err := c.hubMatch(r, p, digest)
		if err == nil || errors.Is(err, ErrNoMatch) {
			return m, err
		}
		// Docker Hub (le site) injoignable : le registre lui-même répond peut-être.
	}
	tags, err := c.Tags(r)
	if err != nil {
		return Match{}, err
	}
	var cands []candidate
	for _, t := range tags {
		if cand, ok := p.accept(t); ok {
			cands = append(cands, cand)
		}
	}
	sortCandidates(cands)
	if len(cands) > MaxProbes {
		cands = cands[:MaxProbes]
	}
	for _, cand := range cands {
		d, err := c.Digest(r, cand.tag)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return Match{}, err
		}
		if d == digest {
			return Match{Version: cand.version, Tag: cand.tag}, nil
		}
	}
	return Match{}, ErrNoMatch
}

// hubMatch : étiquettes Docker Hub de même empreinte, la meilleure confirmée par le registre.
func (c *Client) hubMatch(r Ref, p pattern, digest string) (Match, error) {
	tags, err := c.hubTags(r)
	if err != nil {
		return Match{}, err
	}
	var cands []candidate
	for _, t := range tags {
		if t.Digest != digest {
			continue
		}
		if cand, ok := p.accept(t.Name); ok {
			cands = append(cands, cand)
		}
	}
	sortCandidates(cands)
	for i, cand := range cands {
		if i >= 3 {
			break
		}
		d, err := c.Digest(r, cand.tag)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return Match{}, err
		}
		if d == digest { // le registre confirme : Docker Hub (le site) ne fait pas foi à lui seul
			return Match{Version: cand.version, Tag: cand.tag}, nil
		}
	}
	return Match{}, ErrNoMatch
}
