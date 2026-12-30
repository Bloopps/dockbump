package cli

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// dial : une valeur réglée avec les flèches, sans format à connaître : deux heures (« De ‹ 23:00 › à 06:00 »), ou un nombre et son unité
// (« ‹ 5 › jours »). Les chiffres tapés vont au même endroit. Des heures entières seulement : la vérification, qui installe, passe une fois par
// heure.
type dial struct {
	hours bool
	v     [2]int // le début et la fin ; ou le nombre et l'unité
	at    int    // ce que ↑ ↓ changent
	typed string // les chiffres tapés à la suite
	word  bool   // un mot est en cours : seule sa première lettre compte
	skip  bool   // les minutes tapées après « : »
}

var dialUnits = []struct{ one, many string }{{"heure", "heures"}, {"jour", "jours"}, {"semaine", "semaines"}}

// newDial part de la valeur en place, quand elle s'y prête.
func newDial(hours bool, current string) *dial {
	if hours {
		if w, err := textutil.ParseWindow(current); err == nil && w.Set && w.Start/60 != w.End/60 {
			return &dial{hours: true, v: [2]int{w.Start / 60, w.End / 60}}
		}
		return &dial{hours: true, v: [2]int{23, 6}}
	}
	switch n := seconds(current); {
	case n >= 86400 && n%86400 == 0 && n/86400 <= longestDelay:
		return &dial{v: [2]int{int(n / 86400), 1}}
	case n >= 3600 && n%3600 == 0 && n/3600 <= longestDelay:
		return &dial{v: [2]int{int(n / 3600), 0}}
	}
	return &dial{v: [2]int{5, 1}}
}

// most : le plus grand nombre pour cette unité ; un an au plus.
func (d *dial) most() int {
	if d.v[1] == 2 {
		return longestDelay / 7
	}
	return longestDelay
}

func (d *dial) step(n int) {
	switch {
	case d.hours:
		if d.v[d.at] = (d.v[d.at] + n + 24) % 24; d.v[0] == d.v[1] { // une plage vide n'est pas proposée
			d.step(n)
		}
	case d.at == 0:
		d.v[0] = min(max(d.v[0]+n, 1), d.most())
	default:
		d.unit((d.v[1] + n + len(dialUnits)) % len(dialUnits))
	}
}

func (d *dial) unit(u int) {
	d.v[1] = u
	d.v[0] = min(d.v[0], d.most())
}

func (d *dial) key(k string) {
	if last, ok := strings.CutPrefix(k, "\x1bO"); ok {
		k = "\x1b[" + last
	}
	if len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
		d.word = false
		if !d.skip {
			d.digit(k)
		}
		return
	}
	r, n := utf8.DecodeRuneInString(strings.ToLower(k))
	letter := n == len(k) && unicode.IsLetter(r)
	switch {
	case k == keyUp:
		d.step(1)
	case k == keyDown:
		d.step(-1)
	case k == keyLeft:
		d.at = 0
	case k == keyRight:
		d.at = 1
	case k == "\t":
		d.at = 1 - d.at
	case d.typed != "" && k != keyBack: // « 2h », « 2 à », « 5 jours » : le nombre est fini
		d.at = 1
	}
	if u := strings.IndexRune("hjs", r); letter && !d.word && !d.hours && u >= 0 {
		d.unit(u)
		d.at = 1
	}
	d.typed, d.word, d.skip = "", letter, k == ":"
}

func (d *dial) digit(k string) {
	most := 23
	if !d.hours {
		d.at, most = 0, d.most()
	}
	if n, _ := strconv.Atoi(d.typed + k); n > most {
		d.typed = ""
	}
	d.typed += k
	n, _ := strconv.Atoi(d.typed)
	if !d.hours {
		if d.v[0] = max(n, 1); n == 0 {
			d.typed = ""
		}
		return
	}
	if d.v[d.at] = n; len(d.typed) == 2 || n > 2 { // l'heure est complète
		d.at, d.typed = 1, ""
	}
}

// text : la valeur, telle que readHours ou readDelay la lisent.
func (d *dial) text() string {
	if d.hours {
		return fmt.Sprintf("%dh-%dh", d.v[0], d.v[1])
	}
	return fmt.Sprintf("%d %s", d.v[0], d.label(1))
}

func (d *dial) label(i int) string {
	switch u := dialUnits[d.v[1]%len(dialUnits)]; {
	case d.hours:
		return fmt.Sprintf("%02d:00", d.v[i])
	case i == 0:
		return strconv.Itoa(d.v[0])
	default:
		return plural(d.v[0], u.one, u.many)
	}
}

func (d *dial) line(p palette) string {
	part := func(i int) string {
		if i == d.at {
			return p.accent("‹ ") + p.picked(d.label(i)) + p.accent(" ›")
		}
		return "  " + d.label(i) + "  "
	}
	if d.hours {
		return "De " + part(0) + " à " + part(1)
	}
	return part(0) + part(1)
}

func (d *dial) keys() []string {
	return []string{"↑↓ changer", map[bool]string{true: "←→ début ou fin", false: "←→ nombre ou unité"}[d.hours]}
}
