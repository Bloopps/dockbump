package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// Les deux listes de `init`. Simple : quelles applications suivre (Espace, a, Entrée, q), et lesquels de leurs services (→) ; ce qui peut
// être suivi est coché d'avance. Détaillée, si l'on choisit de régler application par application : celles qui sont suivies, sans rien à
// cocher ; Espace passe de « Prévenir » à « Installer », d change le délai, et → fait de même pour un service. « auto » ne vient que d'un choix.
// La logique (pickList) est séparée du terminal (runScreen) pour être testée sans terminal.

// pickList : l'état de la liste. Seules les piles qui ont un service à suivre sont dans la liste ; les autres sont
// affichées en dessous, pour information. Une pile de plusieurs services s'ouvre (→) sur ses services (ou groupes de
// services liés), qui ont alors chacun leur ligne.
type pickList struct {
	rows  []*candidate // sélectionnables ; liste détaillée : les piles suivies
	other []*candidate // rien à suivre : affichées, jamais cochables
	cur   int          // position dans visibleItems() ; -1 : écran final, la liste entière
	def   string       // délai commun (racine du fichier)
	step  progress
	label string // « Applications », sur la ligne qui reste
	title string
	back  bool   // Échap revient à la question précédente
	warn  string // pourquoi Entrée n'a pas validé, jusqu'à la touche suivante
	// simple : seulement suivre ou non. Sinon, le mode et le délai de ce qui est suivi.
	simple bool
	// height : hauteur du terminal (0 : inconnue). Plus haute que lui, la liste défile autour du curseur : le redessin
	// remonte d'autant de lignes qu'il en a écrit, ce qu'un terminal ne fait pas au-delà de son bord haut.
	height int
}

// pickItem : une ligne de la liste : une pile, ou l'un de ses services (sub non nil).
type pickItem struct {
	c   *candidate
	sub *subRow
}

// auto : ce que la ligne règle s'installe automatiquement. Le délai n'a de sens qu'alors.
func (it pickItem) auto() bool {
	if it.sub == nil {
		return it.c.mode == "auto" && it.c.hasAuto()
	}
	return effective(it.c, it.sub) == "auto"
}

// bareName : un nom utilisable tel quel dans un en-tête de table [pile.service].
var bareName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// subs : les services d'une pile qui ont leur ligne : tous dans la liste simple, ceux qui sont suivis dans l'autre.
func (l *pickList) subs(c *candidate) []*subRow {
	if l.simple {
		return c.subs
	}
	return slices.DeleteFunc(slices.Clone(c.subs), func(sr *subRow) bool { return !sr.follow })
}

// openable : une pile de plusieurs services (ou groupes), aux noms utilisables dans le fichier.
func (l *pickList) openable(c *candidate) bool {
	subs := l.subs(c)
	if len(subs) < 2 || !bareName.MatchString(c.st.Name) {
		return false
	}
	for _, sr := range subs {
		for _, n := range sr.names {
			if !bareName.MatchString(n) {
				return false
			}
		}
	}
	return true
}

func (l *pickList) visibleItems() []pickItem {
	var out []pickItem
	for _, c := range l.rows {
		out = append(out, pickItem{c: c})
		if c.open && l.openable(c) {
			for _, sr := range l.subs(c) {
				out = append(out, pickItem{c: c, sub: sr})
			}
		}
	}
	return out
}

func newPickList(cands []*candidate, def string) *pickList {
	l := &pickList{def: def, title: "Applications à suivre"}
	for _, c := range cands {
		if len(c.follow) > 0 {
			if !c.preset {
				c.chosen, c.mode = true, "notify"
			}
			l.rows = append(l.rows, c)
		} else {
			c.chosen = false
			l.other = append(l.other, c)
		}
	}
	return l
}

// Résultat d'une touche.
const (
	keyContinue = iota
	keyDone
	keyQuit
	keyPrev  // la question précédente
	keyAside // une question à part, puis l'écran revient
)

// inheritedMode : le mode d'un service sans réglage à part : celui de la pile, sauf qu'une base de données n'est jamais mise en auto par lui.
func inheritedMode(c *candidate, sr *subRow) string {
	if sr.db && c.mode == "auto" {
		return "notify"
	}
	return c.mode
}

// effective : le mode qu'aura le service (le sien, sinon celui dont il hérite).
func effective(c *candidate, sr *subRow) string {
	return cmp.Or(sr.mode, inheritedMode(c, sr))
}

// setMode donne un mode à toute la pile. byName : il a été choisi pour elle, pas pour toutes à la fois ; « auto » vaut alors aussi pour
// une pile faite seulement de bases de données.
func (c *candidate) setMode(mode string, byName bool) {
	alone := mode == "auto" && onlyDatabases(c)
	c.mode = mode
	if alone && !byName {
		c.mode = "notify"
	}
	for _, sr := range c.subs {
		sr.mode = ""
		if alone && byName {
			sr.mode = "auto"
		}
	}
}

// onlyDatabases : ce qui est suivi dans la pile n'est fait que de bases de données.
func onlyDatabases(c *candidate) bool {
	return len(c.subs) > 0 && !slices.ContainsFunc(c.subs, func(sr *subRow) bool { return sr.follow && !sr.db })
}

// stackDelay : le délai de la pile (le sien, sinon le commun) ; subDelay : celui du service (le sien, sinon la pile).
func stackDelay(c *candidate, def string) string { return cmp.Or(c.delay, def) }
func subDelay(c *candidate, sr *subRow, def string) string {
	return cmp.Or(sr.delay, stackDelay(c, def))
}

// key applique une touche (séquence lue au terminal).
func (l *pickList) key(k string) int {
	items := l.visibleItems()
	if len(items) == 0 {
		switch k {
		case "\r", "\n", "q", "Q", "\x03", "\x04":
			return keyQuit
		}
		return keyContinue
	}
	l.cur, l.warn = min(max(l.cur, 0), len(items)-1), ""
	it := items[l.cur]
	c := it.c
	if slices.Contains(map[bool][]string{true: detailKeys, false: checkKeys}[l.simple], k) {
		return keyContinue // une touche de l'autre liste
	}
	switch k {
	case "\x1b[A", "\x1bOA", "k":
		l.cur = (l.cur + len(items) - 1) % len(items)
	case "\x1b[B", "\x1bOB", "j":
		l.cur = (l.cur + 1) % len(items)
	case "\x1b[C", "\x1bOC", "l":
		if it.sub == nil && l.openable(c) {
			c.open = true
		}
	case "\x1b[D", "\x1bOD", "h":
		if c.open {
			c.open = false
			for i, x := range l.visibleItems() { // le curseur revient sur la pile
				if x.c == c && x.sub == nil {
					l.cur = i
				}
			}
		}
	case " ", "x", "m", "M":
		if l.simple {
			it.check()
		} else {
			it.turn()
		}
	case "d", "D":
		if it.auto() { // sinon, rien ne s'y installe automatiquement : un délai n'aurait aucun effet
			return keyAside
		}
	case "a", "A":
		all := l.full()
		for _, r := range l.rows {
			r.chosen = !all
		}
	case "\r", "\n":
		if !slices.ContainsFunc(l.rows, (*candidate).following) {
			l.warn = "Cochez au moins une application. Pour quitter : q."
			return keyContinue
		}
		return keyDone
	case keyEsc:
		if l.back {
			return keyPrev
		}
	case "q", "Q", "\x03", "\x04": // q, Ctrl-C, Ctrl-D
		return keyQuit
	}
	return keyContinue
}

// name, delay : la ligne, telle qu'elle est nommée dans une question, et le délai qui s'y applique.
func (it pickItem) name() string {
	if it.sub == nil {
		return it.c.st.Name
	}
	return it.c.st.Name + "/" + strings.Join(it.sub.names, " + ")
}

func (it pickItem) delay(def string) string {
	if it.sub == nil {
		return stackDelay(it.c, def)
	}
	return subDelay(it.c, it.sub, def)
}

// setDelay règle le délai de la ligne ; revenu à celui du dessus, il n'y a plus de réglage à part.
func (it pickItem) setDelay(d, def string) {
	own, above := &it.c.delay, def
	if it.sub != nil {
		own, above = &it.sub.delay, stackDelay(it.c, def)
	}
	if *own = d; sameDelay(d, above) {
		*own = ""
	}
}

// check suit la ligne, ou ne la suit plus.
func (it pickItem) check() {
	c := it.c
	switch {
	case it.sub == nil:
		c.chosen = !c.chosen
	case !c.chosen: // suivre un service d'une pile décochée : la pile est cochée, ses autres services décochés
		c.chosen = true
		for _, sr := range c.subs {
			sr.follow = sr == it.sub
		}
	default:
		it.sub.follow = !it.sub.follow
		if !c.following() { // plus aucun service : la pile est décochée ; la recocher les reprend tous
			c.chosen = false
			for _, sr := range c.subs {
				sr.follow = true
			}
		}
	}
}

// turn passe la ligne de « Prévenir » à « Installer », ou l'inverse. Ce que la version 0.1 ignorait passe à « Prévenir ». Le délai de ce qui ne
// s'installe plus automatiquement est oublié : il ne doit pas rester dans le fichier.
func (it pickItem) turn() {
	next := func(mode string) string { return map[bool]string{true: "auto", false: "notify"}[mode == "notify"] }
	switch c, sr := it.c, it.sub; {
	case sr != nil:
		if sr.mode = next(effective(c, sr)); sr.mode == inheritedMode(c, sr) {
			sr.mode = "" // revenu au mode de la pile : plus de réglage à part
		}
	case onlyDatabases(c):
		c.setMode(next(c.mode), true)
	default:
		c.mode = next(c.mode) // les services réglés à part le restent
	}
	if !it.c.hasAuto() {
		it.c.delay = ""
	}
	for _, sr := range it.c.subs {
		if effective(it.c, sr) != "auto" {
			sr.delay = ""
		}
	}
}

// full : toutes les applications sont cochées ; a les décoche alors.
func (l *pickList) full() bool {
	return !slices.ContainsFunc(l.rows, func(c *candidate) bool { return !c.chosen })
}

// withBack ajoute aux touches montrées celle du retour, avant celle qui quitte.
func withBack(keys []string, back bool) []string {
	if !back {
		return keys
	}
	last := len(keys) - 1
	return append(slices.Clone(keys[:last]), "Échap retour", keys[last])
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b\]8;[^\x07]*\x07`) // couleurs, mouvements du curseur et liens (clickable)

// fit coupe une ligne trop large pour le terminal (une ligne repliée fausserait le redessin) : les détails d'abord, dont il reste
// le début quand il y a la place.
func fit(head, extra string, width int) string {
	if width <= 0 || visible(head+extra) < width {
		return head + extra
	}
	if left := width - 1 - visible(head); left > 0 {
		if left < 20 {
			return head
		}
		return head + cut(extra, left)
	}
	return clip(head, max(0, width-1))
}

// customized : un service suivi n'a pas les réglages de sa pile.
func customized(c *candidate) bool {
	return slices.ContainsFunc(c.subs, func(sr *subRow) bool { return sr.follow && (sr.mode != "" && sr.mode != c.mode || sr.delay != "") })
}

// servicesCount : « 3 services », ou « 2 services sur 3 » quand certains sont laissés de côté.
func servicesCount(c *candidate) string {
	on, all := 0, 0
	for _, sr := range c.subs {
		all += len(sr.names)
		if sr.follow {
			on += len(sr.names)
		}
	}
	if on == all || !c.chosen {
		return fmt.Sprintf("%d services", all)
	}
	return fmt.Sprintf("%d %s sur %d", on, plural(on, "service", "services"), all)
}

// subNote : ce qu'il faut savoir d'un service avant de le régler.
func subNote(sr *subRow) string {
	note := ""
	if sr.db {
		note += "   base de données"
	}
	if len(sr.names) > 1 {
		note += "   même image : mis à jour ensemble"
	}
	return note
}

// simpleKeys, pickKeys : les touches montrées dans la liste simple, puis dans la détaillée. checkKeys, detailKeys : celles qui n'ont d'effet que
// dans l'une, puis que dans l'autre.
var (
	simpleKeys = []string{"↑↓ naviguer", "Espace cocher", "→ services", "a tout cocher", "Entrée valider", "q quitter"}
	pickKeys   = []string{"↑↓ naviguer", "Espace changer", "→ services", "d délai", "Entrée valider", "q quitter"}
	checkKeys  = []string{"x", "a", "A"}
	detailKeys = []string{"m", "M", "d", "D"}
)

// keysShown : les touches qui servent à cet endroit de la liste.
func (l *pickList) keysShown() []string {
	names := slices.Clone(pickKeys)
	if l.simple {
		names = slices.Clone(simpleKeys)
	}
	hide := func(name string) {
		names = slices.DeleteFunc(names, func(k string) bool { return k == name })
	}
	if !slices.ContainsFunc(l.rows, l.openable) { // rien à ouvrir
		hide("→ services")
	}
	if items := l.visibleItems(); l.cur < len(items) && !items[l.cur].auto() { // rien ne s'y installe automatiquement
		hide("d délai")
	}
	if i := slices.Index(names, "a tout cocher"); i >= 0 && l.full() {
		names[i] = "a tout décocher"
	}
	return withBack(names, l.back)
}

// lines : l'écran de la liste (titre, une ligne par pile et par service ouvert, total), chaque ligne tenant dans width. L'écran
// final ne garde que la réponse.
func (l *pickList) lines(p palette, width int) []string {
	p = p.screen(width, frameWidth)
	inner := p.room(width, 4) // largeur laissée aux lignes, après la marge
	if l.cur < 0 {
		if p.frame {
			return p.answered(l.label, l.answer())
		}
		out := []string{fit(p.title(l.step.numbered(l.title), ""), "", width)}
		for i, t := range wrapWords(l.answer(), textWidth(width)-2) {
			if i == 0 {
				out = append(out, p.answer(t))
			} else {
				out = append(out, p.bar("  "+t))
			}
		}
		return out
	}
	var legend []string
	if p.frame {
		legend = append(legend, p.gap())
	}
	for _, k := range p.keys(l.keysShown(), max(0, width-5)) {
		legend = append(legend, p.bar(fit(k, "", inner)))
	}
	if p.frame {
		legend = append(legend, p.end(""))
	}
	out := p.banner(l.step, l.title, l.height > 0 && l.height < lowScreen)
	if !p.frame {
		out[0] = fit(out[0], "", width)
	}
	head := len(out)
	nameW := 0
	for _, c := range l.rows {
		nameW = max(nameW, utf8.RuneCountInString(c.st.Name)+2) // + « ▸ »
		if !l.simple && l.openable(c) {
			for _, sr := range l.subs(c) {
				nameW = max(nameW, 2+visible(strings.Join(sr.names, " + ")))
			}
		}
	}
	nameW = min(nameW, 26)
	curLine := -1
	for i, it := range l.visibleItems() {
		here := i == l.cur
		if here {
			curLine = len(out)
		}
		var line, note string
		if l.simple {
			line, note = l.checkRow(p, it, here, nameW, inner)
		} else {
			line, note = l.settingRow(p, it, here, nameW)
		}
		out = append(out, p.bar(p.row(here, fit(line, note, less(inner, 2)))))
		if l.simple && it.sub == nil { // sous l'application, ce qui empêche de suivre un de ses services
			out = append(out, p.beside("      ", problems(p, it.c), inner)...)
		}
	}
	if len(l.other) > 0 {
		out = append(append(out, p.gap(), p.bar(fit("Ne peuvent pas être suivies", "", inner))), p.unfollowable(l.other, inner)...)
	}
	total := l.answer()
	if l.simple {
		n := 0
		for _, c := range l.rows {
			if c.chosen {
				n++
			}
		}
		total = fmt.Sprintf("%d %s", n, plural(n, "application sélectionnée", "applications sélectionnées"))
	}
	foot := []string{p.gap(), p.bar(fit(total, "", inner))}
	if l.warn != "" {
		foot = append(foot, p.bar(fit(p.warn("⚠")+" "+l.warn, "", inner)))
	}
	return scrollWindow(p, l.height, head, out, curLine, append(foot, legend...))
}

// checkRow : une ligne de la liste simple : la case, le nom (en nameW colonnes), puis ce qu'il faut savoir avant de la suivre. room : la place
// de toute la ligne (0 : sans limite).
func (l *pickList) checkRow(p palette, it pickItem, here bool, nameW, room int) (line, note string) {
	c, on, name, margin := it.c, it.c.chosen, it.c.st.Name, ""
	switch sr := it.sub; {
	case sr != nil:
		on, name, margin, note = c.chosen && sr.follow, strings.Join(sr.names, " + "), "    ", p.dim(subNote(sr))
	case l.openable(c):
		name += map[bool]string{true: " ▾", false: " ▸"}[c.open]
		count := "   " + servicesCount(c)
		note = p.dim(count) + aside(p, c, less(room, nameW+visible(count)+10))
	default:
		note = aside(p, c, less(room, nameW+10))
	}
	switch {
	case here:
		name = p.picked(name)
	case !on:
		name = p.dim(name)
	}
	return margin + p.box(on) + " " + padRight(name, nameW), note
}

// settingRow : une ligne de la liste détaillée : le nom, ce qui est fait d'une nouvelle version, puis le délai si elle s'installe. En gris : ce qui
// n'est pas réglé sur la ligne même.
func (l *pickList) settingRow(p palette, it pickItem, here bool, nameW int) (line, note string) {
	c := it.c
	name, mode, delay, own, ownDelay := c.st.Name, c.mode, stackDelay(c, l.def), true, c.delay != ""
	switch sr := it.sub; {
	case sr != nil:
		name, mode, delay, own, ownDelay = "  "+strings.Join(sr.names, " + "), effective(c, sr), subDelay(c, sr, l.def), sr.mode != "", sr.delay != ""
		note = p.dim(subNote(sr))
	case l.openable(c):
		name += map[bool]string{true: " ▾", false: " ▸"}[c.open]
		if !c.open && customized(c) {
			note = p.dim("   réglages par service (→)")
		}
	}
	name = padRight(name, nameW)
	if here {
		name = p.picked(name)
	}
	verb, wait := p.dim(modeVerb(mode)), ""
	if own {
		verb = p.modeColor(mode)
	}
	if it.auto() {
		wait = p.dim(shortDelay(delay))
		if ownDelay {
			wait = p.delay(shortDelay(delay))
		}
	}
	return name + "   " + padRight(verb, visible(modeVerb("auto"))) + "   " + padRight(wait, 5), note
}

// answer : la réponse en une phrase, pour l'écran final.
func (l *pickList) answer() string {
	var names []string
	auto := 0
	for _, c := range l.rows {
		if c.following() {
			name := c.st.Name
			var left []string
			for _, sr := range c.subs {
				if !sr.follow {
					left = append(left, sr.names...)
				}
			}
			if len(left) > 0 {
				name += " (hors " + strings.Join(left, ", ") + ")"
			}
			names = append(names, name)
			if c.hasAuto() {
				auto++
			}
		}
	}
	switch {
	case len(names) == 0:
		return "aucune"
	case l.simple:
		return strings.Join(names, ", ")
	}
	how := "aucune en installation automatique"
	if auto > 0 {
		how = fmt.Sprintf("dont %d en installation automatique", auto)
	}
	return fmt.Sprintf("%d %s, %s", len(names), plural(len(names), "application", "applications"), how)
}

// lowScreen : en dessous de ce nombre de lignes, un écran perd ses lignes d'agrément.
const lowScreen = 20

// less : une largeur diminuée de n (0 reste 0 : pas de limite).
func less(width, n int) int {
	if width <= 0 {
		return 0
	}
	return max(1, width-n)
}

// scrollWindow : l'écran entier s'il tient dans le terminal, sinon ses head premières lignes (le titre), les lignes autour du curseur
// entre « ↑ … » et « ↓ … », et le pied, en height-1 lignes.
func scrollWindow(p palette, height, head int, out []string, curLine int, foot []string) []string {
	if height <= 0 || curLine < 0 || len(out)+len(foot) <= height-1 {
		return append(out, foot...)
	}
	body := out[head:]
	room := max(3, height-1-head-len(foot)-2) // - 2 : les lignes « ↑ » et « ↓ »
	if room >= len(body) {
		return append(out, foot...)
	}
	cur := curLine - head
	start := min(max(0, cur-room/2), len(body)-room)
	more := func(arrow string, n int) string {
		if n == 0 {
			return p.bar("")
		}
		return p.bar(p.dim(fmt.Sprintf("%s %d %s", arrow, n, plural(n, "ligne de plus", "lignes de plus"))))
	}
	if p.frame && out[head-1] == p.gap() { // la ligne « ↑ » prend la place de la ligne vide sous le titre
		head--
	}
	w := append([]string{}, out[:head]...)
	w = append(w, more("↑", start))
	w = append(w, body[start:start+room]...)
	w = append(w, more("↓", len(body)-start-room))
	return append(w, foot...)
}

// remark : une ligne d'explication, et sa couleur.
type remark struct {
	text  string
	style func(string) string
}

// reasons : ce qui n'est pas suivi dans une pile et pourquoi, en clair.
func reasons(p palette, c *candidate) []remark {
	var out []remark
	byReason := map[string][]string{}
	for _, ex := range c.excludedRaw {
		r := shortReason(ex.reason)
		byReason[r] = append(byReason[r], ex.name)
	}
	nothing := len(c.follow) == 0 && len(c.problemsRaw) == 0
	for _, ex := range c.excludedRaw {
		r := shortReason(ex.reason)
		switch names := byReason[r]; {
		case names == nil: // déjà dit
			continue
		case nothing:
			out = append(out, remark{r, p.dim})
		default:
			out = append(out, remark{plural(len(names), "non suivi", "non suivis") + " : " + strings.Join(names, ", ") + " (" + r + ")", p.dim})
		}
		delete(byReason, r)
	}
	if len(out) == 0 && nothing {
		out = append(out, remark{"aucun service en marche", p.dim})
	}
	return out
}

// unfollowable : les applications qui ne peuvent pas être suivies, rassemblées par raison, chacune avec la sienne ; ce qui est à corriger vient
// après, marqué ✗, avec le chemin des fichiers absents. room : la place d'une ligne (0 : sans limite).
func (p palette) unfollowable(cands []*candidate, room int) []string {
	type line struct {
		text   string
		detail bool // sous le nom d'une application
	}
	type group struct {
		label string
		fix   bool // à corriger
		lines []line
	}
	var causes []*group
	lost, broken := &group{label: "fichier introuvable", fix: true}, &group{label: "en erreur", fix: true}
	for _, c := range cands {
		if len(c.problemsRaw) == 0 {
			why := mainReason(c)
			if i := slices.IndexFunc(causes, func(g *group) bool { return g.label == why }); i >= 0 {
				causes[i].lines[0].text += ", " + c.st.Name
			} else {
				causes = append(causes, &group{label: why, lines: []line{{text: c.st.Name}}})
			}
			continue
		}
		for _, g := range []*group{lost, broken} {
			var said []line
			for _, pb := range c.problemsRaw {
				l := line{absentFile(pb.reason), true}
				if g == broken {
					l.text = map[bool]string{true: shortProblem(pb.reason)}[l.text == ""]
				}
				if l.text != "" && !slices.Contains(said, l) {
					said = append(said, l)
				}
			}
			if len(said) > 0 {
				g.lines = append(append(g.lines, line{text: c.st.Name}), said...)
			}
		}
	}
	groups := slices.DeleteFunc(append(causes, lost, broken), func(g *group) bool { return len(g.lines) == 0 })
	labelW := 0
	for _, g := range groups {
		labelW = max(labelW, visible(g.label))
	}
	var out []string
	for _, g := range groups {
		head := "  " + p.dim(padRight(textutil.UpperFirst(g.label), labelW))
		if g.fix {
			head = p.bad("✗ " + padRight(textutil.UpperFirst(g.label), labelW))
		}
		for _, l := range g.lines {
			margin := map[bool]string{true: "  "}[l.detail]
			for _, part := range wrapPath(l.text, less(room, labelW+len(margin)+6)) {
				if l.detail {
					part = p.dim(part)
				}
				out, head = append(out, p.bar(fit(head+"   "+margin+part, "", room))), strings.Repeat(" ", labelW+2)
			}
		}
	}
	return out
}

// mainReason : pourquoi rien n'est suivi dans cette pile. Celle d'une base de données ne compte que si elle est seule.
func mainReason(c *candidate) string {
	why := "aucun service en marche"
	for i, ex := range c.excludedRaw {
		r := shortReason(ex.reason)
		if i == 0 {
			why = r
		}
		if !strings.HasPrefix(r, "base ") {
			return r
		}
	}
	return why
}

// wrapPath est wrapWords, et coupe aussi un chemin trop long, après une barre.
func wrapPath(s string, room int) []string {
	var out []string
	for _, l := range wrapWords(s, room) {
		for room > 0 && visible(l) > room {
			cut := strings.LastIndex(string([]rune(l)[:room]), "/") + 1
			if cut < 2 || cut == len(l) {
				break
			}
			out, l = append(out, l[:cut]), l[cut:]
		}
		out = append(out, l)
	}
	return out
}

// problems : les erreurs de détection d'une pile, celles qui se ressemblent ensemble.
func problems(p palette, c *candidate) []remark {
	var out []remark
	byWhy := map[string][]string{}
	for _, pb := range c.problemsRaw {
		why := shortProblem(pb.reason)
		byWhy[why] = append(byWhy[why], pb.name)
	}
	for _, pb := range c.problemsRaw {
		why := shortProblem(pb.reason)
		if names := byWhy[why]; names != nil {
			out = append(out, remark{"✗ " + strings.Join(names, ", ") + " : " + why, p.bad})
		}
		delete(byWhy, why)
	}
	return out
}

// beside écrit des remarques à côté de head, l'une sous l'autre et repliées dans room colonnes (0 : sans limite), pour être lues en entier.
func (p palette) beside(head string, notes []remark, room int) []string {
	var out []string
	margin := strings.Repeat(" ", visible(head))
	for _, n := range notes {
		for _, l := range wrapWords(n.text, less(room, len(margin)+1)) {
			out, head = append(out, p.bar(fit(head+n.style(l), "", room))), margin
		}
	}
	return out
}

// aside : à côté du nom d'une pile, la connexion à un registre qu'elle demandera (dans room colonnes, 0 : sans limite), puis ce qui n'est
// pas suivi.
func aside(p palette, c *candidate, room int) string {
	var cols []string
	for _, r := range reasons(p, c) {
		cols = append(cols, r.style(r.text))
	}
	if len(c.logins) > 0 { // d'abord ce qui demandera une action, seul s'il n'y a pas la place de tout dire
		note := loginNote(c.logins, room)
		if cols = append([]string{p.warn(note)}, cols...); room > 0 && visible(strings.Join(cols, " · ")) > room {
			cols = cols[:1]
		}
	}
	if len(cols) == 0 {
		return ""
	}
	return "   " + strings.Join(cols, " · ")
}

// termWidth : largeur du terminal (0 : inconnue).
func termWidth(f *os.File) int { return int(winSize(f).col) }

// termHeight : nombre de lignes du terminal, 0 si inconnu.
func termHeight(f *os.File) int { return int(winSize(f).row) }

func winSize(f *os.File) (ws struct{ row, col, x, y uint16 }) {
	_ = ioctl(int(f.Fd()), syscall.TIOCGWINSZ, unsafe.Pointer(&ws)) // en cas d'échec : zéros, taille inconnue
	return ws
}

var (
	errQuit  = errors.New("quitté sans rien choisir")
	errBack  = errors.New("retour à la question précédente")
	errAside = errors.New("question à part")
)

// splitKeys découpe ce que le terminal a rendu en touches : séquences d'échappement (ESC [ … finale, ESC O x), sinon un
// caractère à la fois. Une séquence coupée par la fin de la lecture est rendue à part (rest), pour la lecture suivante.
func splitKeys(b []byte) (keys []string, rest []byte) {
	for len(b) > 0 {
		n := 1
		switch {
		case b[0] == 0x1b && len(b) == 1:
			return keys, b
		case b[0] == 0x1b && b[1] == 'O':
			if len(b) < 3 {
				return keys, b
			}
			n = 3
		case b[0] == 0x1b && b[1] == '[':
			n = 2
			for n < len(b) && (b[n] < 0x40 || b[n] > 0x7e) { // paramètres, puis l'octet final
				n++
			}
			if n == len(b) {
				return keys, b
			}
			n++
		case b[0] >= 0x80:
			if !utf8.FullRune(b) {
				return keys, b
			}
			_, n = utf8.DecodeRune(b)
		}
		keys = append(keys, string(b[:n]))
		b = b[n:]
	}
	return keys, nil
}

// runScreen fait vivre un écran au terminal : lines le dessine (à la largeur du terminal), key applique chaque touche,
// jusqu'à keyDone (nil, écran redessiné une dernière fois), keyQuit (errQuit), keyPrev (errBack, écran effacé) ou keyAside (errAside, écran effacé).
// Le terminal est remis dans son état
// d'origine en sortant, et sur SIGTERM ou SIGHUP.
func runScreen(in *os.File, out io.Writer, lines func(width int) []string, key func(string) int) error {
	fd := int(in.Fd())
	var old syscall.Termios
	if err := ioctl(fd, syscall.TCGETS, unsafe.Pointer(&old)); err != nil {
		return errors.New("pas de terminal")
	}
	raw := old
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG // Ctrl-C arrive comme une touche : on restaure avant de sortir
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 1, 0
	if err := ioctl(fd, syscall.TCSETS, unsafe.Pointer(&raw)); err != nil {
		return errors.New("mode touche par touche impossible")
	}
	restore := func() {
		_ = ioctl(fd, syscall.TCSETS, unsafe.Pointer(&old))
		fmt.Fprint(out, "\x1b[?7h\x1b[?25h") // lignes repliées de nouveau, curseur visible
	}
	defer restore()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sig)
	go func() {
		if _, ok := <-sig; ok {
			restore()
			fmt.Fprintln(out)
			os.Exit(143)
		}
	}()

	// Curseur caché, et lignes coupées au bord au lieu d'être repliées : le redessin remonte d'autant de lignes qu'il en a
	// écrit, même quand le terminal ne donne pas sa largeur (session SSH à 0 colonne) et que fit ne peut rien couper.
	fmt.Fprint(out, "\x1b[?25l\x1b[?7l")
	drawn := 0
	draw := func() {
		if drawn > 0 {
			fmt.Fprintf(out, "\x1b[%dA", drawn) // remonte au début de l'écran
		}
		ls := lines(termWidth(in))
		for _, s := range ls {
			fmt.Fprint(out, "\r\x1b[2K"+s+"\n")
		}
		fmt.Fprint(out, "\x1b[J") // un écran plus court que le précédent ne laisse rien dessous
		drawn = len(ls)
	}
	draw()
	buf := make([]byte, 256)
	var pending []byte
	for {
		n, err := in.Read(buf)
		if err != nil || n == 0 {
			return errQuit
		}
		var keys []string
		keys, pending = splitKeys(append(pending, buf[:n]...))
		if len(pending) == 1 && pending[0] == 0x1b { // Échap seule, ou le début d'une flèche ?
			more := readSoon(fd, &raw)
			if len(more) == 0 {
				keys, pending = append(keys, keyEsc), nil
			} else {
				var next []string
				next, pending = splitKeys(append(pending, more...))
				keys = append(keys, next...)
			}
		}
		if len(pending) > 16 { // pas une séquence connue : on l'oublie
			pending = nil
		}
		for _, k := range keys { // une lecture peut porter plusieurs touches (flèche maintenue, frappe rapide)
			switch r := key(k); r {
			case keyDone:
				draw()
				return nil
			case keyQuit:
				return errQuit
			case keyPrev, keyAside:
				fmt.Fprintf(out, "\x1b[%dA\r\x1b[J", drawn)
				return map[int]error{keyPrev: errBack, keyAside: errAside}[r]
			}
		}
		draw()
	}
}

// readSoon : ce qui arrive au terminal dans le dixième de seconde (rien : la touche était seule).
func readSoon(fd int, raw *syscall.Termios) []byte {
	soon := *raw
	soon.Cc[syscall.VMIN], soon.Cc[syscall.VTIME] = 0, 1
	if err := ioctl(fd, syscall.TCSETS, unsafe.Pointer(&soon)); err != nil {
		return nil
	}
	defer func() { _ = ioctl(fd, syscall.TCSETS, unsafe.Pointer(raw)) }()
	buf := make([]byte, 64)
	n, err := syscall.Read(fd, buf)
	if err != nil || n <= 0 {
		return nil
	}
	return buf[:n]
}
