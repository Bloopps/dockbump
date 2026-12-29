package textutil

import (
	"fmt"
	"slices"
	"strings"
)

// Un projet qui entretient plusieurs branches X.Y écrit souvent un avis en une seule ligne, avec une valeur par branche :
//
//	touchées : « <= 9.0.1 »                      corrigées : « 9.0.2, 8.1.6, 8.0.7 »
//	touchées : « <= 9.1.0, <= 9.0.4, <= 8.1.8 »  corrigées : « 9.1.1, 9.0.5, 8.1.9 »
//
// Lue telle quelle, la première dit touchée une 8.1.10 corrigée depuis longtemps ; la seconde (contraintes liées par ET)
// dit saine une 9.0.2 qui est touchée. splitBranches en fait une plage par branche, que tout le reste sait déjà lire.

// maxBranches borne le nombre de branches lues dans une ligne d'avis (texte venu de l'extérieur).
const maxBranches = 20

// branch : la valeur d'une branche X.Y, version corrigée ou dernière version touchée.
type branch struct {
	v    Version
	text string
}

// splitBranches découpe une plage et ses versions corrigées en une plage par branche, dans le même ordre. Une version d'une branche
// absente de la liste (une 8.2 quand 8.1 et 9.0 sont corrigées) reste touchée jusqu'au correctif suivant. Sans valeurs multiples,
// la plage est gardée comme elle est écrite.
func splitBranches(rng string, fixes []string) (ranges, patched []string) {
	fixed := make([]branch, 0, len(fixes))
	for _, f := range fixes {
		v, _ := ParseReleaseVersion(f) // lisible : patchedVersion l'a vérifié
		fixed = append(fixed, branch{v, f})
	}
	fixed = byBranch(fixed)
	if ends := byBranch(upperBounds(rng)); len(ends) > 1 {
		for i, e := range ends {
			ranges = append(ranges, after(ends, i)+e.text)
			patched = append(patched, fixOf(fixed, e.v))
		}
		return ranges, patched
	}
	if len(fixed) < 2 {
		return []string{rng}, []string{fixOf(fixed, Version{})}
	}
	for i, f := range fixed {
		r := strings.TrimSuffix(rng+", "+after(fixed, i), ", ")
		if i < len(fixed)-1 { // la plus haute garde la fin écrite : TrimContradictions l'arrête si elle se contredit
			r += fmt.Sprintf(", < %d.%d.%d", f.v[0], f.v[1], f.v[2])
		}
		ranges, patched = append(ranges, r), append(patched, f.text)
	}
	return ranges, patched
}

// upperBounds lit une plage faite seulement de fins (« <= 9.1.0, <= 9.0.4 ») : liées par ET, elles n'auraient aucun sens, c'est
// une fin par branche. nil pour toute autre plage.
func upperBounds(rng string) []branch {
	parts := strings.Split(rng, ",")
	if len(parts) < 2 || len(parts) > maxBranches {
		return nil
	}
	var ends []branch
	for _, p := range parts {
		p = strings.TrimSpace(p)
		m := boundRE.FindStringSubmatch(p)
		if m == nil || (m[1] != "<" && m[1] != "<=") {
			return nil
		}
		v, ok := ParseReleaseVersion(strings.TrimSpace(strings.TrimLeft(p, "<=")))
		if !ok {
			return nil
		}
		ends = append(ends, branch{v, p})
	}
	return ends
}

// byBranch range les valeurs de la plus basse à la plus haute, une par branche X.Y : la plus haute, donc la plus prudente.
func byBranch(list []branch) []branch {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b branch) int { return a.v.Compare(b.v) })
	var out []branch
	for _, b := range list {
		if n := len(out); n > 0 && out[n-1].v[0] == b.v[0] && out[n-1].v[1] == b.v[1] {
			out[n-1] = b
			continue
		}
		out = append(out, b)
	}
	return out
}

// after : le début de la plage de la branche i, juste après la branche précédente, pré-versions comprises (« >= 8.2.0-0, »).
func after(list []branch, i int) string {
	if i == 0 {
		return ""
	}
	return fmt.Sprintf(">= %d.%d.0-0, ", list[i-1].v[0], list[i-1].v[1]+1)
}

// fixOf : la version qui corrige une branche : la sienne, à défaut la première plus récente ; "" si aucune.
func fixOf(fixed []branch, end Version) string {
	if len(fixed) == 1 {
		return fixed[0].text
	}
	for _, f := range fixed {
		if f.v.Compare(end) >= 0 || (f.v[0] == end[0] && f.v[1] == end[1]) {
			return f.text
		}
	}
	return ""
}
