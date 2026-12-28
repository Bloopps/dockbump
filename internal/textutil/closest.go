package textutil

import "strings"

// Closest : le nom de la liste le plus proche de ce qui a été tapé, "" si aucun ne ressemble assez (une faute de frappe : deux
// lettres au plus, et moins de la moitié du mot). À égalité, le premier de la liste.
func Closest(typed string, names []string) string {
	t := []rune(strings.ToLower(typed))
	if len(t) > 64 {
		return ""
	}
	best, found := 3, ""
	for _, n := range names {
		if d := distance(t, []rune(strings.ToLower(n))); d < best && 2*d < max(len(t), 3) {
			best, found = d, n
		}
	}
	return found
}

// distance : lettres à ajouter, retirer, remplacer ou échanger avec leur voisine pour passer de a à b.
func distance(a, b []rune) int {
	before, last := make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row := make([]int, len(b)+1)
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			row[j] = min(last[j]+1, row[j-1]+1, last[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				row[j] = min(row[j], before[j-2]+1)
			}
		}
		before, last = last, row
	}
	return last[len(b)]
}
