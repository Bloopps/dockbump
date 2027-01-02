package cli

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// dial : une valeur réglée avec les flèches, sans format à connaître : deux heures (« De ‹23›:00 à 06:00 »), ou un nombre et son unité
// (« ‹5› jours »). Les chiffres tapés vont au même endroit.
type dial struct {
	hours bool
	v     [4]int // heure et minutes du début, puis de la fin ; ou le nombre et l'unité
	at    int    // ce que ↑ ↓ changent
	typed string // les chiffres tapés à la suite
	word  bool   // un mot est en cours : seule sa première lettre compte
	space bool   // une espace après l'heure de début : le chiffre suivant est celui de la fin
}

// hourlyNote : ce qu'une plage à la minute près ne doit pas laisser croire.
const hourlyNote = "L'installation attend la vérification suivante, une fois par heure."

const minuteStep = 5 // avec les flèches ; tapées, les minutes sont libres

var dialUnits = []struct{ one, many string }{{"heure", "heures"}, {"jour", "jours"}, {"semaine", "semaines"}}

// newDial part de la valeur en place, quand elle s'y prête.
func newDial(hours bool, current string) *dial {
	if hours {
		if w, err := textutil.ParseWindow(current); err == nil && w.Set {
			return &dial{hours: true, v: [4]int{w.Start / 60, w.Start % 60, w.End / 60, w.End % 60}}
		}
		return &dial{hours: true, v: [4]int{23, 0, 6, 0}}
	}
	switch n := seconds(current); {
	case n >= 86400 && n%86400 == 0 && n/86400 <= longestDelay:
		return &dial{v: [4]int{int(n / 86400), 1}}
	case n >= 3600 && n%3600 == 0 && n/3600 <= longestDelay:
		return &dial{v: [4]int{int(n / 3600), 0}}
	}
	return &dial{v: [4]int{5, 1}}
}

// last : le dernier endroit réglable.
func (d *dial) last() int { return map[bool]int{true: 3, false: 1}[d.hours] }

// most : la plus grande valeur à cet endroit ; un an au plus pour un délai.
func (d *dial) most() int {
	switch {
	case d.hours && d.at%2 == 0:
		return 23
	case d.hours:
		return 59
	case d.v[1] == 2:
		return longestDelay / 7
	}
	return longestDelay
}

func (d *dial) step(n int) {
	switch v := &d.v[d.at]; {
	case d.hours && d.at%2 == 1: // au multiple de 5 suivant ou précédent
		if n < 0 {
			*v += minuteStep - 1
		}
		*v = (*v/minuteStep + n + 60/minuteStep) % (60 / minuteStep) * minuteStep
	case d.hours:
		*v = (*v + n + 24) % 24
	case d.at == 0:
		*v = min(max(*v+n, 1), d.most())
	default:
		d.unit((*v + n + len(dialUnits)) % len(dialUnits))
	}
}

func (d *dial) unit(u int) {
	d.v[1], d.at = u, 1
	d.v[0] = min(d.v[0], d.most())
}

func (d *dial) key(k string) {
	if last, ok := strings.CutPrefix(k, "\x1bO"); ok {
		k = "\x1b[" + last
	}
	if len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
		d.digit(k)
		d.word, d.space = false, false
		return
	}
	r, n := utf8.DecodeRuneInString(strings.ToLower(k))
	letter := n == len(k) && unicode.IsLetter(r)
	begun := d.typed != "" // un nombre vient d'être tapé
	d.typed, d.space = "", false
	switch {
	case k == keyUp:
		d.step(1)
	case k == keyDown:
		d.step(-1)
	case k == keyLeft:
		d.at = max(d.at-1, 0)
	case k == keyRight:
		d.at = min(d.at+1, d.last())
	case k == "\t":
		d.at = (d.at + 1) % (d.last() + 1)
	case k == keyBack:
	case d.hours:
		d.between(r, begun)
	default:
		if u := strings.IndexRune("hjs", r); letter && !d.word && u >= 0 {
			d.unit(u)
		} else if begun { // « 5 jours » : le nombre est fini
			d.at = 1
		}
	}
	d.word = letter
}

// between : ce qui sépare les chiffres d'une plage tapée : « 22h30-5h », « 22:30 à 5:00 », « 23 6 ».
func (d *dial) between(r rune, begun bool) {
	switch {
	case r == 'h' || r == ':':
		if begun && d.at%2 == 0 {
			d.at++
		}
	case d.at > 1 || d.at == 0 && !begun: // la fin est déjà en cours, ou rien n'est encore tapé (« de 22h »)
	case r == ' ':
		d.space = true
	case r == '-' || r == '–' || r == 'à' || r == 'a':
		d.at = 2
	}
}

func (d *dial) digit(k string) {
	switch {
	case !d.hours:
		d.at = 0
	case d.space:
		d.at = 2
	}
	n, _ := strconv.Atoi(d.typed + k)
	if n > d.most() {
		n, _ = strconv.Atoi(k)
		d.typed = ""
	}
	d.typed += k
	if !d.hours {
		if d.v[0] = max(n, 1); n == 0 {
			d.typed = ""
		}
		return
	}
	if d.v[d.at] = n; len(d.typed) == 2 || n > d.most()/10 { // rien à ajouter : à la suite
		d.at, d.typed = min(d.at+1, d.last()), ""
	}
}

// text : la valeur, telle que readHours ou readDelay la lisent.
func (d *dial) text() string {
	if d.hours {
		return fmt.Sprintf("%02d:%02d-%02d:%02d", d.v[0], d.v[1], d.v[2], d.v[3])
	}
	return d.label(0) + " " + d.label(1)
}

func (d *dial) label(i int) string {
	switch {
	case d.hours:
		return fmt.Sprintf("%02d", d.v[i])
	case i == 0:
		return strconv.Itoa(d.v[0])
	}
	return plural(d.v[0], dialUnits[d.v[1]].one, dialUnits[d.v[1]].many)
}

func (d *dial) line(p palette) string {
	part := func(i int) string {
		if i == d.at {
			return p.accent("‹") + p.picked(d.label(i)) + p.accent("›")
		}
		return d.label(i)
	}
	if d.hours {
		return "De " + part(0) + ":" + part(1) + " à " + part(2) + ":" + part(3)
	}
	return part(0) + " " + part(1)
}

func (d *dial) keys() []string {
	return []string{"↑↓ changer", map[bool]string{true: "←→ heures ou minutes", false: "←→ nombre ou unité"}[d.hours]}
}
