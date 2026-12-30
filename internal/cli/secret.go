package cli

import (
	"strings"
	"unicode/utf8"
)

// secretInput : une saisie au terminal dont le contenu n'est jamais montré, seulement sa longueur (sauf shown : un nom de compte).
type secretInput struct {
	step  progress
	title string
	label string // « Alertes », sur la ligne qui reste
	text  []string
	warn  string // pourquoi la réponse précédente n'a pas convenu
	empty string // ce que fait Entrée sans rien saisir
	hint  string // ce qui est attendu, en gris tant que rien n'est saisi
	shown bool
	buf   string
	done  bool
	low   bool
	back  bool  // Échap revient à la question précédente
	dial  *dial // la réponse se règle avec les flèches au lieu de s'écrire ; buf la reçoit à la fin
}

const secretMax = 2000 // une adresse de webhook en fait quelques centaines au plus

func (in *secretInput) key(k string) int {
	switch k {
	case "\r", "\n":
		if in.done = true; in.dial != nil {
			in.buf = in.dial.text()
		}
		return keyDone
	case "\x03", "\x04":
		return keyQuit
	case keyEsc:
		if in.back {
			return keyPrev
		}
	}
	if in.dial != nil {
		if k == "q" || k == "Q" {
			return keyQuit
		}
		in.dial.key(k)
		in.warn = ""
		return keyContinue
	}
	switch k {
	case "\x7f", "\b":
		_, n := utf8.DecodeLastRuneInString(in.buf)
		in.buf = in.buf[:len(in.buf)-n]
	case "\x15": // Ctrl-U
		in.buf = ""
	default:
		if r, n := utf8.DecodeRuneInString(k); n == len(k) && r >= 0x20 && r != utf8.RuneError && len(in.buf) < secretMax {
			in.buf += k
		}
	}
	return keyContinue
}

func (in *secretInput) lines(p palette, width int) []string {
	p = p.screen(width, frameWidth)
	if in.done {
		if strings.TrimSpace(in.buf) == "" {
			return nil
		}
		if in.shown {
			return p.answered(in.label, strings.TrimSpace(in.buf))
		}
		return []string{" " + p.dim("· "+padRight(in.label, labelWidth)+"vérification…")}
	}
	out := p.banner(in.step, in.title, in.low)
	for _, t := range in.text {
		for _, l := range wrapWords(t, p.text()) {
			out = append(out, p.bar(l))
		}
	}
	if len(in.text) > 0 {
		out = append(out, p.gap())
	}
	n := utf8.RuneCountInString(in.buf)
	dots := strings.Repeat("•", min(n, p.inner()-12))
	if in.shown {
		dots = in.buf
		if r := []rune(in.buf); n > p.inner()-12 { // la fin, là où l'on écrit
			dots = "…" + string(r[n-(p.inner()-13):])
		}
	}
	line := p.accent("▌") + " " + dots + p.wrap("7", " ")
	if n == 0 {
		line += p.dim(" " + in.hint)
	}
	if in.dial != nil {
		line = p.accent("▌") + " " + in.dial.line(p)
	}
	out = append(out, p.bar(line))
	if in.warn != "" {
		out = append(out, p.gap())
		for i, l := range wrapWords(in.warn, p.text()-2) {
			out = append(out, p.bar(map[bool]string{true: p.warn("⚠") + " ", false: "  "}[i == 0]+l))
		}
	}
	out = append(out, p.gap())
	valid := "Entrée valider"
	if n == 0 {
		valid = "Entrée " + in.empty
	}
	keys := []string{valid, "Ctrl-C quitter"}
	if in.dial != nil {
		keys = append(in.dial.keys(), "Entrée valider", "q quitter")
	}
	for _, l := range p.keys(withBack(keys, in.back), 0) {
		out = append(out, p.bar(l))
	}
	return append(out, p.end(""))
}
