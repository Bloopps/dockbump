package cli

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// candidate : une pile détectée, proposée par init.
type candidate struct {
	st          *stacks.Stack
	follow      []string     // services qui seraient suivis
	excludedRaw []named      // services écartés d'office, avec la raison
	problemsRaw []named      // services en erreur de détection
	logins      []*loginNeed // connexions sans lesquelles des images ne peuvent pas être lues
	chosen      bool
	mode        string
	delay       string    // délai propre à la pile ; vide : le délai commun
	subs        []*subRow // services suivables, regroupés quand ils partagent la même image (réglages communs obligés)
	open        bool      // sous-lignes affichées dans la liste à cocher
	preset      bool      // déjà réglée par l'ancien fichier (legacyChoices) : la liste part de là
}

// subRow : un service suivable, ou un groupe de services liés (même image, même emplacement : mis à jour ensemble,
// mêmes réglages). follow faux : listé dans « ignorer ». mode, delay vides : ceux de la pile.
type subRow struct {
	names  []string
	follow bool
	mode   string
	delay  string
	window *string // fenêtre à part, reprise d'une version 0.1 (nil : la commune)
	group  string
	db     bool // base de données : jamais en auto sans un réglage à son nom
}

// named : un service et une raison.
type named struct{ name, reason string }

func describeCandidates(detected []*stacks.Stack) []*candidate {
	var out []*candidate
	for _, st := range detected {
		c := &candidate{st: st, mode: "notify"}
		for _, s := range st.Services {
			switch {
			case s.Excluded != "":
				c.excludedRaw = append(c.excludedRaw, named{s.Name, s.Excluded})
			case s.Problem != "":
				c.problemsRaw = append(c.problemsRaw, named{s.Name, textutil.CleanText(s.Problem, 300)})
			default:
				c.follow = append(c.follow, s.Name)
				if g := s.Group; g != "" {
					found := false
					for _, sr := range c.subs {
						if sr.group == g {
							sr.names, found = append(sr.names, s.Name), true
						}
					}
					if found {
						continue
					}
				}
				c.subs = append(c.subs, &subRow{names: []string{s.Name}, follow: true, group: s.Group, db: s.Database})
			}
		}
		out = append(out, c)
	}
	return out
}

// firstClause : la raison courte (avant les deux-points).
func firstClause(s string) string {
	if i := strings.Index(s, " :"); i > 0 {
		return s[:i]
	}
	return s
}

// initCmd vérifie le serveur, puis installe et règle l'outil (wizard.go). Il ne modifie rien côté Docker et ne lance aucune mise
// à jour.
func initCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	if v := sub.values["--mode"]; len(v) > 0 && !slices.Contains(config.Modes, v[len(v)-1]) {
		return 0, unknownMode()
	}
	delay := defaultDelay
	_, delayGiven := sub.values["--delai"]
	if v := sub.values["--delai"]; len(v) > 0 {
		delay = v[len(v)-1]
		if _, err := checkChoices([]byte("delai = " + tomlQuote(delay) + "\n")); err != nil {
			return 0, usagef("L'option --delai attend une durée, par exemple 1d, 3d ou 12h")
		}
	}
	passage, err := passageFlag(sub)
	if err != nil {
		return 0, err
	}
	p := toolPaths(env, g)
	run := env.NewRunner(g.dryRun, log)
	var oldUnits []string
	for _, u := range outdatedUnits(env, "") {
		oldUnits = append(oldUnits, u.name)
	}
	ck := &checker{run: run, euid: env.Euid(), cfgPath: p.Config, paths: p, tool: env.RegistryTool(run), unitDir: env.UnitDir,
		binary: env.InstallBin, getenv: env.Getenv, dial: env.Dial, trusted: env.CheckTrusted, oldUnits: oldUnits, noUnits: sub.flags["--no-install"]}
	ck.pass, _ = schedule(env)
	pal := newPalette(env)
	if sub.flags["--check"] { // le détail, ligne par ligne, pour le dépannage
		log("Contrôle de l'installation. Rien n'est modifié.")
		blocked, warned := printChecks(ck.all(sub.flags["--skip-checks"]), log)
		if blocked+warned == 0 {
			log(pal.success("Aucun problème détecté."))
			return 0, nil
		}
		log(fmt.Sprintf("%d %s, %d %s.", blocked, plural(blocked, "problème bloquant", "problèmes bloquants"), warned, plural(warned, "avertissement", "avertissements")))
		return 1, nil
	}
	pal.flat = true
	s := &setup{env: env, g: g, sub: sub, pal: pal, pr: newPrompter(env), run: run, p: p, ck: ck, log: log, yes: sub.flags["--yes"], passage: passage}
	if !pal.tty { // au terminal, l'étiquette est dans le cadre
		log(" " + pal.strong("dockbump") + pal.dim(" · installation"))
	}
	log("")
	done := s.busy("Contrôle du serveur…")
	checks := ck.all(sub.flags["--skip-checks"])
	if done(); !sub.flags["--no-install"] {
		s.steps, s.reload = installPlan(env, p)
	}
	if can, _ := writableDir(filepath.Dir(p.Config)); env.Euid() != 0 && !g.dryRun && (len(s.steps) > 0 || !can) {
		again := "sudo dockbump init"
		if env.Binary != env.InstallBin { // pas encore installé : sudo ne le trouverait pas par son nom
			again = "sudo " + env.Binary + " init"
		}
		log(pal.bar("L'installation nécessite les droits d'administrateur. Relancez avec :"))
		log("")
		log(pal.bar("  " + pal.strong(again)))
		return 1, nil
	}
	if blocked := serverSection(pal, checks, s.steps, log); blocked > 0 {
		log("")
		log(pal.bar(pal.bad("Installation arrêtée") + " : corrigez les points marqués ✗, puis relancez la commande."))
		return 1, nil
	}
	_, there := exists(p.Config)
	if there && !sub.flags["--force"] {
		return s.again()
	}
	_, hadUnit := exists(filepath.Join(env.UnitDir, serviceUnit))
	s.fresh = !hadUnit
	return s.first(there, delay, delayGiven)
}

// pickByFlags : --yes : toutes les piles qui ont quelque chose à suivre, ou celles de --include, moins --exclude ; en notify sauf --mode.
func (s *setup) pickByFlags(cands []*candidate) {
	mode, given := "notify", false
	if v := s.sub.values["--mode"]; len(v) > 0 {
		mode, given = v[len(v)-1], true
	}
	include, exclude := splitValues(s.sub.values["--include"]), splitValues(s.sub.values["--exclude"])
	for _, c := range cands {
		c.chosen = (len(include) == 0 && len(c.follow) > 0 && (!c.preset || c.chosen)) || slices.Contains(include, c.st.Name)
		if slices.Contains(exclude, c.st.Name) {
			c.chosen = false
		}
		if given || !c.preset {
			if c.mode = mode; mode == "auto" && onlyDatabases(c) {
				c.mode = "notify"
			}
		}
	}
}

func splitValues(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, x := range strings.Split(v, ",") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
	}
	return out
}

// askStacks : les applications à suivre : une liste à cocher au terminal, sinon leurs numéros. Celles qui ont quelque chose à suivre
// sont prises d'office : Entrée suffit.
func (s *setup) askStacks(l *pickList) error {
	cands := s.cands
	l.simple, l.title, l.label = true, "Applications à suivre", "Applications"
	if s.env.PickStacks != nil {
		return s.env.PickStacks(s.pal, l)
	}
	log := s.log
	log(s.pal.title(l.step.numbered(l.title), ""))
	log("")
	stacksTable(s.pal, cands, log)
	what := "toutes"
	if slices.ContainsFunc(cands, func(c *candidate) bool { return c.preset }) {
		what = "celles de la version 0.1"
	}
	for {
		a, err := s.pr.ask("   Numéros, séparés par des virgules (Entrée : " + what + ", q : quitter) : ")
		if err != nil {
			return err
		}
		switch strings.ToLower(a) {
		case "":
			log(s.pal.answer(l.answer()))
			return nil
		case "q", "quitter", "aucune":
			return errQuit
		}
		picked, ok := parsePicks(a, len(cands))
		if !ok {
			log("   Réponse non valide : des numéros entre 1 et " + strconv.Itoa(len(cands)) + ".")
			continue
		}
		for i, c := range cands {
			c.chosen = slices.Contains(picked, i)
		}
		log(s.pal.answer(l.answer()))
		return nil
	}
}

// askEach : le réglage de chaque application, par numéro, hors terminal.
func (s *setup) askEach(cands []*candidate) error {
	s.log(s.pal.title(s.step().numbered("Réglages par application"), ""))
	s.log("")
	var picked []int
	for i, c := range cands {
		if c.following() {
			picked = append(picked, i)
			s.log(s.pal.bar(fmt.Sprintf("%d. %s", i+1, c.st.Name)))
		}
	}
	s.log("")
	s.log(s.pal.bar("notify : prévenir ; auto : installer automatiquement ; manual : ignorer."))
	for {
		a, err := s.pr.ask("   Votre choix, par exemple 2=auto, 5=manual (Entrée : prévenir partout) : ")
		if err != nil {
			return err
		}
		modes, all, ok := parseModes(a, picked)
		if !ok {
			s.log("   Réponse non valide. Exemple : 2=auto, 5=manual")
			continue
		}
		for _, i := range picked {
			cands[i].setMode(cmp.Or(modes[i], all, "notify"), modes[i] != "")
		}
		return nil
	}
}

func parsePicks(a string, n int) ([]int, bool) {
	a = strings.TrimSpace(strings.ToLower(a))
	if a == "" {
		return nil, true
	}
	if a == "tout" || a == "tous" || a == "toutes" {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out, true
	}
	var out []int
	for _, f := range strings.FieldsFunc(a, func(r rune) bool { return r == ',' || r == ' ' }) {
		i, err := strconv.Atoi(f)
		if err != nil || i < 1 || i > n {
			return nil, false
		}
		if !slices.Contains(out, i-1) {
			out = append(out, i-1)
		}
	}
	return out, true
}

// initText : le fichier écrit par init. Seulement des choix ; les réglages possibles sont rappelés en commentaire.
func initText(chosen []*candidate, date, def, window, reading string) string {
	var sb strings.Builder
	sb.WriteString("# Réglages de dockbump, créés par « dockbump init » le " + date + ".\n")
	sb.WriteString("# Pour les modifier : sudo dockbump edit. Tous les réglages sont décrits dans docs/REFERENCE.md.\n")
	sb.WriteString("\n# Délai avant l'installation automatique d'une nouvelle version. Une application ou un service peut avoir le sien.\n")
	sb.WriteString("delai = " + tomlQuote(def) + "\n")
	if window != "" {
		sb.WriteString("\n# Plage horaire des installations automatiques.\nfenetre = " + tomlQuote(window) + "\n")
	}
	if reading != "" {
		sb.WriteString("\n# Intervalle entre deux lectures de GitHub (failles, notes de version).\nlecture_github = " + tomlQuote(reading) + "\n")
	}
	sb.WriteString("\n# Une section [application] par application suivie. Une application absente de ce fichier n'est jamais modifiée.\n")
	sb.WriteString("# mode : \"notify\" (prévenir), \"auto\" (installer automatiquement) ou \"manual\" (ignorer).\n")
	sb.WriteString("# ignorer : les services à ne pas suivre. [application.service] : les réglages d'un seul service.\n")
	for _, c := range chosen {
		sb.WriteString("\n[" + c.st.Name + "]\nmode = " + tomlQuote(cmp.Or(c.mode, "notify")) + "\n") // écrit même par défaut : le fichier se lit seul
		if c.delay != "" && c.delay != def {
			sb.WriteString("delai = " + tomlQuote(c.delay) + "\n")
		}
		var ignored []string
		for _, sr := range c.subs {
			if !sr.follow {
				ignored = append(ignored, sr.names...)
			}
		}
		if len(ignored) > 0 {
			q := make([]string, len(ignored))
			for i, n := range ignored {
				q[i] = tomlQuote(n)
			}
			sb.WriteString("ignorer = [" + strings.Join(q, ", ") + "]\n")
		}
		for _, sr := range c.subs {
			if !sr.follow {
				continue
			}
			var keys string
			if sr.mode != "" && sr.mode != inheritedMode(c, sr) {
				keys += "mode = " + tomlQuote(sr.mode) + "\n"
			}
			if sr.delay != "" && sr.delay != stackDelay(c, def) {
				keys += "delai = " + tomlQuote(sr.delay) + "\n"
			}
			if sr.window != nil {
				keys += "fenetre = " + tomlQuote(*sr.window) + "\n"
			}
			if keys == "" {
				continue
			}
			for _, n := range sr.names { // services liés : les mêmes valeurs pour chacun (l'outil l'exige)
				sb.WriteString("\n" + scope{c.st.Name, n}.header() + "\n" + keys)
			}
		}
	}
	return sb.String()
}

// following : la pile suit au moins un service (cochée, et pas tous ses services décochés).
func (c *candidate) following() bool {
	if !c.chosen {
		return false
	}
	if len(c.subs) == 0 {
		return true
	}
	for _, sr := range c.subs {
		if sr.follow {
			return true
		}
	}
	return false
}

// githubLists : combien de listes GitHub ces applications demanderont, à peu près : les failles et les notes de version de chaque
// image. Les images de base de données n'en ont presque jamais. La première vérification complète donne le vrai nombre.
func githubLists(chosen []*candidate) int {
	images := map[string]bool{}
	for _, c := range chosen {
		image := map[string]string{}
		for _, s := range c.st.Services {
			image[s.Name] = s.Image
		}
		for _, sr := range c.subs {
			if sr.follow && !sr.db && effective(c, sr) != "manual" {
				images[imageName(image[sr.names[0]])] = true
			}
		}
	}
	delete(images, "")
	return 2 * len(images)
}

// imageName : l'image sans son tag ni son empreinte.
func imageName(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// hasAuto : la pile, ou l'un de ses services suivis, est en auto.
func (c *candidate) hasAuto() bool {
	if len(c.subs) == 0 {
		return c.mode == "auto"
	}
	for _, sr := range c.subs {
		if sr.follow && effective(c, sr) == "auto" {
			return true
		}
	}
	return false
}

// writeNew écrit un fichier neuf (droits 644) de façon atomique.
func writeNew(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".init-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}
