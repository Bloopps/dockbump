package cli

import (
	"fmt"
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
	flat  bool // sans barre à gauche : init
}

func newPalette(env *Env) palette {
	f, isFile := env.Stdout.(*os.File)
	if !isFile || !env.IsTerminal(f) {
		return palette{}
	}
	return palette{on: env.Getenv("NO_COLOR") == "" && env.Getenv("TERM") != "dumb", width: termWidth(f)}
}

// wrapped replie un texte (sans couleur) pour qu'il tienne dans le bandeau, après used colonnes. Les commandes et les liens ne
// passent jamais par ici : coupés, ils ne se copient plus.
func (p palette) wrapped(s string, used int) []string {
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
	if !p.on {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}
func (p palette) ok(s string) string   { return p.wrap("32", s) }
func (p palette) warn(s string) string { return p.wrap("33", s) }
func (p palette) bad(s string) string  { return p.wrap("31", s) }
func (p palette) dim(s string) string  { return p.wrap("2", s) }

// dockerBlue : le bleu de Docker (#1D63ED), au plus près dans la palette de 256 couleurs. Tous les terminaux la connaissent, et sudo
// efface COLORTERM, qui annoncerait les couleurs exactes. Vert, orange et rouge gardent leur sens : réussi, attention, échec.
const dockerBlue = "38;5;27"

func (p palette) accent(s string) string { return p.wrap(dockerBlue, s) }

// strong : titres, ligne choisie, commandes et liens à copier (le gras les garde lisibles sur fond noir).
func (p palette) strong(s string) string { return p.wrap("1;"+dockerBlue, s) }

// Bandeau : chaque section commence par « ◆ Titre », ses lignes sont précédées d'une barre, une note éventuelle la ferme.
func (p palette) title(t, aside string) string {
	l := " " + p.strong("◆ "+t)
	if aside != "" {
		l += "   " + p.dim(aside)
	}
	return l
}

func (p palette) bar(s string) string {
	if p.flat {
		return strings.TrimRight("   "+s, " ")
	}
	if s == "" {
		return " " + p.accent("│")
	}
	return " " + p.accent("│") + "  " + s
}

func (p palette) end(s string) string {
	if s == "" {
		return " " + p.accent("╰─")
	}
	return " " + p.accent("╰─") + " " + s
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

// modeName : prévenir en bleu, auto en jaune (il installe), ne rien faire estompé.
func (p palette) modeName(m string) string {
	switch m {
	case "notify":
		return p.accent(modeWord(m))
	case "auto":
		return p.warn(modeWord(m))
	}
	return p.dim(modeWord(m))
}

func (p palette) delay(s string) string { return p.accent(s) }

// delayChoices : les délais proposés par init (d les fait tourner dans la liste détaillée) ; tout autre se règle avec edit.
var delayChoices = []string{"1d", "3d", "7d", "14d"}

const defaultDelay = "3d"

// nextDelay : le délai suivant de delayChoices (3 j → 7 j → 14 j → 1 j).
func nextDelay(d string) string {
	i := slices.Index(delayChoices, d)
	return delayChoices[(i+1)%len(delayChoices)]
}

// humanDelay : « 1 jour », « 3 jours » ; une autre durée telle quelle.
func humanDelay(d string) string {
	if n, ok := strings.CutSuffix(d, "d"); ok {
		if v, err := strconv.Atoi(n); err == nil {
			return n + " " + plural(v, "jour", "jours")
		}
	}
	return d
}

// shortDelay : « 3 j » pour la colonne de la liste.
func shortDelay(d string) string {
	if n, ok := strings.CutSuffix(d, "d"); ok {
		return n + " j"
	}
	return d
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
	p.para(p.mark(k)+" ", k.label+" — "+k.detail, nil, log)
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
		problemLines(p, k, add)
		if k.level == blocking {
			blocked++
		}
	}
	if len(fine) > 0 && blocked == 0 {
		log(p.answer(strings.Join(fine, " · ")))
	}
	if len(wrong) > 0 {
		log("")
		log(p.title("À régler sur ce serveur", ""))
		log("")
		for _, l := range wrong {
			log(l)
		}
	}
	return blocked
}

// shortReason : la raison d'une exclusion d'office en quelques mots.
const reasonDB = "base de données"

func shortReason(excluded string) string {
	switch r := strings.ToLower(excluded); {
	case strings.Contains(r, "base de données"):
		return reasonDB
	case strings.Contains(r, "épinglée"):
		return "version figée dans son fichier compose"
	case strings.Contains(r, "construite") || strings.Contains(r, "jamais tirée"):
		return "image construite sur ce serveur"
	case strings.Contains(r, "watchtower"):
		return "outil de mise à jour"
	case strings.Contains(r, "socket"):
		return "proxy d'accès à Docker"
	}
	return firstClause(excluded)
}

var missingFile = regexp.MustCompile(`open ([^:\s]+): no such file or directory`)

// shortProblem : un problème de détection en une ligne (fichier absent : son nom).
func shortProblem(pb string) string {
	if m := missingFile.FindStringSubmatch(pb); m != nil {
		return filepath.Base(m[1]) + " introuvable"
	}
	return textutil.CleanText(pb, 70)
}

func plural(n int, one, many string) string {
	if n == 1 {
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
		note := aside(p, c)
		if len(c.follow) == 0 && len(c.problemsRaw) == 0 {
			note = "   " + p.dim("rien à suivre : ") + strings.TrimSpace(note)
		}
		log(p.bar(strings.TrimRight(fmt.Sprintf("%*d. %s", numW, i+1, padRight(c.st.Name, width))+note, " ")))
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

// delayChoicesAnd : les délais de byDelay, du plus court au plus long (ceux de delayChoices d'abord).
func delayChoicesAnd(byDelay map[string][]string) []string {
	var out []string
	for _, d := range delayChoices {
		if byDelay[d] != nil {
			out = append(out, d)
		}
	}
	for d := range byDelay {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}
