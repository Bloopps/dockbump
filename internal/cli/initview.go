package cli

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Affichage de `init` : une ligne par groupe quand tout va bien, une ligne par problème, rien sur ce que l'installation
// va régler elle-même, et ce qui reste à faire regroupé à la fin. `init --check` garde le détail ligne par ligne.

// palette : couleurs sur un terminal (NO_COLOR et TERM=dumb les coupent), rien ailleurs (tests, journaux). width : largeur du
// terminal (0 : inconnue, ou pas un terminal : rien n'est replié).
type palette struct {
	on    bool
	width int
	task  string // à côté de l'étiquette, en haut d'une question (« installation » par défaut)
	flat  bool   // sans barre à gauche : init, et tout ce qui est hors d'un cadre
	tty   bool   // terminal capable de cadres (frame.go)
	links bool   // les adresses deviennent des liens (clickable)
	light bool   // fond clair annoncé par le terminal
	frame bool   // dans un cadre, de cols colonnes
	cols  int
}

func newPalette(env *Env) palette {
	f, isFile := env.Stdout.(*os.File)
	if !isFile || !env.IsTerminal(f) {
		return palette{}
	}
	if env.Getenv("TERM") == "dumb" {
		return palette{width: termWidth(f)}
	}
	return palette{on: env.Getenv("NO_COLOR") == "", width: termWidth(f), flat: true, tty: true, links: env.Getenv("TERM") != "linux", light: lightBackground(env.Getenv("COLORFGBG"))}
}

// lightBackground lit COLORFGBG (« texte;fond »), que certains terminaux remplissent : 7 et 9 à 15 sont des fonds clairs. Absent, le
// fond est supposé sombre.
func lightBackground(v string) bool {
	n, err := strconv.Atoi(v[strings.LastIndex(v, ";")+1:])
	return err == nil && (n == 7 || n >= 9 && n <= 15)
}

// tone : le code de couleur selon le fond du terminal.
func (p palette) tone(dark, light string) string {
	if p.light {
		return light
	}
	return dark
}

// wrapped replie un texte (sans couleur) pour qu'il tienne dans le bandeau, après used colonnes. Les commandes et les liens ne
// passent jamais par ici : coupés, ils ne se copient plus.
func (p palette) wrapped(s string, used int) []string {
	if p.frame {
		return wrapWords(s, max(10, p.inner()-used))
	}
	if p.width <= 0 {
		return []string{s}
	}
	return wrapWords(s, max(20, p.width-5-used))
}

// para : un texte dans le bandeau, sa première ligne après first, les suivantes alignées dessous ; style : sa couleur (nil : aucune).
func (p palette) para(first, s string, style func(string) string, log func(string)) {
	w := visible(first)
	for i, l := range p.wrapped(s, w) {
		if style != nil {
			l = style(l)
		}
		if i > 0 {
			first = strings.Repeat(" ", w)
		}
		log(p.bar(first + l))
	}
}

func (p palette) wrap(code, s string) string {
	if !p.on || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Couleurs de la palette de 256, que tous les terminaux connaissent (sudo efface COLORTERM, qui annoncerait les couleurs exactes) :
// adoucies sur fond sombre, plus soutenues sur fond clair. Vert, ambre et rouge gardent leur sens : réussi, attention, échec.
func (p palette) green() string { return p.tone("38;5;114", "38;5;28") }
func (p palette) amber() string { return p.tone("38;5;179", "38;5;130") }
func (p palette) blue() string  { return p.tone("38;5;111", "38;5;26") }
func (p palette) grey() string  { return p.tone("38;5;245", "38;5;242") }

func (p palette) ok(s string) string   { return p.wrap(p.green(), s) }
func (p palette) warn(s string) string { return p.wrap(p.amber(), s) }
func (p palette) bad(s string) string  { return p.wrap(p.tone("38;5;210", "38;5;160"), s) }
func (p palette) dim(s string) string  { return p.wrap(p.grey(), s) }

// rail : les traits des cadres.
func (p palette) rail(s string) string { return p.wrap(p.tone("38;5;240", "38;5;250"), s) }

func (p palette) accent(s string) string { return p.wrap(p.blue(), s) }

// strong : titres, ligne choisie, commandes et liens à copier.
func (p palette) strong(s string) string { return p.wrap("1;"+p.blue(), s) }

// Une section : son titre, ses lignes, sa fin. Dans un cadre au terminal ; sinon « ◆ Titre », puis des lignes précédées d'une barre.
func (p palette) title(t, aside string) string {
	if p.frame {
		return p.titled(p.blue(), t, aside)
	}
	l := " " + p.strong("◆ "+t)
	if aside != "" {
		l += "   " + p.dim(aside)
	}
	return l
}

func (p palette) bar(s string) string {
	switch {
	case p.frame:
		left := " " + p.rail("│") + "  "
		if visible(s) > p.inner()+2 { // une commande ou un lien, jamais coupé : il passe par-dessus le bord
			return left + s
		}
		return left + padRight(s, p.inner()+2) + p.rail("│")
	case p.flat && p.tty:
		return strings.TrimRight(" "+s, " ")
	case p.flat:
		return strings.TrimRight("   "+s, " ")
	case s == "":
		return " " + p.accent("│")
	}
	return " " + p.accent("│") + "  " + s
}

func (p palette) end(s string) string {
	switch {
	case p.frame:
		return " " + p.rail("╰"+strings.Repeat("─", p.cols-3)+"╯")
	case s == "":
		return " " + p.accent("╰─")
	}
	return " " + p.accent("╰─") + " " + s
}

// close ferme le cadre ; hors cadre, une section de init n'a pas de fin.
func (p palette) close(log func(string)) {
	if p.frame {
		log(p.end(""))
	}
}

// answer : la réponse donnée à une question.
func (p palette) answer(s string) string { return p.bar(p.ok("✓") + " " + s) }

// modeWord : le nom d'un mode pour l'utilisateur, le même partout (init, edit, list, page) ; notify, auto et manual restent les
// mots du fichier.
func modeWord(m string) string {
	for _, o := range modeOptions {
		if o.val == m {
			return o.label
		}
	}
	return m
}

// modeVerb : le même en un mot, pour les listes et le récapitulatif de init.
func modeVerb(m string) string {
	v, _, _ := strings.Cut(modeWord(m), " ")
	return v
}

// modeColor : le mode en un mot, dans sa couleur.
func (p palette) modeColor(m string) string {
	return p.paint(m, modeVerb(m))
}

func (p palette) delay(s string) string { return p.accent(s) }

// delayChoices : les délais proposés par init ; tout autre peut y être saisi (readDelay).
var delayChoices = []string{"1d", "3d", "7d", "14d"}

const defaultDelay = "3d"

// delayOptions : les délais courants et ceux-ci, du plus court au plus long, chacun une fois.
func delayOptions(more ...string) []string {
	out := slices.Clone(delayChoices)
	for _, d := range more {
		if !slices.ContainsFunc(out, func(o string) bool { return sameDelay(o, d) }) {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, byLength)
	return out
}

func seconds(d string) int64     { n, _ := textutil.ParseDuration(d); return n }
func byLength(a, b string) int   { return cmp.Compare(seconds(a), seconds(b)) }
func sameDelay(a, b string) bool { return seconds(a) == seconds(b) }
func noDelay(d string) bool      { return seconds(d) == 0 }

// typedDelay : « 5 », « 5 jours », « 12h », « 2 semaines ». Ni minutes, car la vérification passe toutes les heures, ni mois : « 1m » se lirait
// d'une façon ou de l'autre.
var typedDelay = regexp.MustCompile(`^([0-9]{1,5})\s*(|d|j|jours?|h|heures?|w|semaines?)$`)

const longestDelay = 365

// readDelay lit une durée saisie, et la rend telle qu'elle s'écrit dans le fichier : « 5d », « 12h », « 0 ». L'erreur se lit telle quelle.
func readDelay(text string) (string, error) {
	m := typedDelay.FindStringSubmatch(strings.ToLower(strings.TrimSpace(text)))
	if m == nil {
		return "", errors.New("Durée non reconnue. Exemples : 5 jours, 12 heures, 2 semaines.")
	}
	n, _ := strconv.Atoi(m[1])
	hours := n * 24
	switch {
	case strings.HasPrefix(m[2], "h"):
		hours = n
	case m[2] == "w" || strings.HasPrefix(m[2], "s"):
		hours = n * 7 * 24
	}
	switch {
	case hours > longestDelay*24:
		return "", fmt.Errorf("Délai trop long : %d jours au plus.", longestDelay)
	case hours == 0:
		return "0", nil
	case hours%24 == 0:
		return fmt.Sprintf("%dd", hours/24), nil
	}
	return fmt.Sprintf("%dh", hours), nil
}

// typedHours : « 23h-6h », « 22:30-05:00 », « de 23 h à 6 h ».
var typedHours = regexp.MustCompile(`^(?:de |entre )?` + typedHour + ` ?(?:-|–|à|a|et) ?` + typedHour + `$`)

const typedHour = `([0-9]{1,2})(?::([0-9]{2})| ?h(?:eures?)?(?: ?([0-9]{2}))?)?`

// readHours lit une plage saisie, et la rend telle qu'elle s'écrit dans le fichier : « 23:00-06:00 ». Une heure au moins : la vérification, qui
// installe, passe une fois par heure ; une plage plus courte pourrait ne jamais la voir passer. L'erreur se lit telle quelle.
func readHours(text string) (string, error) {
	m := typedHours.FindStringSubmatch(strings.Join(strings.Fields(strings.ToLower(text)), " "))
	if m == nil {
		return "", errors.New("Plage non reconnue. Exemple : 23h-6h.")
	}
	at := func(h, m1, m2 string) int { // en minutes ; -1 : cette heure n'existe pas
		hour, _ := strconv.Atoi(h)
		minute, _ := strconv.Atoi(m1 + m2)
		if hour > 24 || minute > 59 || hour == 24 && minute > 0 {
			return -1
		}
		return (hour*60 + minute) % day
	}
	from, to := at(m[1], m[2], m[3]), at(m[4], m[5], m[6])
	switch long := (to - from + day) % day; {
	case from < 0 || to < 0:
		return "", errors.New("Cette heure n'existe pas. Exemple : 23h-6h.")
	case long == 0:
		return "", errors.New("Le début et la fin sont identiques. Pour installer à tout moment, choisissez « À toute heure ».")
	case long < 60:
		return "", errors.New("Plage trop courte : une heure au moins, car la vérification passe une fois par heure.")
	}
	return fmt.Sprintf("%02d:%02d-%02d:%02d", from/60, from%60, to/60, to%60), nil
}

const day = 24 * 60 // en minutes

// humanDelay : « 1 jour », « 12 heures », « Aucun délai ». afterDelay : « après 1 jour », « sans délai ».
func humanDelay(d string) string {
	switch n, err := textutil.ParseDuration(d); {
	case err != nil:
		return d
	case n == 0:
		return "Aucun délai"
	case n%86400 != 0 && n%3600 == 0:
		return fmt.Sprintf("%d %s", n/3600, plural(int(n/3600), "heure", "heures"))
	}
	return durationText(d)
}

func afterDelay(d string) string {
	if noDelay(d) {
		return "sans délai"
	}
	return "après " + humanDelay(d)
}

// shortDelay : « 3 j », « 12 h », pour la colonne de la liste.
func shortDelay(d string) string {
	if n := seconds(d); n > 0 && n%86400 == 0 {
		return fmt.Sprintf("%d j", n/86400)
	}
	return durationText(d)
}

func (p palette) mark(k check) string {
	switch {
	case k.ok:
		return p.ok("✓")
	case k.level == blocking:
		return p.bad("✗")
	default:
		return p.warn("⚠")
	}
}

// problemLines : un contrôle en échec, et la commande qui le corrige.
func problemLines(p palette, k check, log func(string)) {
	p.para(p.mark(k)+" ", k.label+" : "+k.detail, nil, log)
	if k.fix != "" {
		log(p.bar("    " + p.dim("→ ") + p.strong(k.fix)))
	}
}

// laterIDs : ce qui se règle après l'écriture du fichier (rappelé à la fin), jamais un problème d'installation.
var laterIDs = []string{"webhook", "creds", "timer", "token"}

// serverSection : une seule ligne si tout va bien ; sinon chaque problème avec sa solution, y compris les contrôles
// d'installation que init ne règle pas lui-même. Renvoie le nombre de points bloquants.
func serverSection(p palette, checks []check, steps []installStep, log func(string)) int {
	handled := map[string]bool{}
	for _, s := range steps {
		switch s.kind {
		case "bin":
			handled["bin"] = true
		case "unit":
			handled["units"] = true
		}
	}
	f := p.screen(p.width, frameWidth)
	var fine, wrong []string
	blocked := 0
	add := func(s string) { wrong = append(wrong, s) }
	for _, k := range checks {
		if k.ok {
			v := strings.TrimPrefix(strings.TrimPrefix(k.detail, "démon joignable, "), "version ")
			switch k.id() {
			case "docker":
				fine = append(fine, "Docker "+v)
			case "compose":
				fine = append(fine, "Compose "+v)
			case "net":
				if !slices.Contains(fine, "Internet") {
					fine = append(fine, "Internet")
				}
			}
			continue
		}
		if slices.Contains(laterIDs, k.id()) || handled[k.id()] {
			continue
		}
		problemLines(f, k, add)
		if k.level == blocking {
			blocked++
		}
	}
	if len(fine) > 0 && blocked == 0 {
		if p.tty {
			for _, l := range p.answered("Serveur", strings.Join(fine, " · ")) {
				log(l)
			}
		} else {
			log(p.answer(strings.Join(fine, " · ")))
		}
	}
	if len(wrong) > 0 {
		log("")
		log(f.titled(f.amber(), "Points à corriger sur ce serveur", ""))
		log(f.gap())
		for _, l := range wrong {
			log(l)
		}
		f.close(log)
	}
	return blocked
}

// shortReason : la raison d'une exclusion d'office en quelques mots.
func shortReason(excluded string) string {
	switch r := strings.ToLower(excluded); {
	case strings.HasPrefix(r, "base de données"): // avant les autres : sa raison cite un nom d'image
		return strings.Replace(firstClause(excluded), "base de données", "base", 1)
	case strings.Contains(r, "épinglée"):
		return "version figée"
	case strings.HasPrefix(r, "image construite") || strings.HasPrefix(r, "image locale"):
		return "image locale"
	case strings.Contains(r, "watchtower"):
		return "outil de mise à jour"
	}
	return firstClause(excluded)
}

var missingFile = regexp.MustCompile(`open ([^:\s]+): no such file or directory`)

// absentFile : le fichier absent dont parle ce problème ; "" : un autre problème.
func absentFile(pb string) string {
	if m := missingFile.FindStringSubmatch(pb); m != nil {
		return textutil.CleanText(m[1], 200)
	}
	return ""
}

// shortProblem : un problème de détection en peu de mots (fichier absent : son nom, et où il est attendu).
func shortProblem(pb string) string {
	if file := absentFile(pb); file != "" {
		if dir, name := filepath.Split(file); dir != "" {
			return name + " introuvable dans " + filepath.Clean(dir)
		}
		return file + " introuvable"
	}
	return textutil.CleanText(pb, 200)
}

func plural(n int, one, many string) string {
	if n < 2 {
		return one
	}
	return many
}

// stacksTable : les piles trouvées, numérotées, avec ce qui n'est pas suivi et les erreurs.
func stacksTable(p palette, cands []*candidate, log func(string)) {
	width := 0
	for _, c := range cands {
		width = max(width, visible(c.st.Name))
	}
	numW := len(strconv.Itoa(len(cands)))
	for i, c := range cands {
		note := aside(p, c, less(p.room(p.width, 4), numW+width+6))
		if len(c.follow) == 0 && len(c.problemsRaw) == 0 {
			note = "   " + p.dim("non suivie : ") + strings.TrimSpace(note)
		}
		line := fmt.Sprintf("%*d. %s", numW, i+1, padRight(c.st.Name, width))
		pbs := problems(p, c)
		if !p.frame {
			for i, pb := range pbs {
				note += map[bool]string{true: "   ", false: " · "}[i == 0 && note == ""] + pb.style(pb.text)
			}
			log(p.bar(strings.TrimRight(line+note, " ")))
			continue
		}
		room := p.room(p.width, 4)
		log(p.bar(strings.TrimRight(fit(line, note, room), " ")))
		for _, l := range p.beside(strings.Repeat(" ", numW+2), pbs, room) {
			log(l)
		}
	}
}

// parseModes : « » (tout en notify), « auto » (toutes), « 2=auto, 5=manual » (numéros de la liste, parmi les piles
// choisies). Renvoie numéro (0-based) → mode, et le mode commun s'il est donné seul.
func parseModes(a string, chosen []int) (map[int]string, string, bool) {
	a = strings.TrimSpace(strings.ToLower(a))
	out := map[int]string{}
	if a == "" {
		return out, "", true
	}
	if slices.Contains(config.Modes, a) {
		return out, a, true
	}
	for _, f := range strings.FieldsFunc(a, func(r rune) bool { return r == ',' || r == ' ' }) {
		num, mode, ok := strings.Cut(f, "=")
		i, err := strconv.Atoi(num)
		if !ok || err != nil || !slices.Contains(chosen, i-1) || !slices.Contains(config.Modes, mode) {
			return nil, "", false
		}
		out[i-1] = mode
	}
	return out, "", true
}

// delaysOf : les délais de ces groupes, du plus court au plus long.
func delaysOf(groups map[string][]string) []string {
	return slices.SortedFunc(maps.Keys(groups), func(a, b string) int { return cmp.Or(byLength(a, b), cmp.Compare(a, b)) })
}
