package cli

import (
	"cmp"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/updater"
)

// Le déroulé d'init. Première fois (ou --force) : quelques questions numérotées, un récapitulatif, une confirmation ; rien n'est
// écrit ni installé avant. Ensuite : seulement ce qui manque (alertes, passage automatique, page). --yes ne pose aucune question
// et n'active rien.

// setup : tout ce qu'une installation doit savoir, puis les réponses.
type setup struct {
	env     *Env
	g       globals
	sub     subArgs
	pal     palette
	pr      *prompter
	run     dockerx.Runner
	p       paths.Paths
	ck      *checker
	log     func(string)
	yes     bool
	passage string // --passage
	steps   []installStep
	reload  bool
	fresh   bool // init pose l'unité du passage : elle suit alors les choix

	asked, total int // numéro de la question, nombre de questions

	// réponses
	alert *webhookAnswer // nil : plus tard, ou déjà réglé
	timer bool
	page  bool
	// github : intervalle de lecture de GitHub ("" : celui par défaut, qui suffit presque toujours)
	github string
	// window : plage horaire des installations automatiques ("" : à toute heure)
	window string
	// readable : les images lisibles ou non au départ ; logins : les connexions à enregistrer ; unread : celles laissées pour plus tard
	readable map[string]bool
	logins   []login
	unread   []*loginNeed
	// état
	auto    bool // une application est en auto
	started bool // premier passage lancé
}

type webhookAnswer struct{ url, format string }

const pageCertNote = "À la première visite, le navigateur affiche un avertissement. C'est normal : le certificat de la page est créé par votre serveur."

// next numérote la question suivante ; elle seule : pas de numéro.
func (s *setup) next() progress {
	s.asked++
	return s.step()
}

func (s *setup) step() progress {
	if s.total < 2 {
		return progress{}
	}
	return progress{s.asked, s.total}
}

// under : le numéro d'une question posée à la suite d'une autre, sans compter en plus ; il n'est montré qu'au terminal.
func (s *setup) under() progress {
	if !s.pal.tty {
		return progress{}
	}
	return s.step()
}

// gap sépare deux questions ; au terminal, le cadre le fait déjà.
func (s *setup) gap() {
	if !s.pal.tty {
		s.log("")
	}
}

func (s *setup) ask(c *choice) error {
	s.gap()
	return c.ask(s.env, s.pal, s.pr, s.log)
}

// cancelled : une question laissée sans réponse, ou q : rien n'a encore été écrit.
func (s *setup) cancelled() (int, error) {
	s.log("")
	s.log(" Installation annulée. Rien n'a été modifié.")
	return 1, nil
}

// has : l'unité est installée, ou va l'être.
func (s *setup) has(unit string) bool {
	path := filepath.Join(s.env.UnitDir, unit)
	_, there := exists(path)
	return there || slices.ContainsFunc(s.steps, func(st installStep) bool { return st.path == path })
}

// observes : le passage automatique ne fera qu'observer, ni message ni installation : demandé (--passage check), ou réglé par une
// surcharge systemd du propriétaire. L'unité seule n'y suffit pas : init la fait suivre les choix.
func (s *setup) observes() bool {
	mode, override := schedule(s.env)
	return s.passage == passCheck || (override && mode == passCheck)
}

func (s *setup) wantsAlert() bool {
	for _, f := range []string{s.p.Webhook, s.p.OldWebhook} {
		if _, there := exists(f); there {
			return false
		}
	}
	return !s.observes()
}

// observesUnchosen : l'unité observe sans que personne l'ait voulu (version ancienne) : init la fait suivre les choix.
func (s *setup) observesUnchosen() bool {
	mode, override := schedule(s.env)
	return mode == passCheck && !override && s.passage != passCheck
}

// wantsTimer : le passage de chaque heure est arrêté, ou n'observe que parce que personne ne l'a réglé.
func (s *setup) wantsTimer() bool {
	return s.has(timerUnit) && (!timerOn(s.run) || s.observesUnchosen())
}

func (s *setup) pageActive() bool {
	return s.run.Run([]string{"systemctl", "is-active", pageUnit}, false, 30*time.Second).RC == 0
}

// wantsPage : la page peut être proposée : pas déjà en marche, et le serveur a une adresse privée où l'ouvrir.
func (s *setup) wantsPage() bool {
	if _, err := s.env.PageIP(); err != nil || !s.has(pageUnit) {
		return false
	}
	return !s.pageActive()
}

// ── questions ──

// askAlert demande l'adresse des alertes et envoie un message de test ; elle n'est enregistrée qu'à l'installation, et jamais
// affichée. Entrée : plus tard.
func (s *setup) askAlert() error {
	const title, what, then = "Notifications", "Adresse du webhook qui recevra les messages : Discord, ntfy ou autre.", "Un message de test est envoyé aussitôt."
	if s.pal.tty && s.env.AskSecret != nil {
		return s.askAlertScreen(&secretInput{step: s.next(), label: "Notifications", title: title, hint: "adresse du webhook", empty: "configurer plus tard",
			text: []string{what, then + " La saisie est masquée."}})
	}
	p, log := s.pal, s.log
	log("")
	log(p.title(s.next().numbered(title), ""))
	log("")
	for _, l := range wrapWords(what+" "+then, textWidth(p.width)) {
		log(p.bar(l))
	}
	log(p.bar(p.dim("Entrée : configurer plus tard")))
	log("")
	question := "   Adresse (saisie masquée) : "
	for {
		raw, err := s.pr.hidden(s.env, question)
		if err != nil && !s.env.IsTerminal(s.env.Stdin) {
			return err
		}
		if err != nil || strings.TrimSpace(raw) == "" {
			if s.alert != nil {
				log(p.answer("adresse conservée"))
			} else {
				log(p.answer("à configurer plus tard"))
			}
			return nil
		}
		url, format, err := notify.ReadWebhook(func() (string, error) { return raw, nil }, s.env.Probe)
		if err != nil {
			log(p.bar(p.warn("⚠") + " " + textutil.CleanText(err.Error(), 300)))
			question = "   Adresse (Entrée : configurer plus tard) : "
			continue
		}
		s.alert = &webhookAnswer{url, format}
		if s.g.dryRun {
			log(p.answer("adresse valide (" + formatName(format) + "), aucun message envoyé"))
			return nil
		}
		why := ""
		if sendTest(notify.NewFor(url, format, func(m string) { why = m })) {
			log(p.answer("message de test envoyé (" + formatName(format) + ")"))
			return nil
		}
		log(p.bar(p.warn("⚠") + " Le message de test n'a pas pu être envoyé : " + why))
		question = "   Autre adresse (Entrée : conserver celle-ci) : "
	}
}

// askAlertScreen : la même question dans un cadre.
func (s *setup) askAlertScreen(in *secretInput) error {
	answer := func(text string) {
		for _, l := range s.pal.answered(in.label, text) {
			s.log(l)
		}
	}
	erase := func() { fmt.Fprint(s.env.Stdout, "\x1b[1A\x1b[2K") } // la ligne « vérification… », remplacée par le résultat
	for {
		in.buf, in.done = "", false
		if err := s.env.AskSecret(s.pal, in); err != nil {
			return err
		}
		if strings.TrimSpace(in.buf) == "" {
			answer(map[bool]string{true: "à configurer plus tard", false: "adresse conservée"}[s.alert == nil])
			return nil
		}
		raw := in.buf
		in.buf = ""
		url, format, err := notify.ReadWebhook(func() (string, error) { return raw, nil }, s.env.Probe)
		if err != nil {
			erase()
			in.warn = textutil.CleanText(err.Error(), 300)
			continue
		}
		s.alert = &webhookAnswer{url, format}
		if s.g.dryRun {
			erase()
			answer(formatName(format) + ", adresse valide (simulation : aucun message envoyé)")
			return nil
		}
		why := ""
		sent := sendTest(notify.NewFor(url, format, func(m string) { why = m }))
		if erase(); sent {
			answer(formatName(format) + ", message de test envoyé")
			return nil
		}
		in.warn, in.empty = "Le message de test n'a pas pu être envoyé : "+why, "conserver cette adresse"
	}
}

func formatName(format string) string { return notify.FormatName(format) }

// askPage : la page n'a pas de mot de passe, elle n'est activée que sur un « oui ».
func (s *setup) askPage() error {
	c := yesNo("Activer la page web ?", 1, "Elle affiche l'état des mises à jour et ne permet aucune action. Elle n'a pas de mot de passe : tout appareil de votre réseau local peut la consulter.")
	c.step, c.label = s.next(), "Page web"
	if err := s.ask(c); err != nil {
		return err
	}
	s.page = c.cur == 0
	return nil
}

// askMode : ce que dockbump fait d'une nouvelle version. « auto » ne vient que d'un choix ; le délai n'est demandé qu'alors.
func (s *setup) askMode(cands []*candidate, delay string, delayGiven bool) (string, error) {
	const (
		keep = iota
		notifyAll
		autoAll
		each
	)
	c := &choice{step: s.next(), label: "Nouvelles versions", title: "Quand une nouvelle version sort"}
	var kinds []int
	add := func(kind int, label, note string) {
		kinds, c.opts = append(kinds, kind), append(c.opts, reply{label, note})
	}
	var chosen []*candidate
	preset := false
	for _, x := range cands {
		if x.following() {
			chosen, preset = append(chosen, x), preset || x.preset
		}
	}
	if preset {
		add(keep, "Conserver les réglages de la version 0.1", "")
	}
	add(notifyAll, "Me prévenir", "recommandé")
	add(autoAll, "L'installer automatiquement", "après un délai de sécurité")
	add(each, "Choisir pour chaque application", "")
	if err := s.ask(c); err != nil {
		return delay, err
	}
	all := func(mode string) {
		for _, x := range chosen {
			x.setMode(mode, false)
		}
	}
	switch kinds[c.cur] {
	case keep:
		return delay, nil
	case notifyAll:
		all("notify")
		return delay, nil
	case autoAll:
		all("auto")
	case each:
		s.gap()
		if s.env.PickStacks != nil {
			delayGiven = true // il se règle dans la liste
			if err := s.env.PickStacks(s.pal, &pickList{rows: chosen, def: delay, title: "Réglages par application", label: "Réglages", step: s.step()}); err != nil {
				return delay, err
			}
		} else if err := s.askEach(cands); err != nil {
			return delay, err
		}
	}
	if !slices.ContainsFunc(chosen, (*candidate).hasAuto) {
		return delay, nil
	}
	if !delayGiven {
		var err error
		if delay, err = s.askDelay(delay); err != nil {
			return delay, err
		}
	}
	return delay, s.askHours()
}

// askHours : quand installer. Une application redémarre pendant son installation : la question n'est posée que si l'une d'elles
// s'installe automatiquement. L'heure du serveur est montrée, car il n'est pas toujours réglé sur celle de l'utilisateur.
func (s *setup) askHours() error {
	c := &choice{step: s.under(), title: "À quel moment installer ?", label: "Heures",
		text: []string{"Une application redémarre pendant son installation. Un correctif pour une faille critique n'attend pas la plage choisie.",
			"Ces heures sont celles du serveur, où il est " + s.env.Now().Format("15:04") + "."}}
	values := []string{"", nightHours}
	c.opts = []reply{{"À toute heure", ""}, {"La nuit", between(nightHours)}}
	if i := slices.Index(values, s.window); i >= 0 {
		c.cur = i
	} else { // reprise d'une version 0.1
		values, c.cur = append(values, s.window), len(values)
		c.opts = append(c.opts, reply{"Garder la plage actuelle", between(s.window)})
	}
	if err := s.ask(c); err != nil {
		return err
	}
	s.window = values[c.cur]
	return nil
}

// between : « entre 02:00 et 05:00 ».
func between(window string) string { return "entre " + strings.Replace(window, "-", " et ", 1) }

// fixDelay : le délai d'un correctif de sécurité confirmé, quand init n'en règle pas d'autre.
var fixDelay = fmt.Sprintf("%d heures", config.DefaultDelaiSecurite/3600)

func (s *setup) askDelay(delay string) (string, error) {
	values := slices.Clone(delayChoices)
	if !slices.Contains(values, delay) { // repris d'une version 0.1
		values = append([]string{delay}, values...)
	}
	c := &choice{title: "Délai avant l'installation automatique", label: "Délai", cur: slices.Index(values, delay),
		text: []string{"Si la version est retirée ou remplacée pendant ce délai, elle n'est pas installée.",
			"Un correctif de sécurité confirmé attend seulement " + fixDelay + "."}}
	if s.pal.tty {
		c.step = s.step() // la suite de la même question
	}
	for _, v := range values {
		c.opts = append(c.opts, reply{humanDelay(v), map[bool]string{true: "recommandé"}[v == defaultDelay]})
	}
	if err := s.ask(c); err != nil {
		return delay, err
	}
	return values[c.cur], nil
}

// askGithub : rien à demander tant qu'une lecture par heure tient dans la limite de GitHub. Au-delà, la question propose les
// intervalles qui conviennent, le plus court d'abord.
func (s *setup) askGithub(chosen []*candidate) error {
	lists := githubLists(chosen)
	advice := updater.GithubAdvice(lists)
	if advice <= config.DefaultGithub || hasGithubToken(s.p) {
		return nil
	}
	c := &choice{title: "Lecture de GitHub", label: "Lecture de GitHub",
		text: []string{"dockbump y lit les failles et les notes de version. " + updater.GithubNeed(lists, "environ ") + "."}}
	var values []string
	for _, h := range updater.GithubSteps {
		if h*3600 < advice || len(values) == 4 {
			continue
		}
		v := fmt.Sprintf("%dh", h)
		values = append(values, v)
		c.opts = append(c.opts, reply{"Toutes les " + strings.Replace(durationText(v), "1 jour", "24 h", 1), map[bool]string{true: "recommandé"}[h*3600 == advice]})
	}
	if s.yes {
		s.github = values[0]
		return nil
	}
	c.step = s.under()
	if err := s.ask(c); err != nil {
		return err
	}
	s.github = values[c.cur]
	return nil
}

// askTimer, quand init est relancé : le passage de chaque heure, laissé pour plus tard ou en observation seulement.
func (s *setup) askTimer() error {
	if !s.wantsTimer() {
		return nil
	}
	c := yesNo("Activer la vérification automatique ?", 0, "Toutes les heures, dockbump recherche les nouvelles versions et vous prévient. Il n'installe rien.")
	c.step, c.label = s.next(), "Vérification"
	switch {
	case timerOn(s.run):
		c.title, c.text = "Appliquer vos choix ?", []string{"Pour l'instant, la vérification automatique observe seulement : elle n'envoie aucun message et n'installe rien."}
	case s.observes():
		c.text = []string{"Toutes les heures, dockbump recherche les nouvelles versions, sans message ni installation."}
	case s.auto:
		c.text = []string{"Toutes les heures, dockbump recherche les nouvelles versions et vous prévient. Après le délai, il installe celles que vous avez choisi d'installer automatiquement."}
	}
	if err := s.ask(c); err != nil {
		return err
	}
	s.timer = c.cur == 0
	return nil
}

// ── récapitulatif ──

// recap dit en clair ce qui va être fait : les choix, puis ce qui sera écrit sur le serveur.
func (s *setup) recap(chosen []*candidate, def, window string, replacing bool) []string {
	p := s.pal.screen(s.pal.width, frameWidth)
	var out []string
	row := func(label, text string) { // « Libellé   texte », le texte replié sous lui-même
		for _, l := range wrapWords(text, max(12, p.text()-labelWidth)) {
			out = append(out, p.dim(padRight(label, labelWidth))+l)
			label = ""
		}
	}
	byMode, byDelay := map[string][]string{}, map[string][]string{} // pile, ou pile/service quand il a son réglage
	var all, skipped []string
	for _, c := range chosen {
		m := cmp.Or(c.mode, "notify")
		all, byMode[m] = append(all, c.st.Name), append(byMode[m], c.st.Name)
		if d := stackDelay(c, def); d != def && c.hasAuto() {
			byDelay[d] = append(byDelay[d], c.st.Name)
		}
		for _, sr := range c.subs {
			for _, n := range sr.names {
				name := c.st.Name + "/" + n
				if !sr.follow {
					skipped = append(skipped, name)
					continue
				}
				if own := effective(c, sr); own != m {
					byMode[own] = append(byMode[own], name)
				}
				if sr.delay != "" && sr.delay != stackDelay(c, def) && effective(c, sr) == "auto" {
					byDelay[sr.delay] = append(byDelay[sr.delay], name)
				}
			}
		}
	}
	row("Applications", strings.Join(all, ", "))
	means := map[string]string{"notify": "annoncées, jamais installées automatiquement", "auto": "installées automatiquement après " + humanDelay(def),
		"manual": "ignorées : aucun message, aucune installation"}
	modes := map[string][2]string{"notify": {modeVerb("notify"), ""}, "auto": {modeVerb("auto"), "après " + humanDelay(def) + " : "}, "manual": {modeVerb("manual"), ""}}
	for _, m := range []string{"notify", "auto", "manual"} {
		switch l := byMode[m]; {
		case len(l) == 0:
		case len(byMode) == 1:
			row("Nouvelles versions", means[m])
		default:
			row(modes[m][0], modes[m][1]+strings.Join(l, ", "))
		}
	}
	for _, d := range delayChoicesAnd(byDelay) {
		row("Autre délai", humanDelay(d)+" : "+strings.Join(byDelay[d], ", "))
	}
	if n, err := textutil.ParseDuration(def); err == nil && n > config.DefaultDelaiSecurite && len(byMode["auto"]) > 0 {
		row("Sécurité", "correctifs confirmés installés après "+fixDelay)
	}
	if window != "" && len(byMode["auto"]) > 0 {
		row("Plage horaire", "installations automatiques "+between(window))
	}
	if len(skipped) > 0 {
		row("Services non suivis", strings.Join(skipped, ", "))
	}
	for _, l := range s.logins {
		at := l.host
		if name := l.account(); name != "" {
			at += ", compte " + name
		}
		row("Connexion", at)
	}
	for _, n := range s.unread {
		row("Connexion", n.host+", à configurer plus tard")
	}
	if s.github != "" {
		row("Lecture de GitHub", "toutes les "+durationText(s.github))
	}
	if !s.yes {
		if s.has(timerUnit) {
			row("Vérification", "toutes les heures"+map[bool]string{true: ", sans message ni installation"}[s.observes()])
		}
		switch {
		case s.observes():
		case s.alert != nil:
			row("Notifications", formatName(s.alert.format))
		case s.wantsAlert():
			row("Notifications", "à configurer plus tard")
		default:
			row("Notifications", "déjà configurées")
		}
		if s.has(pageUnit) {
			row("Page web", map[bool]string{true: "activée", false: "non activée"}[s.page || s.pageActive()])
		}
	}
	return append(append(out, ""), s.small(append([]string{"L'installation ne modifie pas vos conteneurs."}, s.written(replacing)...))...)
}

// small : des phrases repliées, en gris.
func (s *setup) small(text []string) []string {
	p := s.pal.screen(s.pal.width, frameWidth)
	var out []string
	for _, t := range text {
		for _, l := range wrapWords(t, p.text()) {
			out = append(out, p.dim(l))
		}
	}
	return out
}

// agree montre body et demande l'accord. question : « Installer ? ». Rien n'est écrit sans un oui ; en simulation, rien ne l'est jamais.
func (s *setup) agree(title, question string, body []string) bool {
	if s.pal.tty && s.env.Choose != nil && !s.yes {
		c := &choice{title: title, body: body, opts: []reply{{label: strings.TrimSuffix(question, " ?")}, {label: "Annuler"}}}
		return c.ask(s.env, s.pal, s.pr, s.log) == nil && c.cur == 0
	}
	p := s.pal.screen(s.pal.width, frameWidth)
	s.log("")
	if title != "" {
		s.log(p.title(title, ""))
		s.log(p.gap())
	}
	for _, l := range body {
		s.log(p.bar(l))
	}
	if p.close(s.log); title != "" {
		s.log("")
	}
	return s.yes || s.g.dryRun || s.confirm(question)
}

// written : ce qui sera écrit sur le serveur, en une ou deux phrases.
func (s *setup) written(replacing bool) []string {
	var files, kept []string
	units := false
	for _, st := range s.steps {
		switch {
		case st.kind == "bin":
			files = append(files, st.path)
		case st.kind == "unit" && st.replaces:
			kept = append(kept, filepath.Base(st.path))
		case st.kind == "unit":
			units = true
		case st.kind == "dir" && (st.path == s.p.ConfigDir || st.path == s.p.StateDir):
			files = append(files, st.path)
		}
	}
	if units {
		files = append(files, "services systemd dockbump")
	}
	var out []string
	if len(files) > 0 {
		out = append(out, "Fichiers installés : "+strings.Join(files, ", ")+".", "Désinstallation complète : sudo dockbump uninstall.")
	}
	if len(kept) > 0 {
		out = append(out, "Fichiers mis à jour, avec sauvegarde de l'ancienne version : "+strings.Join(kept, ", ")+".")
	}
	if replacing {
		out = append(out, "Vos réglages actuels seront remplacés ; une copie en est conservée.")
	}
	return out
}

// confirm : Entrée accepte ; une réponse absente (entrée épuisée) refuse.
func (s *setup) confirm(question string) bool {
	for {
		a, err := s.pr.ask("   " + question + " [O/n] ")
		if err != nil {
			return false
		}
		switch strings.ToLower(a) {
		case "", "o", "oui", "y", "yes":
			return true
		case "n", "non", "no", "q":
			return false
		}
		s.log("   Réponse non valide : répondez par o ou n.")
	}
}

// ── installation ──

// install pose le programme et ses services, puis revérifie. Faux : arrêté, la raison est dite.
func (s *setup) install() bool {
	if len(s.steps) == 0 {
		return true
	}
	if err := runInstall(s.run, s.steps, s.reload, func(string) {}); err != nil {
		s.log(s.pal.bar(s.pal.bad("✗") + " Installation interrompue : " + textutil.CleanText(err.Error(), 400)))
		return false
	}
	for _, k := range s.ck.all(s.sub.flags["--skip-checks"]) {
		if !k.ok && k.level == blocking {
			problemLines(s.pal, k, s.log)
			s.log(s.pal.bar(s.pal.bad("Installation arrêtée") + " : corrigez ce point, puis relancez la commande."))
			return false
		}
	}
	s.log(s.pal.answer("Programme installé"))
	return true
}

// activate applique les réponses : alertes, passage automatique, page, premier passage. Un échec est dit et n'arrête pas la suite.
func (s *setup) activate() (int, error) {
	p, log := s.pal, s.log
	for _, l := range s.logins { // avant la première vérification, qui en a besoin
		if err := saveLogin(s.p, l); err != nil {
			p.para(p.warn("⚠")+" ", err.Error(), nil, log)
		} else {
			log(p.answer("Connexion à " + l.host + " enregistrée"))
		}
	}
	if s.alert != nil {
		if err := notify.SaveWebhook(s.p.Webhook, s.p.WebhookFmt, s.alert.url, s.alert.format); err != nil {
			log(p.bar(p.warn("⚠") + " Les notifications n'ont pas pu être enregistrées : " + textutil.CleanText(err.Error(), 200)))
		} else {
			log(p.answer("Notifications configurées"))
		}
	}
	code, err := scheduleStep(s.env, p, s.run, s.passage, s.yes, s.fresh, s.auto, log)
	if err != nil {
		return code, err
	}
	if s.timer {
		s.startTimer()
	}
	if s.page {
		s.startPage()
	}
	return code, nil
}

func (s *setup) startTimer() {
	p, log := s.pal, s.log
	if s.observesUnchosen() {
		if err := setSchedule(s.env, s.run, passRun); err != nil {
			log(p.bar(p.warn("⚠") + " La vérification automatique n'a pas pu être réglée : " + textutil.CleanText(err.Error(), 200)))
			return
		}
	}
	if r := s.run.Run([]string{"systemctl", "enable", "--now", timerUnit}, true, 60*time.Second); r.RC != 0 {
		log(p.bar(p.warn("⚠") + " La vérification automatique n'a pas pu être activée : " + shortErr(r)))
		return
	}
	log(p.answer("Vérification automatique activée"))
	// Le premier passage part sans attendre l'heure suivante : sinon la page reste vide jusque-là. Seulement sans historique : rien
	// n'a encore été observé, donc le délai commence et rien ne peut être installé par ce passage.
	if _, there := exists(s.p.State); there {
		return
	}
	s.started = s.run.Run([]string{"systemctl", "start", "--no-block", serviceUnit}, true, 60*time.Second).RC == 0
}

func (s *setup) startPage() {
	p, log := s.pal, s.log
	if r := s.run.Run([]string{"systemctl", "enable", "--now", pageUnit}, true, 60*time.Second); r.RC != 0 {
		log(p.bar(p.warn("⚠") + " La page web n'a pas pu être activée : " + shortErr(r)))
		s.page = false
		return
	}
	if addr := s.pageAddr(); addr != "" {
		for range 20 { // systemd rend la main avant que la page écoute (certificat à créer)
			if s.env.Dial(addr) == nil {
				log(p.answer("Page web activée"))
				return
			}
			s.env.Pause(300 * time.Millisecond)
		}
	}
	log(p.bar(p.warn("⚠") + " La page web est activée, mais ne répond pas. Pour consulter son journal :"))
	log(p.bar("  " + p.strong("sudo journalctl -u dockbump-page -n 20 --no-pager")))
	s.page = false
}

func (s *setup) pageAddr() string {
	ip, err := s.env.PageIP()
	if err != nil {
		return ""
	}
	return net.JoinHostPort(ip.String(), pagePort(s.env))
}

// ── fin ──

// done : l'outil est en place. Ce qui arrive maintenant, où le voir, et seulement les commandes qui servent encore.
func (s *setup) done(title string) {
	p, log := s.pal.screen(s.pal.width, frameWidth), s.log
	log("")
	if p.frame {
		log(p.titled(p.green(), "✓ "+title, ""))
		log(p.gap())
	} else {
		log(" " + p.ok("✓") + " " + p.wrap("1", title))
		log("")
	}
	if s.started {
		log(p.bar("Première vérification en cours (environ une minute)."))
		log(p.gap())
	}
	page := s.page || s.pageActive()
	if addr := s.pageAddr(); page && addr != "" {
		p.command("Consulter la page web", "https://"+addr+"/", log)
	}
	_, alerts := exists(s.p.Webhook)
	if !alerts && !s.observes() {
		p.command("Activer les notifications", "sudo dockbump set-webhook", log)
	}
	if s.has(timerUnit) && !timerOn(s.run) && !s.timer {
		p.command("Activer la vérification", timerOnCmd, log)
	}
	p.command("Modifier les réglages", "sudo dockbump edit", log)
	if s.page {
		log(p.gap())
		for _, l := range s.small([]string{pageCertNote}) {
			log(p.bar(l))
		}
	}
	p.close(log)

	// Ce qui mérite l'attention, dans son propre cadre.
	var notes [][2]string // texte, commande qui le règle
	if !alerts && !page && !s.observes() {
		notes = append(notes, [2]string{"Sans notifications ni page web, les nouvelles versions ne vous seront pas signalées."})
	}
	for _, n := range s.unread {
		text, command := n.later(s.p)
		notes = append(notes, [2]string{text, command})
	}
	if w := stacks.Watchtowers(s.run); len(w) > 0 {
		notes = append(notes, [2]string{"Watchtower est également actif sur ce serveur. Deux outils ne doivent pas mettre à jour les mêmes conteneurs. Pour l'arrêter :",
			"sudo docker stop " + strings.Join(w, " ")})
	}
	for _, k := range s.ck.all(s.sub.flags["--skip-checks"]) { // présents, mais lisibles par d'autres comptes
		if k.ok || k.fix == "" || strings.Contains(k.detail, " absent") {
			continue
		}
		switch k.id() {
		case "webhook":
			notes = append(notes, [2]string{"L'adresse de notification est lisible par d'autres comptes du serveur. Pour la protéger :", k.fix})
		case "creds":
			notes = append(notes, [2]string{"Les identifiants de registre sont lisibles par d'autres comptes du serveur. Pour les protéger :", k.fix})
		}
	}
	for i, n := range notes {
		if i == 0 && p.frame {
			log(p.titled(p.amber(), "Points d'attention", ""))
		}
		log(p.gap())
		p.para(p.warn("⚠")+" ", n[0], nil, log)
		if n[1] != "" {
			log(p.bar("  " + p.strong(n[1])))
		}
	}
	if len(notes) > 0 {
		p.close(log)
	}
}

// command : ce que l'on veut faire, et la commande ou le lien à copier.
func (p palette) command(label, c string, log func(string)) {
	log(p.bar(padRight(label, 28) + p.strong(c)))
}

// ── les deux déroulés ──

// first : première installation, ou --force. Les questions, le récapitulatif, l'accord, puis tout le reste.
func (s *setup) first(replacing bool, delay string, delayGiven bool) (int, error) {
	p, log := s.pal, s.log
	if p.tty {
		log(" " + p.dim("Détection des applications…"))
	}
	detected, err := s.env.Detect(s.run, nil)
	cands := describeCandidates(detected)
	if err == nil {
		s.findLogins(cands)
	}
	if p.tty {
		s.connector(progress{}).erase()
	}
	if err != nil {
		return 0, err
	}
	if len(cands) == 0 {
		log("")
		log(" Aucune application Docker Compose n'a été trouvée sur ce serveur. Rien n'a été installé.")
		return 1, nil
	}
	old := legacyChoices(config.OldFile(s.p.Config), cands)
	if old != nil {
		s.window = old.window
		if !delayGiven {
			delay = old.delay
		}
		log(p.answer("Réglages de la version 0.1 repris de " + config.OldFile(s.p.Config)))
	}
	if s.yes {
		f := p.screen(p.width, wideFrame)
		log("")
		log(f.title("Applications détectées", ""))
		log(f.gap())
		stacksTable(f, cands, log)
		f.close(log)
		s.pickByFlags(cands)
		apps := followedApps(cands)
		_ = s.askLogins(needsOf(s.readable, apps), apps, s.under) // --yes : aucune question, donc aucune erreur
	} else {
		s.total = 2
		for _, more := range []bool{s.wantsAlert(), s.wantsPage()} {
			if more {
				s.total++
			}
		}
		s.gap()
		if err := s.askStacks(cands, delay); err != nil {
			return s.cancelled()
		}
		if apps := followedApps(cands); s.askLogins(needsOf(s.readable, apps), apps, s.under) != nil {
			return s.cancelled()
		}
		if slices.ContainsFunc(cands, (*candidate).following) {
			if delay, err = s.askMode(cands, delay, delayGiven); err != nil {
				return s.cancelled()
			}
		}
	}
	var chosen []*candidate
	for _, c := range cands {
		if c.following() {
			chosen = append(chosen, c)
			s.auto = s.auto || c.hasAuto()
		}
	}
	if len(chosen) == 0 {
		log("")
		log(" Aucune application n'est sélectionnée. Rien n'a été installé.")
		return 1, nil
	}
	if err := s.askGithub(chosen); err != nil {
		return s.cancelled()
	}
	if !s.yes {
		if s.wantsAlert() {
			if err := s.askAlert(); err != nil {
				return s.cancelled()
			}
		}
		if s.wantsPage() {
			if err := s.askPage(); err != nil {
				return s.cancelled()
			}
		}
		s.timer = s.wantsTimer()
	}
	text := []byte(initText(chosen, s.env.Now().Format("2006-01-02"), delay, s.window, s.github))
	if _, err := checkChoices(text); err != nil {
		log("✗ Erreur interne : les réglages produits ne sont pas valides. Rien n'a été enregistré.\n  " + err.Error())
		return 1, nil
	}
	if !s.agree("Récapitulatif", map[bool]string{true: "Installer ?", false: "Enregistrer ?"}[len(s.steps) > 0], s.recap(chosen, delay, s.window, replacing)) {
		return s.cancelled()
	}
	if s.g.dryRun {
		log(p.bar("Simulation : rien n'a été modifié."))
		return 0, nil
	}
	if !s.yes {
		log("")
	}
	if !s.install() {
		return 1, nil
	}
	if code, err := s.write(text, replacing); err != nil || code != 0 {
		return code, err
	}
	log(p.answer("Réglages enregistrés"))
	legacyWebhook(s.env, s.p, p, log)
	legacyNotice(p, s.p, old, log)
	code, err := s.activate()
	if err != nil {
		return code, err
	}
	s.done("Installation terminée")
	return code, nil
}

// write écrit le fichier de choix, relu aussitôt. Un fichier déjà là est gardé en copie.
func (s *setup) write(text []byte, replacing bool) (int, error) {
	if replacing {
		old, err := os.ReadFile(s.p.Config)
		if err != nil {
			return 0, err
		}
		if string(old) == string(text) {
			return 0, nil
		}
		return applyEdit(s.env, s.g, s.p.Config, s.pr, true, old, text, func(m string) { s.log(s.pal.bar(m)) }, func() {})
	}
	if err := writeNew(s.p.Config, text); err != nil {
		return 0, fmt.Errorf("écriture impossible : %w", err)
	}
	if _, err := s.env.LoadChoices(s.p.Config); err != nil {
		os.Remove(s.p.Config)
		return 0, fmt.Errorf("les réglages écrits ne sont pas valides, le fichier a été retiré : %w", err)
	}
	return 0, nil
}

// again : les réglages existent. Le programme et ses services sont complétés, puis seules les questions encore sans réponse sont
// posées ; les choix ne changent pas.
func (s *setup) again() (int, error) {
	p, log := s.pal, s.log
	_, hadUnit := exists(filepath.Join(s.env.UnitDir, serviceUnit))
	installed := false
	if len(s.steps) > 0 {
		question := map[bool]string{true: "Mettre à jour ?", false: "Installer ?"}[hadUnit]
		title := ""
		if p.tty {
			title = "Vos réglages sont conservés"
		}
		if !s.agree(title, question, s.small(s.written(false))) {
			return s.cancelled()
		}
		if s.g.dryRun {
			log(p.bar("Simulation : rien n'a été modifié."))
			return 0, nil
		}
		if !s.install() {
			return 1, nil
		}
		installed = true
	}
	ch, err := s.env.LoadChoices(s.p.Config)
	if err != nil {
		return 0, err
	}
	s.auto = anyAuto(ch)
	_, hasUnit := exists(filepath.Join(s.env.UnitDir, serviceUnit))
	s.fresh = hasUnit && !hadUnit
	if s.fresh { // réglages gardés (uninstall --keep-data, passage depuis docker-update) : comme une première installation
		log(p.answer("Réglages existants conservés : " + s.p.Config))
	}
	if s.passage != "" && !s.fresh && !s.g.dryRun { // le seul réglage d'init hors du fichier
		return scheduleStep(s.env, p, s.run, s.passage, s.yes, false, s.auto, log)
	}
	if !s.yes && !s.g.dryRun {
		apps, needs := s.missingLogins(ch)
		s.total += len(needs)
		for _, more := range []bool{s.wantsAlert(), s.wantsTimer(), s.wantsPage()} {
			if more {
				s.total++
			}
		}
		if err = s.askLogins(needs, apps, s.next); err == nil && s.wantsAlert() {
			err = s.askAlert()
		}
		if err == nil {
			err = s.askTimer()
		}
		if err == nil && s.wantsPage() {
			err = s.askPage()
		}
		if err != nil { // q : aucune réponse n'est appliquée
			s.alert, s.timer, s.page, s.logins = nil, false, false, nil
			if !installed && !s.fresh {
				return s.cancelled()
			}
		}
	}
	if s.alert != nil || s.timer || s.page || s.fresh || len(s.logins) > 0 {
		log("")
		code, err := s.activate()
		if err != nil {
			return code, err
		}
		s.done("Installation terminée")
		return code, nil
	}
	if installed {
		s.done("Mise à jour terminée")
		return 0, nil
	}
	log("")
	log(" dockbump est déjà installé et configuré. Rien n'a été modifié.")
	log("")
	f := p.screen(p.width, frameWidth)
	if f.frame {
		log(f.title("Commandes utiles", ""))
	}
	for _, c := range [][2]string{{"Modifier les réglages", "sudo dockbump edit"}, {"Suivre une application", "sudo dockbump add NOM"},
		{"Refaire la configuration", "sudo dockbump init --force"}} {
		f.command(c[0], c[1], log)
	}
	f.close(log)
	return 1, nil
}
