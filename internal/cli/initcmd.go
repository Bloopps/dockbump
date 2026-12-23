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
	follow      []string // services qui seraient suivis
	excludedRaw []named  // services écartés d'office, avec la raison
	problemsRaw []named  // services en erreur de détection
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
				c.subs = append(c.subs, &subRow{names: []string{s.Name}, follow: true, group: s.Group})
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

// initCmd vérifie l'installation, installe ce qui manque, puis propose les piles détectées : on choisit lesquelles
// suivre et en quel mode. Il n'exécute aucune commande qui modifie quoi que ce soit côté Docker et ne lance aucune
// mise à jour.
func initCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	yes := sub.flags["--yes"]
	mode, passage := "notify", ""
	_, modeGiven := sub.values["--mode"]
	if v := sub.values["--mode"]; len(v) > 0 {
		mode = v[len(v)-1]
	}
	if !slices.Contains(config.Modes, mode) {
		return 0, usagef("init : --mode doit être l'un de : %s", strings.Join(config.Modes, ", "))
	}
	delay := defaultDelay
	_, delayGiven := sub.values["--delai"]
	if v := sub.values["--delai"]; len(v) > 0 {
		delay = v[len(v)-1]
		if _, err := checkChoices([]byte("delai = " + tomlQuote(delay) + "\n")); err != nil {
			return 0, usagef("init : --delai attend une durée comme 1d, 3d, 12h ou 90m")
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
		binary: env.InstallBin, getenv: env.Getenv, dial: env.Dial, trusted: env.CheckTrusted, oldUnits: oldUnits}
	ck.pass, _ = schedule(env)
	checks := ck.all(sub.flags["--skip-checks"])
	if sub.flags["--check"] { // le détail, ligne par ligne, pour le dépannage
		log("Vérification de l'installation (lecture seule) :")
		blocked, warned := printChecks(checks, log)
		if blocked+warned == 0 {
			log("tout est en ordre")
			return 0, nil
		}
		log(fmt.Sprintf("%d point(s) bloquant(s), %d avertissement(s)", blocked, warned))
		return 1, nil
	}
	pal := newPalette(env)
	log(" " + pal.wrap("1;36", "dockbump") + pal.dim(" · installation"))
	log("")
	var steps []installStep
	reload := false
	if !sub.flags["--no-install"] {
		steps, reload = installPlan(env, p)
	}
	if can, _ := writableDir(filepath.Dir(p.Config)); env.Euid() != 0 && !g.dryRun && (len(steps) > 0 || !can) {
		again := "sudo dockbump init"
		if env.Binary != env.InstallBin { // pas encore installé : sudo ne le trouverait pas par son nom
			again = "sudo " + env.Binary + " init"
		}
		log(pal.title("L'installation demande les droits root", ""))
		for _, l := range pal.wrapped("Elle écrit dans "+filepath.Dir(env.InstallBin)+", "+filepath.Dir(p.Config)+" et systemd, et l'outil pilote Docker. À relancer :", 3) {
			log(pal.bar(l))
		}
		log(pal.bar("     " + pal.cyan(again)))
		log(pal.end("rien n'est changé"))
		return 1, nil
	}
	_, hadUnit := exists(filepath.Join(env.UnitDir, serviceUnit))
	if blocked := serverSection(pal, checks, steps, log); blocked > 0 {
		log("")
		log(pal.bad("init s'arrête") + " : corrigez les points ✗ ci-dessus puis relancez (init --check donne le détail).")
		return 1, nil
	}
	pr := newPrompter(env)
	if len(steps) > 0 {
		planSection(pal, steps, log)
		log("")
		switch {
		case g.dryRun:
			log("[simulation] rien n'est installé")
		case !yes && !pr.yes("Continuer ?"):
			log("installation ignorée (relancez init pour la refaire)")
		default:
			if err := runInstall(run, steps, reload, func(string) {}); err != nil {
				log(pal.bad("installation interrompue") + " : " + err.Error())
				return 1, nil
			}
			log(" " + pal.ok("✓") + " installé")
			after := ck.all(sub.flags["--skip-checks"])
			for _, k := range after {
				if !k.ok && k.level == blocking {
					problemLines(pal, k, log)
					log("init s'arrête : corrigez les points ✗ ci-dessus puis relancez.")
					return 1, nil
				}
			}
			checks = after
		}
	}
	_, fileThere := exists(p.Config)
	if fileThere && !sub.flags["--force"] {
		if _, hasUnit := exists(filepath.Join(env.UnitDir, serviceUnit)); hasUnit && !hadUnit {
			// réinstallation sur des réglages gardés (uninstall --keep-data, passage depuis docker-update) : elle finit comme
			// une première installation, sinon rien ne dirait que le minuteur est arrêté
			ch, err := env.LoadChoices(p.Config)
			if err != nil {
				return 0, err
			}
			log(" " + pal.ok("✓") + " vos réglages sont repris de " + p.Config)
			auto := anyAuto(ch)
			code, err := scheduleStep(env, pal, pr, run, passage, yes, true, auto, log)
			if err != nil {
				return code, err
			}
			if !yes && finishSetup(env, pal, pr, run, p, log) {
				checks = ck.all(sub.flags["--skip-checks"])
			}
			mode, _ := schedule(env)
			todoSection(pal, checks, passText(mode, auto), stacks.Watchtowers(run), log)
			return code, nil
		}
		mode, override := schedule(env)
		if !g.dryRun && (passage != "" || (!yes && !override && mode == passCheck)) { // le seul réglage d'init hors du fichier
			ch, err := env.LoadChoices(p.Config)
			if err != nil {
				return 0, err
			}
			if code, err := scheduleStep(env, pal, pr, run, passage, yes, false, anyAuto(ch), log); err != nil || code != 0 || passage != "" {
				return code, err
			}
		}
		if !g.dryRun && !yes { // ce qui avait été laissé pour plus tard
			ch, err := env.LoadChoices(p.Config)
			if err != nil {
				return 0, err
			}
			now, _ := schedule(env)
			if finishSetup(env, pal, pr, run, p, log) || now != mode {
				todoSection(pal, ck.all(sub.flags["--skip-checks"]), passText(now, anyAuto(ch)), stacks.Watchtowers(run), log)
				return 0, nil
			}
		}
		log("")
		log(pal.title(p.Config+" existe déjà", "rien n'est changé"))
		log(pal.bar(""))
		log(pal.bar("Pour suivre une pile de plus :"))
		log(pal.bar("     " + pal.cyan("sudo dockbump add PILE")))
		log(pal.bar("Pour tout refaire (l'ancien fichier est gardé en copie) :"))
		log(pal.bar("     " + pal.cyan("sudo dockbump init --force")))
		log(pal.end(""))
		return 1, nil
	}

	detected, err := env.Detect(run, nil)
	if err != nil {
		return 0, err
	}
	cands := describeCandidates(detected)
	old := legacyChoices(config.OldFile(p.Config), cands)
	window := ""
	if old != nil {
		window = old.window
		if !delayGiven {
			delay = old.delay
		}
		log("")
		log(" " + pal.ok("✓") + " vos choix de la version 0.1 sont repris de " + config.OldFile(p.Config))
	}
	if len(cands) == 0 {
		log("aucune pile Docker Compose sur cet hôte : rien à proposer.")
		return 1, nil
	}
	switch {
	case yes:
		stacksTable(pal, cands, log)
	case env.PickStacks != nil:
		log("")
		if env.PickDelay != nil && !delayGiven {
			d, err := env.PickDelay(pal, delay)
			if err != nil {
				log("init interrompu : " + err.Error() + " ; rien n'est écrit.")
				return 1, nil
			}
			delay = d
			log("")
		}
		if err := env.PickStacks(pal, newPickList(cands, delay)); err != nil {
			log("init interrompu : " + err.Error() + " ; rien n'est écrit.")
			return 1, nil
		}
		log("")
	default:
		stacksTable(pal, cands, log)
	}
	if yes {
		include, exclude := splitValues(sub.values["--include"]), splitValues(sub.values["--exclude"])
		for _, c := range cands {
			c.chosen = (len(include) == 0 && len(c.follow) > 0 && (!c.preset || c.chosen)) || slices.Contains(include, c.st.Name)
			if slices.Contains(exclude, c.st.Name) {
				c.chosen = false
			}
			if modeGiven || !c.preset {
				c.mode = mode
			}
		}
	} else if env.PickStacks == nil {
		if err := chooseInteractive(pr, cands, log); err != nil {
			log("init interrompu : " + err.Error() + " ; rien n'est écrit.")
			return 1, nil
		}
	}
	var chosen []*candidate
	for _, c := range cands {
		if c.following() {
			chosen = append(chosen, c)
		}
	}
	if len(chosen) == 0 {
		log("aucune pile retenue : rien n'est écrit.")
		return 1, nil
	}
	text := initText(chosen, env.Now().Format("2006-01-02"), delay, window)
	if _, err := checkChoices([]byte(text)); err != nil {
		log("erreur interne : la configuration produite est invalide, rien n'est écrit : " + err.Error())
		return 1, nil
	}
	done := func() (int, error) {
		auto := false
		for _, c := range chosen {
			auto = auto || c.hasAuto()
		}
		finishInit(pal, p.Config, chosen, log)
		legacyWebhook(env, p, pal, log)
		legacyNotice(pal, p, old, log)
		code, err := scheduleStep(env, pal, pr, run, passage, yes, !hadUnit, auto, log)
		if err != nil {
			return code, err
		}
		if asked := !yes && finishSetup(env, pal, pr, run, p, log); asked || old != nil { // réglé à l'instant, ou webhook repris : « Reste à faire » ne doit plus le demander
			checks = ck.all(sub.flags["--skip-checks"])
		}
		mode, _ := schedule(env)
		todoSection(pal, checks, passText(mode, auto), stacks.Watchtowers(run), log)
		return code, nil
	}
	if fileThere { // --force : même chemin que add / delete (aperçu, sauvegarde, relecture)
		old, err := os.ReadFile(p.Config)
		if err != nil {
			return 0, err
		}
		show := func() {
			previewSection(pal, p.Config, chosen, delay, window, true, log)
			log("")
		}
		code, err := applyEditShown(env, g, p.Config, pr, yes, old, []byte(text), log, show, "Remplacer le fichier actuel ?")
		if err != nil || code != 0 || g.dryRun {
			return code, err
		}
		return done()
	}
	previewSection(pal, p.Config, chosen, delay, window, false, log)
	log("")
	if g.dryRun {
		log("[simulation] rien n'est écrit")
		return 0, nil
	}
	if !yes && !pr.yes("Écrire ce fichier ?") {
		log("annulé, rien n'est écrit")
		return 1, nil
	}
	if err := writeNew(p.Config, []byte(text)); err != nil {
		return 0, fmt.Errorf("écriture impossible : %w", err)
	}
	if _, err := env.LoadChoices(p.Config); err != nil {
		os.Remove(p.Config)
		return 0, fmt.Errorf("le fichier écrit est invalide, il a été retiré : %w", err)
	}
	return done()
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

// chooseInteractive : numéros des piles à suivre, puis une seule question pour les modes (Entrée : notify partout ;
// « auto » doit être tapé en toutes lettres, pour toutes ou pour un numéro).
func chooseInteractive(pr *prompter, cands []*candidate, log func(string)) error {
	var picked []int
	question := "Piles à suivre (ex. 1,2,4 · « tout » · q : quitter) : "
	if slices.ContainsFunc(cands, func(c *candidate) bool { return c.preset && c.chosen }) {
		question = "Piles à suivre (Entrée : celles de la version 0.1 · ex. 1,2,4 · « tout » · q : quitter) : "
	}
	for {
		a, err := pr.ask(question)
		if err != nil {
			return err
		}
		switch strings.ToLower(a) {
		case "":
			if slices.ContainsFunc(cands, func(c *candidate) bool { return c.preset && c.chosen }) {
				return nil // les choix de la version 0.1, tels quels
			}
			log("tapez les numéros des piles à suivre, « tout », ou q pour quitter sans rien écrire")
			continue
		case "q", "quitter", "aucune":
			for _, c := range cands {
				c.chosen = false
			}
			return nil
		}
		var ok bool
		if picked, ok = parsePicks(a, len(cands)); ok {
			break
		}
		log("réponse non comprise : des numéros entre 1 et " + strconv.Itoa(len(cands)) + ", séparés par des virgules, ou « tout »")
	}
	if len(picked) == 0 {
		return nil
	}
	for _, c := range cands {
		c.chosen = false
	}
	for _, i := range picked {
		cands[i].chosen = true
	}
	for {
		a, err := pr.ask("Mode (Entrée : prévenir · « auto » : tout installer seul · pile par pile : « 2=auto, 5=manual », manual ne fait rien) : ")
		if err != nil {
			return err
		}
		modes, all, ok := parseModes(a, picked)
		if !ok {
			log("réponse non comprise : Entrée, un mode (notify, auto, manual), ou numéro=mode pour les piles choisies")
			continue
		}
		for _, i := range picked {
			if all != "" {
				cands[i].mode = all
			}
			if m, there := modes[i]; there {
				cands[i].mode = m
			}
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
func initText(chosen []*candidate, date, def, window string) string {
	var sb strings.Builder
	sb.WriteString("# Configuration de dockbump, écrite par « dockbump init » le " + date + ".\n")
	sb.WriteString("# Elle ne contient que des choix : le reste (fichiers compose, ordre de démarrage, dépôts GitHub, versions)\n")
	sb.WriteString("# est retrouvé à chaque passage. Pour la changer : sudo dockbump edit. Toutes les clés : docs/REFERENCE.md.\n")
	sb.WriteString("\n# En auto, une nouvelle version n'est installée qu'après être restée identique ce temps-là. En notify, elle est\n")
	sb.WriteString("# annoncée tout de suite.\n")
	sb.WriteString("# Une pile ou un service peut avoir le sien (même clé dans sa section).\n")
	sb.WriteString("delai = " + tomlQuote(def) + "\n")
	if window != "" {
		sb.WriteString("\n# Heures où une installation automatique peut avoir lieu.\nfenetre = " + tomlQuote(window) + "\n")
	}
	sb.WriteString("\n# Une section par pile suivie ; une pile absente d'ici n'est jamais touchée.\n")
	sb.WriteString("# mode : \"notify\" prévient sans rien installer · \"auto\" installe seul · \"manual\" ne fait rien.\n")
	sb.WriteString("# ignorer : services de la pile à laisser de côté. [pile.service] : réglage d'un seul service.\n")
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
			if sr.mode != "" && sr.mode != c.mode {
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

// hasAuto : la pile, ou l'un de ses services suivis, est en auto.
func (c *candidate) hasAuto() bool {
	if c.mode == "auto" {
		return true
	}
	for _, sr := range c.subs {
		if sr.follow && sr.mode == "auto" {
			return true
		}
	}
	return false
}

func finishInit(pal palette, path string, chosen []*candidate, log func(string)) {
	auto := 0
	for _, c := range chosen {
		if c.hasAuto() {
			auto++
		}
	}
	allAuto := true
	for _, c := range chosen {
		allAuto = allAuto && c.mode == "auto" && !customized(c)
	}
	modes := "aucune en auto"
	switch {
	case allAuto:
		modes = plural(auto, "en auto", "toutes en auto")
	case auto > 0:
		modes = fmt.Sprintf("dont %d en auto", auto)
	}
	log(fmt.Sprintf(" %s c'est écrit : %s (%d %s, %s)", pal.ok("✓"), path, len(chosen), plural(len(chosen), "pile", "piles"), modes))
	log("   " + pal.dim("Aucune mise à jour lancée, aucun conteneur touché."))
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
