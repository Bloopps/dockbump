package cli

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

// choice : une question à réponse unique. Au terminal : ↑ ↓ puis Entrée ; sinon : le numéro de la réponse. Entrée prend toujours
// la réponse déjà sélectionnée.
type choice struct {
	step  progress
	label string // « Page web », devant la réponse, sur la ligne qui reste
	title string
	text  []string
	body  []string // lignes déjà mises en forme, montrées avec la question : le récapitulatif
	opts  []reply
	said  map[int]string // la réponse telle qu'elle reste à l'écran, quand son libellé n'y suffit pas
	cur   int
	done  bool // écran final : la question et la réponse, seulement
	low   bool // terminal peu haut
	back  bool // Échap revient à la question précédente
}

type reply struct{ label, note string }

// yesNo : une question dont la réponse est Oui (0) ou Non (1).
func yesNo(title string, def int, text ...string) *choice {
	return &choice{title: title, text: text, opts: []reply{{label: "Oui"}, {label: "Non"}}, cur: def}
}

// answer : la réponse donnée, telle qu'elle reste à l'écran.
func (c *choice) answer() string { return cmp.Or(c.said[c.cur], c.opts[c.cur].label) }

func (c *choice) key(k string) int {
	switch k {
	case "\x1b[A", "\x1bOA", "k":
		c.cur = (c.cur + len(c.opts) - 1) % len(c.opts)
	case "\x1b[B", "\x1bOB", "j", "\t":
		c.cur = (c.cur + 1) % len(c.opts)
	case "\r", "\n":
		c.done = true
		return keyDone
	case "q", "Q", "\x03", "\x04":
		return keyQuit
	case keyEsc, keyBack:
		if c.back {
			return keyPrev
		}
	default:
		if i, err := strconv.Atoi(k); err == nil && i >= 1 && i <= len(c.opts) {
			c.cur = i - 1
		}
	}
	return keyContinue
}

// intro : le titre et le texte de la question.
func (c *choice) intro(p palette, width int) []string {
	out := p.banner(c.step, c.title, c.low)
	if !p.frame {
		out[0] = fit(out[0], "", width)
	}
	most := textWidth(width)
	if p.frame {
		most = p.text()
	}
	for _, t := range c.text {
		for _, l := range wrapWords(t, most) {
			out = append(out, p.bar(l))
		}
	}
	for _, l := range c.body {
		out = append(out, p.bar(l))
	}
	if len(c.text)+len(c.body) > 0 {
		out = append(out, p.gap())
	}
	return out
}

// card : le contenu seul, sans la question.
func (c *choice) card(p palette) []string {
	out := c.intro(p, p.width)
	return append(out[:len(out)-1], p.end(""))
}

// spill, sur un terminal trop bas pour le contenu et la question ensemble : le contenu est écrit d'abord, il peut alors défiler, et la
// question suit seule.
func (c *choice) spill(p palette, width, height int, log func(string)) {
	c.low = height > 0 && height < lowScreen
	if p = p.screen(width, frameWidth); !p.frame || c.body == nil || height <= 0 || len(c.lines(p, width)) < height {
		return
	}
	for _, l := range c.card(p) {
		log(l)
	}
	c.body, c.title = nil, c.opts[0].label+" ?"
}

func (c *choice) lines(p palette, width int) []string {
	p = p.screen(width, frameWidth)
	switch {
	case !c.done:
	case !p.frame:
		return []string{fit(p.title(c.step.numbered(c.title), ""), "", width), fit(p.answer(c.answer()), "", width)}
	case c.body != nil:
		return c.card(p)
	case c.label == "":
		return nil
	default:
		return p.answered(c.label, c.answer())
	}
	out := c.intro(p, width)
	w := 0
	for _, o := range c.opts {
		if o.note != "" {
			w = max(w, visible(o.label))
		}
	}
	for i, o := range c.opts {
		label := padRight(o.label, w)
		if o.note == "" {
			label = o.label
		}
		if i == c.cur {
			label = p.picked(label)
		}
		note := ""
		if o.note != "" {
			note = "   " + p.dim(o.note)
		}
		out = append(out, p.bar(p.row(i == c.cur, fit(label, note, less(p.room(width, 4), 2)))))
	}
	out = append(out, p.gap())
	for _, l := range p.keys(withBack([]string{"↑↓ choisir", "Entrée valider", "q quitter"}, c.back), 0) {
		out = append(out, fit(p.bar(l), "", width))
	}
	if p.frame {
		out = append(out, p.end(""))
	}
	return out
}

// textWidth : la largeur des textes d'une question : celle du terminal, sans dépasser une longueur lisible.
func textWidth(width int) int {
	if width <= 0 {
		return 90
	}
	return min(90, max(20, width-5))
}

// ask pose la question : la réponse est c.cur.
func (c *choice) ask(env *Env, p palette, pr *prompter, log func(string)) error {
	if env.Choose != nil {
		return env.Choose(p, c)
	}
	for _, l := range c.intro(p, p.width) {
		log(l)
	}
	for i, o := range c.opts {
		note := ""
		if o.note != "" {
			note = " (" + o.note + ")"
		}
		log(p.bar(fmt.Sprintf("%d. %s%s", i+1, o.label, note)))
	}
	for {
		a, err := pr.ask(fmt.Sprintf("   Votre choix (Entrée : %d) : ", c.cur+1))
		if err != nil {
			return err
		}
		if a == "" {
			break
		}
		if i := c.parse(a); i >= 0 {
			c.cur = i
			break
		}
		log("   Réponse non valide : un numéro entre 1 et " + strconv.Itoa(len(c.opts)) + ".")
	}
	log(p.answer(c.answer()))
	return nil
}

// parse : un numéro, ou oui / non quand ce sont les réponses. -1 : pas compris.
func (c *choice) parse(a string) int {
	if i, err := strconv.Atoi(a); err == nil && i >= 1 && i <= len(c.opts) {
		return i - 1
	}
	if c.opts[0].label == "Oui" {
		switch strings.ToLower(a) {
		case "o", "oui", "y", "yes":
			return 0
		case "n", "non", "no":
			return 1
		}
	}
	return -1
}
