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
)

// Liste à cocher de `init` : flèches pour se déplacer, Espace pour cocher, m pour le mode de la ligne, d pour son délai,
// a pour tout cocher ou tout décocher, Entrée pour valider, q pour quitter. Les piles qui ont quelque chose à suivre sont cochées
// d'avance en notify : Entrée tout de suite suffit dans le cas courant ; « auto » ne vient que d'un appui sur m.
// La logique (pickList) est séparée du terminal (runChecklist) pour être testée sans terminal.

// pickList : l'état de la liste. Seules les piles qui ont un service à suivre sont dans la liste ; les autres sont
// affichées en dessous, pour information. Une pile de plusieurs services s'ouvre (→) sur ses services (ou groupes de
// services liés) : Espace les suit ou non, m leur donne un mode à part.
type pickList struct {
	rows  []*candidate // sélectionnables
	other []*candidate // rien à suivre : affichées, jamais cochables
	cur   int          // position dans visibleItems() ; -1 : écran final, la liste entière
	def   string       // délai commun (racine du fichier)
	// height : hauteur du terminal (0 : inconnue). Plus haute que lui, la liste défile autour du curseur : le redessin
	// remonte d'autant de lignes qu'il en a écrit, ce qu'un terminal ne fait pas au-delà de son bord haut.
	height int
}

// pickItem : une ligne de la liste : une pile, ou l'un de ses services (sub non nil).
type pickItem struct {
	c   *candidate
	sub *subRow
}

// bareName : un nom utilisable tel quel dans un en-tête de table [pile.service].
var bareName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// openable : une pile de plusieurs services (ou groupes), aux noms utilisables dans le fichier.
func openable(c *candidate) bool {
	if len(c.subs) < 2 || !bareName.MatchString(c.st.Name) {
		return false
	}
	for _, sr := range c.subs {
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
		if c.open {
			for _, sr := range c.subs {
				out = append(out, pickItem{c: c, sub: sr})
			}
		}
	}
	return out
}

func newPickList(cands []*candidate, def string) *pickList {
	l := &pickList{def: def}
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
)

var nextMode = map[string]string{"notify": "auto", "auto": "manual", "manual": "notify"}

// effective : le mode qu'aura le service (le sien, sinon celui de la pile).
func effective(c *candidate, sr *subRow) string {
	if sr.mode != "" {
		return sr.mode
	}
	return c.mode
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
	l.cur = min(max(l.cur, 0), len(items)-1)
	it := items[l.cur]
	c := it.c
	switch k {
	case "\x1b[A", "\x1bOA", "k":
		l.cur = (l.cur + len(items) - 1) % len(items)
	case "\x1b[B", "\x1bOB", "j":
		l.cur = (l.cur + 1) % len(items)
	case "\x1b[C", "\x1bOC", "l":
		if it.sub == nil && openable(c) {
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
	case " ", "x":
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
		}
	case "m", "M":
		switch {
		case it.sub == nil && !c.chosen:
			c.chosen = true
		case it.sub == nil:
			c.mode = nextMode[c.mode]
		case !c.chosen || !it.sub.follow:
			c.chosen, it.sub.follow = true, true
		default:
			it.sub.mode = nextMode[effective(c, it.sub)]
			if it.sub.mode == c.mode {
				it.sub.mode = "" // revenu au mode de la pile : plus de réglage à part
			}
		}
	case "d", "D":
		switch {
		case !c.chosen || (it.sub != nil && !it.sub.follow): // comme m : d'abord cocher la ligne
			c.chosen = true
			if it.sub != nil {
				it.sub.follow = true
			}
		case it.sub == nil:
			c.delay = nextDelay(stackDelay(c, l.def))
			if c.delay == l.def {
				c.delay = "" // revenu au délai commun
			}
		default:
			it.sub.delay = nextDelay(subDelay(c, it.sub, l.def))
			if it.sub.delay == stackDelay(c, l.def) {
				it.sub.delay = ""
			}
		}
	case "a", "A":
		all := true
		for _, r := range l.rows {
			all = all && r.chosen
		}
		for _, r := range l.rows {
			r.chosen = !all
		}
	case "\r", "\n":
		return keyDone
	case "q", "Q", "\x03", "\x04": // q, Ctrl-C, Ctrl-D
		return keyQuit
	}
	return keyContinue
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func visible(s string) int { return utf8.RuneCountInString(ansi.ReplaceAllString(s, "")) }

// fit coupe une ligne trop large pour le terminal (une ligne repliée fausserait le redessin) : les détails d'abord.
func fit(head, extra string, width int) string {
	if width <= 0 || visible(head+extra) < width {
		return head + extra
	}
	if visible(head) < width {
		return head
	}
	plain := []rune(ansi.ReplaceAllString(head, ""))
	return string(plain[:max(0, width-1)])
}

// customized : des services de la pile ont des réglages à part (non suivis, autre mode).
func customized(c *candidate) bool {
	for _, sr := range c.subs {
		if !sr.follow || sr.mode != "" || sr.delay != "" {
			return true
		}
	}
	return false
}

// pickKeys : les touches de la liste.
var pickKeys = []string{"↑↓ bouger", "Espace cocher", "→ services", "m mode", "d délai", "a tout", "Entrée valider", "q quitter"}

// lines : l'écran de la liste (titre, une ligne par pile et par service ouvert, total), en bandeau, chaque ligne tenant
// dans width.
func (l *pickList) lines(p palette, width int) []string {
	inner := 0 // largeur laissée aux lignes, après la barre du bandeau
	if width > 0 {
		inner = max(1, width-4)
	}
	// les touches : à côté du titre si elles y tiennent, sinon repliées en bas ; plus sur l'écran final
	out := []string{p.title("Piles à suivre", strings.Join(pickKeys, " · "))}
	var legend []string
	switch {
	case l.cur < 0:
		out[0] = p.title("Piles à suivre", "")
	case width > 0 && visible(out[0]) >= width:
		out[0] = fit(p.title("Piles à suivre", ""), "", width)
		for _, k := range wrapItems(pickKeys, " · ", width-5) {
			legend = append(legend, "    "+p.dim(fit(k, "", width-4)))
		}
	}
	out = append(out, p.bar(""))
	nameW := 0
	for _, c := range append(append([]*candidate{}, l.rows...), l.other...) {
		nameW = max(nameW, utf8.RuneCountInString(c.st.Name)+2) // + « ▸ »
	}
	nameW = min(nameW, 26)
	pad := func(s string, w int) string { return s + strings.Repeat(" ", max(0, w-utf8.RuneCountInString(s))) }
	modeW := 0 // la colonne ne s'élargit que si « ne rien faire » y est
	for _, m := range []string{"notify", "auto"} {
		modeW = max(modeW, visible(modeWord(m)))
	}
	for _, it := range l.visibleItems() {
		m := it.c.mode
		if it.sub != nil {
			m = effective(it.c, it.sub)
		}
		modeW = max(modeW, visible(modeWord(m)))
	}
	modeCol := func(m string, own bool) string {
		if own {
			return p.modeName(m) + strings.Repeat(" ", max(0, modeW-visible(modeWord(m))))
		}
		return p.dim(pad(modeWord(m), modeW))
	}
	delayCol := func(d string, own bool) string {
		if own {
			return p.delay(pad(shortDelay(d), 4))
		}
		return p.dim(pad(shortDelay(d), 4))
	}
	none := p.dim(pad("—", modeW)) + "   " + p.dim(pad("—", 4))
	auto, n := 0, 0
	curLine := -1
	for i, it := range l.visibleItems() {
		c := it.c
		ptr := "  "
		if i == l.cur {
			ptr = p.wrap("1;36", "> ")
			curLine = len(out)
		}
		if it.sub != nil {
			sr := it.sub
			box, cols, note := "[ ]", none, p.dim("   non suivi")
			if c.chosen && sr.follow {
				box, note = p.ok("[x]"), ""
				cols = modeCol(effective(c, sr), sr.mode != "") + "   " + delayCol(subDelay(c, sr, l.def), sr.delay != "")
				if effective(c, sr) == "auto" && sr.mode != "" {
					auto++
				}
			}
			name := strings.Join(sr.names, " + ")
			if len(sr.names) > 1 {
				note += p.dim("   même image : mis à jour ensemble")
			}
			head := fmt.Sprintf("%s    %s %s   %s", ptr, box, pad(name, nameW+9), cols)
			out = append(out, p.bar(fit(head, note, inner)))
			continue
		}
		box, cols := "[ ]", none
		if c.chosen {
			n++
			box = p.ok("[x]")
			cols = modeCol(c.mode, true) + "   " + delayCol(stackDelay(c, l.def), c.delay != "")
			if c.mode == "auto" {
				auto++
			}
		}
		label := c.st.Name
		if openable(c) {
			label += map[bool]string{true: " ▾", false: " ▸"}[c.open]
		}
		name := pad(label, nameW)
		if c.chosen {
			name = p.cyan(name)
		}
		if i == l.cur {
			name = p.wrap("1;36", pad(label, nameW))
		}
		count := fmt.Sprintf("%d %s", len(c.follow), plural(len(c.follow), "service ", "services"))
		head := fmt.Sprintf("%s%s %s   %s   %s", ptr, box, name, count, cols)
		extra := details(p, c)
		if c.chosen && !c.open && customized(c) {
			extra = p.dim("   réglages par service (→)") + extra
		}
		out = append(out, p.bar(fit(head, extra, inner)))
	}
	if len(l.other) > 0 {
		out = append(out, p.bar(""))
	}
	for _, c := range l.other {
		head := p.dim(fmt.Sprintf("      %s   %s", pad(c.st.Name, nameW), "—         "))
		out = append(out, p.bar(fit(head, details(p, c), inner)))
	}
	total := fmt.Sprintf("%d %s %s · délai commun %s", n, plural(n, "pile", "piles"), plural(n, "cochée", "cochées"), humanDelay(l.def))
	if auto > 0 {
		total += fmt.Sprintf(" · %d en auto", auto)
	}
	return l.window(p, out, curLine, append([]string{p.bar(""), p.end(fit(total, "", inner))}, legend...))
}

// window : l'écran entier s'il tient dans le terminal (ou sur l'écran final), sinon le titre, les lignes autour du
// curseur entre « ↑ … » et « ↓ … », et le total, en height-1 lignes.
func (l *pickList) window(p palette, out []string, curLine int, foot []string) []string {
	return scrollWindow(p, l.height, out, curLine, foot)
}

func scrollWindow(p palette, height int, out []string, curLine int, foot []string) []string {
	const head = 2 // titre et ligne vide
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
	w := append([]string{}, out[:head]...)
	w = append(w, more("↑", start))
	w = append(w, body[start:start+room]...)
	w = append(w, more("↓", len(body)-start-room))
	return append(w, foot...)
}

// details : services écartés (groupés par raison) et erreurs, comme le tableau des piles.
func details(p palette, c *candidate) string {
	var reasons []string
	byReason := map[string][]string{}
	for _, ex := range c.excludedRaw {
		r := shortReason(ex.reason)
		if byReason[r] == nil {
			reasons = append(reasons, r)
		}
		byReason[r] = append(byReason[r], ex.name)
	}
	var cols []string
	if len(c.follow) == 0 && len(c.problemsRaw) == 0 {
		why := "rien à suivre"
		if len(reasons) > 0 {
			why += " (" + strings.Join(reasons, ", ") + ")"
		}
		cols = append(cols, p.dim(why))
	} else {
		for _, r := range reasons {
			names := byReason[r]
			cols = append(cols, p.dim(fmt.Sprintf("%s %s (%s)", strings.Join(names, ", "), plural(len(names), "écarté", "écartés"), r)))
		}
	}
	var pbs []string
	byPb := map[string][]string{}
	for _, pb := range c.problemsRaw {
		s := shortProblem(pb.reason)
		if byPb[s] == nil {
			pbs = append(pbs, s)
		}
		byPb[s] = append(byPb[s], pb.name)
	}
	for _, s := range pbs {
		cols = append(cols, p.bad("✗ "+strings.Join(byPb[s], ", ")+" : "+s))
	}
	if len(cols) == 0 {
		return ""
	}
	return "   " + strings.Join(cols, "   ")
}

// termWidth : largeur du terminal (0 : inconnue).
func termWidth(f *os.File) int { return int(winSize(f).col) }

// termHeight : nombre de lignes du terminal, 0 si inconnu.
func termHeight(f *os.File) int { return int(winSize(f).row) }

func winSize(f *os.File) (ws struct{ row, col, x, y uint16 }) {
	_ = ioctl(int(f.Fd()), syscall.TIOCGWINSZ, unsafe.Pointer(&ws)) // en cas d'échec : zéros, taille inconnue
	return ws
}

var errQuit = errors.New("quitté sans rien choisir")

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

// runChecklist affiche la liste au terminal et la fait vivre jusqu'à Entrée (nil) ou q / Ctrl-C (errQuit).
func runChecklist(in *os.File, out io.Writer, p palette, l *pickList) error {
	return runScreen(in, out, func(w int) []string { l.height = termHeight(in); return l.lines(p, w) }, func(k string) int {
		r := l.key(k)
		if r == keyDone {
			l.cur = -1 // plus de pointeur sur l'écran final
		}
		return r
	})
}

// runDelayPick : le choix du délai commun au terminal.
func runDelayPick(in *os.File, out io.Writer, p palette, d *delayPick) error {
	return runScreen(in, out, func(w int) []string { return d.lines(p, w) }, d.key)
}

// runScreen fait vivre un écran au terminal : lines le dessine (à la largeur du terminal), key applique chaque touche,
// jusqu'à keyDone (nil, écran redessiné une dernière fois) ou keyQuit (errQuit). Le terminal est remis dans son état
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
			switch key(k) {
			case keyDone:
				draw()
				return nil
			case keyQuit:
				return errQuit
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

// delayPick : le délai commun, choisi avant la liste parmi delayChoices (← →, Entrée).
type delayPick struct{ cur int }

func newDelayPick(def string) *delayPick {
	i := slices.Index(delayChoices, def)
	if i < 0 {
		i = slices.Index(delayChoices, defaultDelay)
	}
	return &delayPick{cur: i}
}

func (d *delayPick) value() string { return delayChoices[d.cur] }

func (d *delayPick) key(k string) int {
	switch k {
	case "\x1b[D", "\x1bOD", "h":
		d.cur = max(d.cur-1, 0)
	case "\x1b[C", "\x1bOC", "l", " ", "\t":
		d.cur = min(d.cur+1, len(delayChoices)-1)
	case "\r", "\n":
		return keyDone
	case "q", "Q", "\x03", "\x04":
		return keyQuit
	}
	return keyContinue
}

func (d *delayPick) lines(p palette, width int) []string {
	inner := 0
	if width > 0 {
		inner = max(1, width-4)
	}
	var opts []string
	for i, c := range delayChoices {
		if i == d.cur {
			opts = append(opts, p.wrap("1;35", "‹ "+humanDelay(c)+" ›"))
		} else {
			opts = append(opts, p.dim("  "+humanDelay(c)+"  "))
		}
	}
	out := []string{fit(p.title("Délai avant d'installer une nouvelle version, en auto", ""), "", width)}
	for _, l := range wrapWords("Une nouvelle version doit rester identique ce temps-là : retirée ou corrigée entre-temps, "+
		"elle n'est jamais installée. En mode prévenir, vous êtes prévenu tout de suite.", min(90, cmp.Or(max(0, inner-1), 90))) {
		out = append(out, p.bar(fit(l, "", inner)))
	}
	out = append(out, p.bar(""))
	keys := "← → choisir · Entrée valider"
	if row := strings.Join(opts, " "); inner > 0 && visible(row)+3+visible(keys) >= inner {
		out = append(out, p.bar(fit(row, "", inner)), p.bar(fit(p.dim(keys), "", inner)))
	} else {
		out = append(out, p.bar(row+"   "+p.dim(keys)))
	}
	return append(out, p.end(fit(p.dim("ensuite, d dans la liste : un autre délai pour une pile ou un service"), "", inner)))
}
