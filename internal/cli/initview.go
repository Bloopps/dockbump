package cli

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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

// delayChoices : les délais proposés par init (d les fait tourner) ; tout autre se règle avec edit.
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

// laterIDs : ce qui se règle après l'écriture du fichier (« Reste à faire »), jamais un problème d'installation.
var laterIDs = []string{"webhook", "creds", "timer", "token"}

// serverSection : Docker, Compose, registres et réseau en deux lignes si tout va bien ; chaque problème sinon, puis les
// contrôles d'installation en échec que le plan ne règle pas. Renvoie le nombre de points bloquants.
func serverSection(p palette, checks []check, steps []installStep, log func(string)) int {
	by := map[string][]check{}
	for _, k := range checks {
		by[k.id()] = append(by[k.id()], k)
	}
	log(p.title("Serveur", ""))
	var tools []string
	for _, id := range []string{"docker", "compose", "registry"} {
		for _, k := range by[id] {
			if !k.ok {
				continue
			}
			v := strings.TrimPrefix(strings.TrimPrefix(k.detail, "démon joignable, "), "version ")
			switch id {
			case "docker":
				tools = append(tools, "Docker "+v)
			case "compose":
				tools = append(tools, "Compose "+v)
			default:
				tools = append(tools, strings.TrimPrefix(k.detail, "docker "))
			}
		}
	}
	if len(tools) > 0 {
		log(p.bar(p.ok("✓") + " " + strings.Join(tools, " · ")))
	}
	blocked := 0
	for _, id := range []string{"docker", "compose", "registry"} {
		for _, k := range by[id] {
			if !k.ok {
				problemLines(p, k, log)
				blocked++
			}
		}
	}
	netOK := true
	for _, k := range by["net"] {
		if !k.ok {
			netOK = false
			problemLines(p, k, log)
		}
	}
	if netOK && len(by["net"]) > 0 {
		log(p.bar(p.ok("✓") + " GitHub et Docker Hub joignables"))
	}
	covered := map[string]bool{}
	for _, s := range steps {
		switch s.kind {
		case "bin":
			covered["bin"] = true
		case "unit":
			covered["units"] = true
		}
	}
	for _, k := range checks {
		if k.ok || slices.Contains(laterIDs, k.id()) || slices.Contains([]string{"docker", "compose", "registry", "net"}, k.id()) {
			continue
		}
		if covered[k.id()] {
			continue
		}
		problemLines(p, k, log)
		if k.level == blocking {
			blocked++
		}
	}
	log(p.end(""))
	return blocked
}

// planSection : « Ce que je vais faire », les dossiers sur une seule ligne.
func planSection(p palette, steps []installStep, log func(string)) {
	log("")
	log(p.title("Ce que je vais faire", ""))
	var dirs []string
	for _, s := range steps {
		if s.kind == "dir" {
			dirs = append(dirs, s.path)
			continue
		}
		p.para("• ", s.what, nil, log)
	}
	if len(dirs) > 0 {
		p.para("• ", "créer "+strings.Join(dirs, ", "), nil, log)
	}
	log(p.end(""))
}

// shortReason : la raison d'une exclusion d'office en quelques mots.
func shortReason(excluded string) string {
	switch r := strings.ToLower(excluded); {
	case strings.Contains(r, "base de données"):
		return "base de données"
	case strings.Contains(r, "épinglée"):
		return "épinglée par digest"
	case strings.Contains(r, "construite") || strings.Contains(r, "jamais tirée"):
		return "construite ici"
	case strings.Contains(r, "watchtower"):
		return "Watchtower"
	case strings.Contains(r, "socket"):
		return "proxy du socket"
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

// stacksTable : une ligne par pile : numéro, nom, services suivis, puis écartés (groupés par raison) et erreurs.
func stacksTable(p palette, cands []*candidate, log func(string)) {
	log("")
	log(p.title("Piles Compose trouvées", ""))
	log(p.bar(""))
	width := 0
	for _, c := range cands {
		width = max(width, utf8.RuneCountInString(c.st.Name))
	}
	width = min(width, 24)
	numW := len(strconv.Itoa(len(cands)))
	for i, c := range cands {
		name := c.st.Name + strings.Repeat(" ", max(0, width-utf8.RuneCountInString(c.st.Name)))
		count := "—         " // colonne de largeur fixe : les lignes restent alignées
		if n := len(c.follow); n > 0 {
			count = fmt.Sprintf("%d %s", n, plural(n, "service ", "services"))
		}
		cols := []string{count}
		var reasons []string
		byReason := map[string][]string{}
		for _, ex := range c.excludedRaw {
			r := shortReason(ex.reason)
			if byReason[r] == nil {
				reasons = append(reasons, r)
			}
			byReason[r] = append(byReason[r], ex.name)
		}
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
		log(p.bar(strings.TrimRight(fmt.Sprintf("%*d  %s   %s", numW, i+1, name, strings.Join(cols, "   ")), " ")))
	}
	log(p.end(""))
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

// todoSection : ce qui reste à faire après l'écriture, dans l'ordre où le faire : une phrase simple par étape, puis la
// commande seule sur sa ligne. Le jeton de registre vient après le premier check, qui est ce qui signale une image privée.
func todoSection(p palette, checks []check, pass string, watchtowers []string, log func(string)) {
	type step struct {
		text []string // ce que fait l'étape et pourquoi, en phrases simples
		cmd  string   // la commande, seule sur sa ligne
	}
	var steps []step
	if len(watchtowers) > 0 {
		steps = append(steps, step{[]string{
			"Choisir entre Watchtower et dockbump : Watchtower est en marche sur ce serveur.",
			"Deux outils ne doivent pas mettre à jour les mêmes conteneurs. Pour arrêter Watchtower :",
		}, "sudo docker stop " + strings.Join(watchtowers, " ")})
	}
	var creds *step
	timerOff := false
	byID := map[string]check{}
	for _, k := range checks {
		byID[k.id()] = k
	}
	for _, id := range []string{"webhook", "creds", "timer"} {
		k, there := byID[id]
		if !there || k.ok {
			continue
		}
		switch id {
		case "webhook":
			if strings.HasSuffix(k.detail, " absent") {
				steps = append(steps, step{[]string{
					"Brancher les notifications : sans elles, aucune alerte n'arrive.",
					"Collez l'URL du webhook (Discord, ntfy…) quand elle est demandée ; un message de test part aussitôt.",
				}, "sudo dockbump set-webhook"})
			} else {
				steps = append(steps, step{[]string{"Protéger le webhook : d'autres comptes du serveur peuvent le lire."}, k.fix})
			}
		case "creds":
			if strings.HasSuffix(k.detail, "absent (utile seulement pour un registre privé)") {
				creds = &step{[]string{
					"Seulement si ce passage dit « privée sans identifiants lisibles » :",
					"donnez un jeton en lecture seule pour son registre (ex. ghcr.io), puis refaites l'étape précédente.",
				}, "sudo env " + strings.Replace(k.fix, "<registre>", "<registre> -u <compte>", 1)}
			} else {
				steps = append(steps, step{[]string{"Protéger les identifiants du registre : d'autres comptes du serveur peuvent les lire."}, k.fix})
			}
		case "timer":
			timerOff = true
		}
	}
	if len(steps) == 0 && !timerOff { // plus rien d'obligatoire : les alertes arrivent, le passage automatique tourne
		log("")
		log(p.title("C'est prêt", "plus rien à faire"))
		log(p.bar(""))
		p.para("", "Pour voir ce qui a une mise à jour, sans rien installer :", nil, log)
		log(p.bar("     " + p.strong("sudo dockbump check")))
		log(p.end(""))
		return
	}
	look := "Faire un premier passage : il dit ce qui a une mise à jour, sans rien installer."
	if !timerOff { // le passage automatique s'en charge
		look = "Voir ce qui a une mise à jour, sans rien installer."
	}
	steps = append(steps, step{[]string{look}, "sudo dockbump check"})
	if creds != nil {
		steps = append(steps, *creds)
	}
	log("")
	log(p.title("Reste à faire", "dans l'ordre"))
	for i, st := range steps {
		log(p.bar(""))
		for j, t := range st.text {
			if j == 0 {
				p.para(p.wrap("1", fmt.Sprintf("%d.", i+1))+" ", t, nil, log)
			} else {
				p.para("   ", t, p.dim, log)
			}
		}
		log(p.bar("     " + p.strong(st.cmd)))
	}
	log(p.bar(""))
	if timerOff {
		for i, l := range p.wrapped("Ensuite, pour un passage automatique toutes les heures ("+pass+") :", 0) {
			if i == 0 {
				log(p.end(l))
			} else {
				log("    " + l)
			}
		}
		log("        " + p.strong(timerOnCmd))
	} else {
		log(p.end(""))
	}
}

// previewSection : ce que le fichier va dire, en clair (piles suivies, modes, délais, services laissés de côté), avant
// la question qui l'écrit. window : fenêtre commune ("" : aucune). replacing : il remplace un fichier existant (init --force), gardé en copie.
func previewSection(p palette, path string, chosen []*candidate, def, window string, replacing bool, log func(string)) {
	byMode := map[string][]string{}
	byDelay := map[string][]string{} // délais à part : pile, ou pile/service
	var skipped []string
	anyAuto := false
	for _, c := range chosen {
		m := cmp.Or(c.mode, "notify")
		byMode[m] = append(byMode[m], c.st.Name)
		anyAuto = anyAuto || c.hasAuto()
		if d := stackDelay(c, def); d != def {
			byDelay[d] = append(byDelay[d], c.st.Name)
		}
		var off []string
		for _, sr := range c.subs {
			if !sr.follow {
				off = append(off, sr.names...)
				continue
			}
			for _, n := range sr.names {
				if sr.mode != "" && sr.mode != m {
					byMode[sr.mode] = append(byMode[sr.mode], c.st.Name+"/"+n)
				}
				if sr.delay != "" && sr.delay != stackDelay(c, def) {
					byDelay[sr.delay] = append(byDelay[sr.delay], c.st.Name+"/"+n)
				}
			}
		}
		if len(off) > 0 {
			skipped = append(skipped, c.st.Name+" : "+strings.Join(off, ", "))
		}
	}
	const label = 12
	pad := func(name string) string { return name + strings.Repeat(" ", max(1, label-visible(name))) }
	// row : icône (2 colonnes), nom de la ligne, puis le texte ; items : noms séparés par « · », repliés vers 100 colonnes
	// et alignés sous le texte.
	limit := 100
	if p.width > 0 {
		limit = min(limit, p.width-1)
	}
	row := func(icon, name, text string, items []string) {
		first := p.bar(icon + " " + pad(name))
		indent := p.bar(strings.Repeat(" ", 3+label))
		parts := p.wrapped(text, 3+label)
		for _, l := range parts[:len(parts)-1] {
			log(first + l)
			first = indent
		}
		text = parts[len(parts)-1]
		line, prefix := text, first
		for _, it := range items {
			sep := p.dim(" · ")
			if line == text {
				sep = map[bool]string{true: "", false: " "}[text == ""]
			}
			if line != "" && visible(prefix+line+sep+it) > limit {
				log(prefix + line)
				line, prefix, sep = "", indent, ""
			}
			line += sep + p.accent(it)
		}
		log(prefix + line)
	}
	means := map[string]string{
		"notify": "dès qu'une version sort ; c'est vous qui l'installez",
		"auto":   "installe seul les nouvelles versions, et vous le dit",
		"manual": "ni message ni installation",
	}
	icons := map[string]string{"notify": "🔔", "auto": "⚡", "manual": "🔕"}
	log(p.title("Vos choix", "à enregistrer dans "+path))
	log(p.bar(""))
	var all []string
	for _, c := range chosen {
		all = append(all, c.st.Name)
	}
	row("📦", strconv.Itoa(len(chosen))+" "+plural(len(chosen), "pile", "piles"), "", all)
	log(p.bar(""))
	if len(byMode) == 1 {
		for m := range byMode {
			row(icons[m], p.modeName(m), "partout : "+means[m], nil)
		}
	} else {
		most := "notify" // le mode le plus courant : « toutes les autres », sans répéter la liste
		for m, l := range byMode {
			if len(l) > len(byMode[most]) {
				most = m
			}
		}
		for _, m := range []string{"notify", "auto", "manual"} {
			switch {
			case m == most && len(byMode[m]) > 3:
				row(icons[m], p.modeName(m), means[m]+" : toutes les autres", nil)
			case len(byMode[m]) > 0:
				row(icons[m], p.modeName(m), means[m]+" :", byMode[m])
			}
		}
	}
	what := "avant d'installer une nouvelle version, en auto"
	if !anyAuto { // sans auto, le délai ne joue pas : une version est annoncée dès qu'elle sort
		what = "avant d'installer, seulement si vous passez une pile en auto"
	}
	if len(byDelay) == 0 {
		row("⏳", p.delay(humanDelay(def)), what, nil)
	} else {
		row("⏳", p.delay(humanDelay(def)), what+", sauf :", nil)
		for _, d := range delayChoicesAnd(byDelay) {
			row("  ", p.delay(humanDelay(d)), "", byDelay[d])
		}
	}
	if window != "" {
		row("🕑", window, "heures d'installation, en auto", nil)
	}
	if len(skipped) > 0 {
		row("➖", "de côté", strings.Join(skipped, p.dim(" · ")), nil)
	}
	log(p.bar(""))
	if replacing {
		log(p.end("l'ancien fichier est gardé en copie (" + filepath.Base(path) + ".bak-<date>)"))
	} else {
		log(p.end("tout se change plus tard avec sudo dockbump edit"))
	}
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
