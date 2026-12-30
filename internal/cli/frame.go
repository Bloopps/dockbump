package cli

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Cadres : au terminal, chaque écran est dessiné dans un cadre (étiquette « dockbump », avancement, ligne choisie surlignée, touches de
// clavier). Ailleurs (tube, journal, TERM=dumb), les mêmes fonctions rendent du texte simple.

// Largeur d'un cadre : assez étroit pour se lire d'un coup d'œil, plus large pour les listes et les tableaux.
const (
	frameWidth = 78
	wideFrame  = 100
)

// screen : la palette prête à dessiner un cadre dans un terminal de width colonnes (0 : inconnu). Sans terminal : inchangée.
func (p palette) screen(width, most int) palette {
	if !p.tty {
		return p
	}
	p.frame, p.flat, p.width, p.cols = true, false, width, frameWidth
	if width > 0 {
		p.cols = max(20, min(width-1, most))
	}
	return p
}

// inner : les colonnes utiles d'un cadre, entre « │  » et «   │ ».
func (p palette) inner() int { return p.cols - 7 }

// room : la largeur à donner à fit pour une ligne de l'écran ; margin : ce que prend le bandeau hors cadre.
func (p palette) room(width, margin int) int {
	switch {
	case p.frame:
		return p.inner() + 1 // fit garde une colonne libre
	case width > 0:
		return max(1, width-margin)
	}
	return 0
}

// text : la largeur d'un texte à lire.
func (p palette) text() int {
	if p.frame {
		return p.inner()
	}
	return textWidth(p.width)
}

// gap : une ligne vide de l'écran.
func (p palette) gap() string {
	if p.frame {
		return p.bar("")
	}
	return ""
}

// top : le bord haut, avec un titre à gauche et une précision à droite.
func (p palette) top(head, aside string) string {
	left, right := " "+p.rail("╭─ "), p.rail("─╮")
	if aside != "" && visible(head)+visible(aside)+10 <= p.cols {
		right = " " + aside + " " + right
	}
	room := max(1, p.cols-visible(left)-visible(right)-2)
	head = cut(head, room)
	return left + head + " " + p.rail(strings.Repeat("─", room+1-visible(head))) + right
}

// titled : le titre d'une section dans la couleur de ce qu'elle annonce.
func (p palette) titled(color, t, aside string) string {
	if !p.frame {
		return p.title(t, aside)
	}
	return p.top(p.wrap("1;"+color, t), p.dim(aside))
}

func (p palette) badge() string {
	if !p.on {
		return "dockbump"
	}
	return p.wrap(p.tone("1;38;5;17;48;5;111", "1;38;5;231;48;5;26"), " dockbump ")
}

// progress : l'avancement d'une suite de questions (la question numéro n sur total ; zéro : pas de numéro).
type progress struct{ n, total int }

func (g progress) String() string { return fmt.Sprintf("%d sur %d", g.n, g.total) }

// numbered : « 2/4  Titre », hors cadre.
func (g progress) numbered(title string) string {
	if g.total < 2 {
		return title
	}
	return strconv.Itoa(g.n) + "/" + strconv.Itoa(g.total) + "  " + title
}

// banner : le haut d'un écran de init : l'étiquette, l'avancement, puis le titre. low : terminal peu haut, seulement l'utile.
func (p palette) banner(g progress, title string, low bool) []string {
	if !p.frame {
		return []string{p.title(g.numbered(title), ""), ""}
	}
	aside := ""
	if g.total > 1 {
		aside = p.dim(g.String())
	}
	top := p.top(p.badge()+" "+p.dim(cmp.Or(p.task, "installation")), aside)
	head := p.bar(p.wrap("1", cut(title, p.inner())))
	if low {
		return []string{top, head}
	}
	out := []string{"", top}
	if g.total > 1 {
		w := p.inner()
		full := w * g.n / g.total
		out = append(out, p.bar(p.accent(strings.Repeat("━", full))+p.rail(strings.Repeat("─", w-full))))
	}
	return append(out, p.bar(""), head, p.bar(""))
}

// row : une ligne que l'on peut choisir. Dans un cadre, celle du curseur est surlignée sur toute la largeur.
func (p palette) row(chosen bool, s string) string {
	switch {
	case !chosen:
		return "  " + s
	case !p.frame:
		return p.strong("> ") + s
	case !p.on:
		return "▌ " + s
	}
	back := p.tone("48;5;237", "48;5;254")
	on := "\x1b[" + p.tone("38;5;255;", "38;5;232;") + back + "m"
	s = padRight(" "+s, p.inner()-1)
	return p.wrap(p.blue()+";"+back, "▌") + on + strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+on) + "\x1b[0m"
}

// picked : le nom de la ligne du curseur.
func (p palette) picked(s string) string {
	if p.frame {
		return p.wrap("1", s)
	}
	return p.strong(s)
}

// box : une case à cocher.
func (p palette) box(on bool) string {
	switch {
	case !on && p.frame:
		return p.dim("[ ]")
	case !on:
		return "[ ]"
	case p.frame:
		return p.ok("[✓]")
	}
	return p.ok("[x]")
}

// keys : les touches utiles, « touche action », repliées à width colonnes (0 : pas de limite).
func (p palette) keys(names []string, width int) []string {
	if !p.frame {
		out := wrapItems(names, " · ", width)
		for i := range out {
			out[i] = p.dim(out[i])
		}
		return out
	}
	caps := make([]string, len(names))
	for i, n := range names {
		key, does, _ := strings.Cut(n, " ")
		if p.on {
			key = p.wrap(p.tone("38;5;252;48;5;238", "38;5;236;48;5;253"), " "+key+" ")
		} else {
			key = "[" + key + "]"
		}
		caps[i] = key + " " + p.dim(does)
	}
	return wrapItems(caps, "  ", p.inner())
}

// labelWidth : la colonne des libellés, la même pour les réponses données et le récapitulatif.
const labelWidth = 21

// answered : une question à laquelle on a répondu, en une ligne sous les précédentes.
func (p palette) answered(label, s string) []string { return p.replied(p.ok("✓"), label, s) }

// replied : la même ligne, avec une autre marque quand la réponse laisse un doute.
func (p palette) replied(mark, label, s string) []string {
	var out []string
	first := " " + mark + " "
	w := 0
	if p.width > 0 {
		w = max(20, min(p.width-1, frameWidth)-4-labelWidth)
	}
	for _, l := range wrapWords(s, w) {
		out = append(out, first+p.dim(padRight(label, labelWidth))+l)
		first, label = "   ", ""
	}
	return out
}

// cols : le nombre de colonnes d'un caractère. Un émoji ou un idéogramme en prend deux ; compté pour un, il décalerait le bord droit.
func cols(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case r == 0x231a, r == 0x231b, r >= 0x23e9 && r <= 0x23ec, r == 0x23f0, r == 0x23f3, r == 0x2705, r == 0x274c,
		r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3, r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1faff,
		r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

// visible : les colonnes d'un texte à l'écran, sans ses couleurs.
func visible(s string) int {
	n := 0
	for _, r := range ansi.ReplaceAllString(s, "") {
		n += cols(r)
	}
	return n
}

// clip : le début d'un texte, en width colonnes au plus. Les couleurs restent, et s'arrêtent avec lui.
func clip(s string, width int) string {
	n, colored := 0, false
	for i := 0; i < len(s); {
		if loc := ansi.FindStringIndex(s[i:]); loc != nil && loc[0] == 0 {
			colored = true
			i += loc[1]
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if n += cols(r); n > width {
			if colored {
				return s[:i] + "\x1b[0m"
			}
			return s[:i]
		}
		i += size
	}
	return s
}

// cut : un texte trop long finit par « … ».
func cut(s string, width int) string {
	if visible(s) <= width {
		return s
	}
	return clip(s, max(0, width-1)) + "…"
}
