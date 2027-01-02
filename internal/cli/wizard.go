package cli

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
// écrit ni installé avant. Ensuite : seulement ce qui manque (passage automatique, notifications, page, connexions). --yes ne pose aucune
// question et n'active rien.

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

	asked, total int               // numéro de la question, nombre de questions d'après les réponses données
	back         bool              // une question a déjà été posée : Échap y revient
	last         map[string]string // la réponse donnée à chaque question, proposée d'avance si l'on y revient

	// applications : toutes, la liste où les choisir, celles qui sont suivies
	cands  []*candidate
	list   *pickList
	chosen []*candidate
	// start remet les modes et les délais d'origine ; own, ceux réglés application par application
	start, own func()
	kind       int     // ce qui a été choisi pour les nouvelles versions
	delay      string  // le délai commun
	usual      string  // le délai commun avant la question : celui de --delai, de la version 0.1 ou par défaut
	delayGiven bool    // --delai : pas de question
	wait       string  // le délai commun répondu, proposé d'avance si l'on y revient
	hours      *string // la plage horaire répondue, de même ; "" : à toute heure
	oldWindow  string  // la plage horaire de la version 0.1

	// réponses
	tell  int            // comment être prévenu : byMessage, byPage…
	alert *webhookAnswer // nil : plus tard, ou déjà réglé
	typed *webhookAnswer // l'adresse déjà saisie, reprise si l'on revient sur sa question
	timer bool
	page  bool
	// github : intervalle de lecture de GitHub, calculé ("" : celui par défaut, qui suffit presque toujours)
	github string
	// window : plage horaire des installations automatiques ("" : à toute heure)
	window string
	// readable : les images lisibles ou non au départ ; logins : les connexions à enregistrer ; unread : celles laissées pour plus tard
	readable map[string]bool
	logins   []login
	unread   []*loginNeed
	known    map[string]*login // la réponse déjà donnée pour chaque registre (nil : plus tard)
	// état
	auto    bool // une application est en auto
	started bool // premier passage lancé
}

// webhookAnswer : l'adresse des notifications. unsent : gardée alors que le message de test n'est pas parti.
type webhookAnswer struct {
	url, format string
	unsent      bool
}

const pageCertNote = "À la première visite, le navigateur affiche un avertissement. C'est normal : le certificat de la page est créé par votre serveur."

// step : le numéro de la question posée ; elle seule : pas de numéro.
func (s *setup) step() progress {
	if s.total < 2 {
		return progress{}
	}
	return progress{s.asked, s.total}
}

// busy dit ce qui est en cours, le temps d'une attente, au terminal ; done l'efface.
func (s *setup) busy(text string) (done func()) {
	if !s.pal.tty {
		return func() {}
	}
	mark := s.env.shown
	s.log(" " + s.pal.dim(text))
	return func() { s.env.rewind(mark) }
}

// gap sépare deux questions ; au terminal, le cadre le fait déjà.
func (s *setup) gap() {
	if !s.pal.tty {
		s.log("")
	}
}

func (s *setup) ask(c *choice) error {
	s.gap()
	c.back = s.back
	if i := slices.IndexFunc(c.opts, func(o reply) bool { return o.label == s.last[c.label] }); i >= 0 {
		c.cur = i
	}
	if err := c.ask(s.env, s.pal, s.pr, s.log); err != nil {
		return err
	}
	if s.last == nil {
		s.last = map[string]string{}
	}
	s.last[c.label] = c.opts[c.cur].label
	return nil
}

// question : une étape de init. On peut y revenir : reset remet donc à neuf ce qu'elle règle, qu'elle soit posée ou non.
type question struct {
	wanted func() bool // a-t-elle lieu d'être, d'après les réponses données jusque-là (nil : toujours)
	reset  func()
	put    func() error
	plain  bool // sans numéro : l'accord final
}

func (q question) due() bool { return q.wanted == nil || q.wanted() }

// walk pose les questions dans l'ordre, numérotées. Échap revient à la dernière posée : sa réponse est effacée de l'écran, et proposée
// d'avance.
func (s *setup) walk(questions ...question) error {
	type mark struct{ at, asked, shown int }
	var trail []mark
	for i := 0; i < len(questions); {
		q := questions[i]
		if q.reset != nil {
			q.reset()
		}
		if !q.due() {
			i++
			continue
		}
		here := mark{i, s.asked, s.env.shown}
		s.back = s.pal.tty && len(trail) > 0
		if !q.plain {
			s.count(questions[i+1:])
		}
		switch err := q.put(); {
		case errors.Is(err, errBack) && len(trail) > 0:
			here, trail = trail[len(trail)-1], trail[:len(trail)-1]
			i, s.asked = here.at, here.asked
			s.env.rewind(here.shown)
		case err != nil:
			return err
		default:
			trail = append(trail, here)
			i++
		}
	}
	return nil
}

// count numérote la question à poser. Le total compte celles qui suivront (next) d'après les réponses déjà données : il change quand une réponse
// en ajoute ou en retire.
func (s *setup) count(next []question) {
	s.asked++
	s.total = s.asked
	for _, q := range next {
		if !q.plain && q.due() {
			s.total++
		}
	}
}

var errNone = errors.New("aucune application sélectionnée")

// settle relève les applications suivies, après chaque question qui peut les changer.
func (s *setup) settle() error {
	s.chosen, s.auto = nil, false
	for _, c := range s.cands {
		if c.following() {
			s.chosen, s.auto = append(s.chosen, c), s.auto || c.hasAuto()
		}
	}
	if len(s.chosen) == 0 {
		return errNone
	}
	return nil
}

// keepSettings met de côté les modes, délais et plages de ces applications ; la fonction rendue les remet.
func keepSettings(cands []*candidate) (restore func()) {
	var undo []func()
	for _, c := range cands {
		mode, delay := c.mode, c.delay
		undo = append(undo, func() { c.mode, c.delay = mode, delay })
		for _, sr := range c.subs {
			mode, delay, window := sr.mode, sr.delay, sr.window
			undo = append(undo, func() { sr.mode, sr.delay, sr.window = mode, delay, window })
		}
	}
	return func() {
		for _, f := range undo {
			f()
		}
	}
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

// Comment être prévenu, dans l'ordre des réponses de meansQuestion.
const (
	byMessage = iota
	byPage
	byBoth
	byNothing
)

// askTold : comment être prévenu des nouvelles versions. Si les messages et la page manquent tous les deux, une question les réunit, suivie de
// l'adresse des messages s'ils sont choisis ; s'il n'en manque qu'un, la question ne porte que sur lui.
func (s *setup) askTold() []question {
	alert, page := sync.OnceValue(s.wantsAlert), sync.OnceValue(s.wantsPage)
	return []question{
		{wanted: func() bool { return alert() && page() }, put: s.meansQuestion},
		{wanted: func() bool { return alert() && (!page() || s.tell == byMessage || s.tell == byBoth) }, reset: func() { s.alert = nil }, put: s.alertQuestion},
		{wanted: func() bool { return page() && !alert() }, put: s.pageQuestion},
	}
}

func (s *setup) meansQuestion() error {
	c := &choice{step: s.step(), label: "Pour vous prévenir", title: "Comment vous prévenir ?",
		text: []string{"La page web n'a pas de mot de passe : tout appareil de votre réseau local peut la consulter."},
		opts: []reply{{"Par un message", "Discord, ntfy ou autre"}, {"Sur une page web", ""}, {"Les deux", ""}, {"Plus tard", ""}},
		said: map[int]string{byBoth: "Par un message et sur une page web"}}
	if err := s.ask(c); err != nil {
		return err
	}
	s.tell = c.cur
	s.page = s.tell == byPage || s.tell == byBoth
	return nil
}

// alertQuestion demande l'adresse des messages et en envoie un de test ; elle n'est enregistrée qu'à l'installation, et jamais
// affichée. Entrée : plus tard, ou garder celle déjà saisie quand on y revient.
func (s *setup) alertQuestion() error {
	s.alert = s.typed
	defer func() { s.typed = s.alert }()
	const title, what, then = "Notifications", "Adresse du webhook qui recevra les messages : Discord, ntfy ou autre.", "Un message de test est envoyé aussitôt."
	if s.pal.tty && s.env.AskSecret != nil {
		return s.askAlertScreen(&secretInput{step: s.step(), label: "Notifications", title: title, hint: "adresse du webhook",
			empty: map[bool]string{true: "configurer plus tard", false: keepAddress}[s.alert == nil], back: s.back,
			text: []string{what, then + " La saisie est masquée."}})
	}
	p, log := s.pal, s.log
	log("")
	log(p.title(s.step().numbered(title), ""))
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
			if text, sure := s.keptAlert(); sure {
				log(p.answer(text))
			} else {
				log(p.bar(p.warn("⚠") + " " + text))
			}
			return nil
		}
		url, format, err := notify.ReadWebhook(func() (string, error) { return raw, nil }, s.env.Probe)
		if err != nil {
			log(p.bar(p.warn("⚠") + " " + textutil.CleanText(err.Error(), 300)))
			question = "   Adresse (Entrée : configurer plus tard) : "
			continue
		}
		s.alert = &webhookAnswer{url: url, format: format}
		if s.g.dryRun {
			log(p.answer("adresse valide (" + formatName(format) + "), aucun message envoyé"))
			return nil
		}
		n := notify.NewFor(url, format, func(string) {})
		if sendTest(n) {
			log(p.answer("message de test envoyé (" + formatName(format) + ")"))
			return nil
		}
		s.alert.unsent = true
		p.para(p.warn("⚠")+" ", testFailed+n.Failure+".", nil, log)
		question = "   Autre adresse (Entrée : conserver celle-ci) : "
	}
}

const (
	keepAddress = "conserver cette adresse"
	testFailed  = "Le message de test n'a pas pu être envoyé : "
)

// keptAlert, quand rien n'est saisi : ce que devient la réponse. sure faux : l'adresse gardée n'a pas pu être essayée avec succès.
func (s *setup) keptAlert() (text string, sure bool) {
	switch {
	case s.alert == nil:
		return "à configurer plus tard", true
	case s.alert.unsent:
		return "adresse conservée, message de test non envoyé", false
	}
	return "adresse conservée", true
}

// askAlertScreen : la même question dans un cadre.
func (s *setup) askAlertScreen(in *secretInput) error {
	answer := func(text string) {
		for _, l := range s.pal.answered(in.label, text) {
			s.log(l)
		}
	}
	erase := func() { s.env.rewind(s.env.shown - 1) } // la ligne « vérification… », remplacée par le résultat
	for {
		in.buf, in.done = "", false
		if err := s.env.AskSecret(s.pal, in); err != nil {
			return err
		}
		if strings.TrimSpace(in.buf) == "" {
			text, sure := s.keptAlert()
			if sure {
				answer(text)
				return nil
			}
			for _, l := range s.pal.replied(s.pal.warn("⚠"), in.label, text) {
				s.log(l)
			}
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
		s.alert = &webhookAnswer{url: url, format: format}
		if s.g.dryRun {
			erase()
			answer(formatName(format) + ", adresse valide (simulation : aucun message envoyé)")
			return nil
		}
		n := notify.NewFor(url, format, func(string) {})
		sent := sendTest(n)
		if erase(); sent {
			answer(formatName(format) + ", message de test envoyé")
			return nil
		}
		s.alert.unsent = true
		in.warn, in.empty = testFailed+n.Failure+".", keepAddress
	}
}

func formatName(format string) string { return notify.FormatName(format) }

// pageQuestion : la page seule. Elle n'a pas de mot de passe : elle n'est activée que sur un « oui ».
func (s *setup) pageQuestion() error {
	c := yesNo("Activer la page web ?", 1, "Elle affiche l'état des mises à jour et ne permet aucune action. Elle n'a pas de mot de passe : tout appareil de votre réseau local peut la consulter.")
	c.step, c.label = s.step(), "Page web"
	err := s.ask(c)
	s.page = err == nil && c.cur == 0
	return err
}

// Ce qui a été choisi pour les nouvelles versions.
const (
	keepOld = iota
	notifyAll
	autoAll
	eachApp
)

// askApps : les applications à suivre.
func (s *setup) askApps() question {
	return question{put: func() error {
		s.gap()
		s.list.cur, s.list.step, s.list.back = 0, s.step(), s.back
		if err := s.askStacks(s.list); err != nil {
			return err
		}
		return s.settle()
	}}
}

// askMode : ce que dockbump fait d'une nouvelle version. « auto » ne vient que d'un choix : une réponse abandonnée n'en laisse rien.
func (s *setup) askMode() question { return question{put: s.modeQuestion} }

func (s *setup) modeQuestion() error {
	c := &choice{step: s.step(), label: "Nouvelles versions", title: "Quand une nouvelle version sort"}
	var kinds []int
	add := func(kind int, label, note string) {
		kinds, c.opts = append(kinds, kind), append(c.opts, reply{label, note})
	}
	if slices.ContainsFunc(s.chosen, wasSet) {
		add(keepOld, "Conserver les réglages de la version 0.1", "")
	}
	add(notifyAll, "Me prévenir", "recommandé")
	add(autoAll, "L'installer automatiquement", "après un délai de sécurité")
	add(eachApp, "Choisir pour chaque application", "")
	if err := s.ask(c); err != nil {
		return err
	}
	s.kind = kinds[c.cur]
	if s.start(); s.kind == eachApp {
		s.own()
	}
	if mode := map[int]string{notifyAll: "notify", autoAll: "auto"}[s.kind]; mode != "" {
		for _, x := range s.chosen {
			x.setMode(mode, false)
		}
	}
	return s.settle()
}

// wasSet : déjà réglée par la version 0.1.
func wasSet(c *candidate) bool { return c.preset }

// askEachApp : le mode et le délai de chaque application, une par une. Ce qui y a été réglé n'est pas perdu en revenant en arrière.
func (s *setup) askEachApp() question {
	return question{wanted: func() bool { return s.kind == eachApp }, put: func() error {
		s.gap()
		var err error
		if s.env.PickStacks != nil {
			err = s.pickEach(&pickList{rows: s.chosen, def: s.usual, title: "Réglages par application", label: "Réglages", step: s.step(), back: s.back})
		} else {
			err = s.askEach(s.cands)
		}
		if s.own = keepSettings(s.cands); err != nil {
			return err
		}
		return s.settle()
	}}
}

// pickEach montre la liste ; d y ouvre la question du délai, pour la ligne où l'on est, puis la liste revient.
func (s *setup) pickEach(l *pickList) error {
	for {
		err := s.env.PickStacks(s.pal, l)
		if !errors.Is(err, errAside) {
			return err
		}
		it, mark := l.visibleItems()[l.cur], s.env.shown
		c := &choice{step: l.step, title: "Délai pour " + it.name(), label: "Délai", back: true,
			text: []string{"Ce délai ne vaut que pour " + map[bool]string{true: "cette application", false: "ce service"}[it.sub == nil] + "."}}
		switch d, err := s.chooseDelay(c, it.delay(l.def), l.def); {
		case err == nil:
			it.setDelay(d, l.def)
			s.env.rewind(mark) // la réponse se lit dans la liste
		case !errors.Is(err, errBack):
			return err
		}
	}
}

// askHours : quand installer. Une application redémarre pendant son installation : la question n'est posée que si l'une d'elles
// s'installe automatiquement. L'heure du serveur est montrée, car il n'est pas toujours réglé sur celle de l'utilisateur.
func (s *setup) askHours() question {
	return question{wanted: func() bool { return s.auto && s.kind != keepOld }, reset: func() { s.window = s.oldWindow }, put: s.hoursQuestion}
}

func (s *setup) hoursQuestion() error {
	c := &choice{step: s.step(), title: "À quel moment installer ?", label: "Heures", back: s.back,
		text: []string{"Une application redémarre pendant son installation. Un correctif pour une faille critique n'attend pas la plage choisie.",
			"Ces heures sont celles du serveur, où il est " + s.env.Now().Format("15:04") + "."},
		opts: []reply{{"À toute heure", ""}, {"La nuit", between(nightHours)}}}
	values, current := []string{"", nightHours}, s.oldWindow
	if !slices.Contains(values, s.oldWindow) { // reprise d'une version 0.1
		values, c.opts = append(values, s.oldWindow), append(c.opts, reply{"Garder la plage actuelle", between(s.oldWindow)})
	}
	if s.hours != nil {
		if current = *s.hours; !slices.Contains(values, current) {
			values, c.opts = append(values, current), append(c.opts, reply{textutil.UpperFirst(between(current)), ""})
		}
	}
	w, err := s.chooseOr(c, values, current, other{reply: reply{"Autre plage", "à régler"}, hours: true, text: append(c.text[1:], hourlyNote), help: "Par exemple : 23h-6h.",
		ask: "Plage horaire (Entrée : revenir au choix précédent)", read: readHours, show: func(w string) string { return textutil.UpperFirst(between(w)) }})
	if err != nil {
		return err
	}
	s.window, s.hours = w, &w
	return nil
}

// between : « entre 02:00 et 05:00 ».
func between(window string) string { return "entre " + strings.Replace(window, "-", " et ", 1) }

// fixDelay : le délai d'un correctif pour une faille grave ou critique, quand init n'en règle pas d'autre.
var fixDelay = fmt.Sprintf("%d heures", config.DefaultDelaiSecurite/3600)

// askDelay : le délai commun, si quelque chose s'installe automatiquement. Dans la liste détaillée, il se règle application par application.
func (s *setup) askDelay() question {
	return question{wanted: func() bool {
		inList := s.kind == eachApp && s.env.PickStacks != nil
		return s.auto && !s.delayGiven && !inList && s.kind != keepOld
	}, reset: func() { s.delay = s.usual }, put: s.delayQuestion}
}

func (s *setup) delayQuestion() error {
	c := &choice{step: s.step(), title: "Délai avant l'installation automatique", label: "Délai", back: s.back,
		text: []string{"Si la version est retirée ou remplacée pendant ce délai, elle n'est pas installée.",
			"Un correctif pour une faille grave ou critique attend seulement " + fixDelay + "."}}
	d, err := s.chooseDelay(c, cmp.Or(s.wait, s.usual), s.usual)
	if err != nil {
		return err
	}
	s.delay, s.wait = d, d
	return nil
}

// chooseDelay pose la question c : un des délais courants, celui en place (current), d'autres à proposer (more), ou un autre, à saisir.
func (s *setup) chooseDelay(c *choice, current string, more ...string) (string, error) {
	values := delayOptions(append(more, current)...)
	for _, v := range values {
		c.opts = append(c.opts, reply{humanDelay(v), map[bool]string{true: "recommandé"}[v == defaultDelay]})
	}
	at := slices.IndexFunc(values, func(v string) bool { return sameDelay(v, current) })
	return s.chooseOr(c, values, values[at], other{reply: reply{"Autre délai", "en heures, en jours ou en semaines"}, help: "Par exemple : 5 jours, 12 heures ou 2 semaines.",
		ask: "Durée (Entrée : revenir aux délais proposés)", read: readDelay, show: humanDelay})
}

// other : la dernière réponse d'une question, une valeur à régler (dial), ou à écrire hors terminal.
type other struct {
	reply
	hours     bool                         // une plage horaire ; sinon un délai
	text      []string                     // ce qui est rappelé au terminal
	help, ask string                       // hors terminal : un exemple, et la question
	read      func(string) (string, error) // la valeur saisie, telle qu'elle s'écrit dans le fichier ; l'erreur se lit telle quelle
	show      func(string) string          // la même, en clair
}

// chooseOr pose la question c, dont les réponses valent values, current étant proposée d'avance ; la dernière réponse, o, en fait régler une
// autre. Échap y revient aux réponses proposées.
func (s *setup) chooseOr(c *choice, values []string, current string, o other) (string, error) {
	c.cur, c.opts = slices.Index(values, current), append(c.opts, o.reply)
	mark := s.env.shown
	for {
		s.gap()
		c.done = false
		if err := c.ask(s.env, s.pal, s.pr, s.log); err != nil {
			return "", err
		}
		if c.cur < len(values) {
			return values[c.cur], nil
		}
		if s.pal.tty {
			s.env.rewind(mark) // « Autre … » : la ligne qui reste donnera la valeur
		}
		if v, err := s.typeOther(c, current, o); !errors.Is(err, errBack) {
			return v, err
		}
	}
}

// typeOther fait régler la valeur, à partir de current ; ce qui ne convient pas se corrige sur place. errBack : retour aux réponses proposées.
func (s *setup) typeOther(c *choice, current string, o other) (string, error) {
	if s.pal.tty && s.env.AskSecret != nil {
		in := &secretInput{step: c.step, label: c.label, title: c.title, text: o.text, shown: true, back: true, dial: newDial(o.hours, current)}
		for mark := s.env.shown; ; {
			in.done = false
			if err := s.env.AskSecret(s.pal, in); err != nil {
				return "", err
			}
			s.env.rewind(mark)
			v, err := o.read(in.buf)
			if err == nil {
				for _, l := range s.pal.answered(c.label, o.show(v)) {
					s.log(l)
				}
				return v, nil
			}
			in.warn = err.Error()
		}
	}
	s.log(s.pal.bar(o.help))
	for {
		a, err := s.pr.ask("   " + o.ask + " : ")
		if err != nil {
			return "", err
		}
		if a == "" {
			return "", errBack
		}
		v, err := o.read(a)
		if err == nil {
			s.log(s.pal.answer(o.show(v)))
			return v, nil
		}
		s.log("   " + err.Error())
	}
}

// githubPace : l'intervalle de lecture de GitHub qui convient à ces applications, le plus court qui tienne dans sa limite de requêtes. "" : celui
// par défaut.
func (s *setup) githubPace() string {
	advice := updater.GithubAdvice(githubLists(s.chosen))
	if advice <= config.DefaultGithub || hasGithubToken(s.p) {
		return ""
	}
	return fmt.Sprintf("%dh", advice/3600)
}

// askTimer, quand init est relancé : le passage de chaque heure, laissé pour plus tard ou en observation seulement.
func (s *setup) askTimer() question {
	return question{wanted: sync.OnceValue(s.wantsTimer), reset: func() { s.timer = false }, put: s.timerQuestion}
}

func (s *setup) timerQuestion() error {
	c := yesNo("Activer la vérification automatique ?", 0, "Toutes les heures, dockbump recherche les nouvelles versions et vous prévient. Il n'installe rien.")
	c.step, c.label = s.step(), "Vérification"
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
	byMode, after := map[string][]string{}, map[string][]string{} // pile, ou pile/service quand il a son réglage ; after : ce qui s'installe, par délai
	var all, skipped, bases []string                              // bases : laissées hors des installations automatiques
	for _, c := range chosen {
		m, wait := cmp.Or(c.mode, "notify"), stackDelay(c, def)
		if all = append(all, c.st.Name); m == "notify" && s.auto && onlyDatabases(c) {
			bases = append(bases, c.st.Name)
		} else {
			byMode[m] = append(byMode[m], c.st.Name)
		}
		if m == "auto" && c.hasAuto() {
			after[wait] = append(after[wait], c.st.Name)
		}
		for _, sr := range c.subs {
			for _, n := range sr.names {
				name := c.st.Name + "/" + n
				if !sr.follow {
					skipped = append(skipped, name)
					continue
				}
				switch own := effective(c, sr); {
				case own == m:
				case sr.db && sr.mode == "":
					bases = append(bases, name)
				default:
					byMode[own] = append(byMode[own], name)
				}
				if d := subDelay(c, sr, def); effective(c, sr) == "auto" && (m != "auto" || d != wait) {
					after[d] = append(after[d], name)
				}
			}
		}
	}
	delays := delaysOf(after)
	same := len(byMode) < 2 && len(delays) < 2 // sinon, chacune est nommée une fois, à côté de ce qui en est fait
	if same {
		row("Applications", strings.Join(all, ", "))
	}
	common := cmp.Or(strings.Join(delays, ""), def) // leur délai à toutes, dans ce cas
	told := map[bool]string{true: "annoncées, "}[s.yes || !s.observes() && !s.untold()]
	means := map[string]string{"notify": told + "jamais installées automatiquement", "auto": "installées automatiquement" + map[bool]string{true: ","}[noDelay(common)] + " " + afterDelay(common),
		"manual": "ignorées : aucun message, aucune installation"}
	for _, m := range []string{"notify", "auto", "manual"} {
		switch l, label := byMode[m], modeVerb(m); {
		case len(l) == 0:
		case same:
			row("Nouvelles versions", means[m])
		case m == "auto":
			for _, d := range delays {
				row(label, afterDelay(d)+" : "+strings.Join(after[d], ", "))
				label = ""
			}
		default:
			row(label, strings.Join(l, ", "))
		}
	}
	if len(bases) > 0 {
		row("Bases de données", told+"jamais installées automatiquement : "+strings.Join(bases, ", "))
	}
	longest := def
	if len(delays) > 0 {
		longest = delays[len(delays)-1]
	}
	if n, err := textutil.ParseDuration(longest); err == nil && n > config.DefaultDelaiSecurite && len(byMode["auto"]) > 0 {
		row("Sécurité", "faille grave ou critique corrigée après "+fixDelay)
	}
	if window != "" && len(byMode["auto"]) > 0 {
		row("Plage horaire", between(window)+", sauf faille critique")
	}
	if len(skipped) > 0 {
		row("Services non suivis", strings.Join(skipped, ", "))
	}
	if !s.yes && s.has(timerUnit) {
		row("Vérification", "toutes les heures"+map[bool]string{true: ", sans message ni installation"}[s.observes()])
	}
	if s.github != "" {
		row("Lecture de GitHub", "toutes les "+strings.Replace(s.github, "h", " h", 1)+", car GitHub limite le nombre de requêtes")
	}
	if !s.yes {
		switch {
		case s.observes():
		case s.alert != nil:
			row("Notifications", formatName(s.alert.format)+map[bool]string{true: ", message de test non envoyé"}[s.alert.unsent])
		case s.wantsAlert():
			row("Notifications", map[bool]string{true: "non activées", false: "à configurer plus tard"}[s.tell == byPage])
		default:
			row("Notifications", "déjà configurées")
		}
		if s.has(pageUnit) {
			row("Page web", map[bool]string{true: "activée", false: "non activée"}[s.page || s.pageActive()])
		}
	}
	for _, l := range s.logins {
		row("Connexion", l.where())
	}
	for _, n := range s.unread {
		row("Connexion", n.host+", à configurer plus tard. D'ici là, "+n.what()+plural(len(n.images), " n'est pas vérifiée.", " ne sont pas vérifiées."))
	}
	out = append(out, "")
	for _, t := range s.cautions() {
		for i, l := range wrapWords(t, p.text()-2) {
			out = append(out, map[bool]string{true: p.warn("⚠") + " ", false: "  "}[i == 0]+l)
		}
		out = append(out, "")
	}
	return append(out, s.small(append([]string{"L'installation ne modifie pas vos conteneurs."}, s.written(replacing)...))...)
}

const notTold = "Sans notifications ni page web, les nouvelles versions ne vous seront pas signalées."

// untold : ni notifications ni page web : personne ne sera prévenu des nouvelles versions.
func (s *setup) untold() bool {
	return s.alert == nil && s.wantsAlert() && !s.page && !s.pageActive()
}

// cautions : ce qu'il faut savoir avant d'accepter, tant que cela peut encore se changer.
func (s *setup) cautions() []string {
	if s.yes {
		return nil // rien n'est demandé : done le dit
	}
	var out []string
	if s.untold() {
		out = append(out, notTold+map[bool]string{true: " Échap permet d'y revenir."}[s.back])
	}
	if len(s.watchtowers()) > 0 {
		out = append(out, "Watchtower est actif sur ce serveur : il peut installer une version avant la fin du délai. Les commandes pour l'arrêter sont données après l'installation.")
	}
	return out
}

// watchtowers : les conteneurs Watchtower en marche, s'ils gênent : quand dockbump doit lui aussi installer des versions.
func (s *setup) watchtowers() []string {
	if !s.auto {
		return nil
	}
	return stacks.Watchtowers(s.run)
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

// agree montre body et demande l'accord : nil s'il est donné. question : « Installer ? ». Rien n'est écrit sans un oui ; en simulation,
// rien ne l'est jamais.
func (s *setup) agree(title, question string, body []string) error {
	if s.pal.tty && s.env.Choose != nil && !s.yes {
		c := &choice{title: title, body: body, opts: []reply{{label: strings.TrimSuffix(question, " ?")}, {label: "Annuler"}}, back: s.back}
		if err := c.ask(s.env, s.pal, s.pr, s.log); err != nil {
			return err
		}
		if c.cur != 0 {
			return errQuit
		}
		return nil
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
	if s.yes || s.g.dryRun || s.confirm(question) {
		return nil
	}
	return errQuit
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
	for _, k := range s.ck.all(true) {
		if !k.ok {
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
		} else if s.alert.unsent {
			log(p.bar(p.warn("⚠") + " Adresse des notifications enregistrée, message de test non envoyé"))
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
	var notes [][]string // le texte, puis les commandes qui règlent le problème
	if !alerts && !page && !s.observes() {
		notes = append(notes, []string{notTold})
	}
	if s.alert != nil && s.alert.unsent {
		notes = append(notes, []string{"Le message de test n'a pas pu être envoyé : les notifications risquent de ne pas arriver. Pour réessayer :", "sudo dockbump notify-test"})
	}
	for _, n := range s.unread {
		text, command := n.later(s.p)
		notes = append(notes, []string{text, command})
	}
	if w := strings.Join(s.watchtowers(), " "); w != "" {
		notes = append(notes, []string{"Watchtower est actif sur ce serveur : il peut installer une version avant la fin du délai. Pour l'arrêter, et qu'il ne redémarre pas " +
			"avec le serveur :", "sudo docker update --restart=no " + w, "sudo docker stop " + w})
	}
	if !s.sub.flags["--skip-checks"] {
		for _, k := range s.ck.secrets() { // présents, mais lisibles par d'autres comptes
			if k.ok || k.fix == "" || strings.Contains(k.detail, " absent") {
				continue
			}
			switch k.id() {
			case "webhook":
				notes = append(notes, []string{"L'adresse de notification est lisible par d'autres comptes du serveur. Pour la protéger :", k.fix})
			case "creds":
				notes = append(notes, []string{"Les identifiants de registre sont lisibles par d'autres comptes du serveur. Pour les protéger :", k.fix})
			}
		}
	}
	for i, n := range notes {
		if i == 0 && p.frame {
			log(p.titled(p.amber(), "Points d'attention", ""))
		}
		log(p.gap())
		p.para(p.warn("⚠")+" ", n[0], nil, log)
		for _, command := range n[1:] {
			log(p.bar("  " + p.strong(command)))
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
	done := s.busy("Détection des applications…")
	detected, err := s.env.Detect(s.run, nil)
	cands := describeCandidates(detected)
	if err == nil {
		s.findLogins(cands)
	}
	if done(); err != nil {
		return 0, err
	}
	if len(cands) == 0 {
		log("")
		log(" Aucune application Docker Compose n'a été trouvée sur ce serveur. Rien n'a été installé.")
		return 1, nil
	}
	old := legacyChoices(config.OldFile(s.p.Config), cands)
	if old != nil {
		s.oldWindow = old.window
		if !delayGiven {
			delay = old.delay
		}
		log(p.answer("Réglages de la version 0.1 repris de " + config.OldFile(s.p.Config)))
	}
	s.cands, s.delay, s.usual, s.delayGiven, s.window = cands, delay, delay, delayGiven, s.oldWindow
	none := !slices.ContainsFunc(cands, func(c *candidate) bool { return len(c.follow) > 0 })
	if s.yes || none {
		f := p.screen(p.width, wideFrame)
		log("")
		log(f.title("Applications détectées", ""))
		log(f.gap())
		if none {
			for _, l := range f.unfollowable(cands, f.room(p.width, 4)) {
				log(l)
			}
		} else {
			stacksTable(f, cands, log)
		}
		f.close(log)
	}
	if none && !s.yes {
		log("")
		log(" Aucune de ces applications ne peut être suivie. Rien n'a été installé.")
		if slices.ContainsFunc(cands, func(c *candidate) bool { return len(c.problemsRaw) > 0 }) {
			log(" Corrigez les points marqués ✗, puis relancez la commande.")
		}
		return 1, nil
	}
	var questions []question
	if s.yes {
		s.pickByFlags(cands)
		s.unread = needsOf(s.readable, followedApps(cands))
		err = s.settle()
	} else {
		s.list = newPickList(cands, delay)
		s.start = keepSettings(cands)
		s.own = s.start
		if s.kind = notifyAll; slices.ContainsFunc(cands, wasSet) {
			s.kind = keepOld
		}
		_ = s.settle() // ce qui est coché d'avance : de quoi compter les questions
		questions = append([]question{s.askApps(), s.askMode(), s.askEachApp(), s.askDelay(), s.askHours()}, s.askTold()...)
		for _, host := range s.privateHosts() {
			questions = append(questions, s.askLogin(host, func() []appImages { return followedApps(cands) }))
		}
	}
	var text []byte
	var invalid error
	if err == nil {
		err = s.walk(append(questions, question{plain: true, put: func() error {
			s.timer, s.github = !s.yes && s.wantsTimer(), s.githubPace()
			text = []byte(initText(s.chosen, s.env.Now().Format("2006-01-02"), s.delay, s.window, s.github))
			if _, invalid = checkChoices(text); invalid != nil {
				return invalid
			}
			return s.agree("Récapitulatif", map[bool]string{true: "Installer ?", false: "Enregistrer ?"}[len(s.steps) > 0],
				s.recap(s.chosen, s.delay, s.window, replacing))
		}})...)
	}
	switch {
	case errors.Is(err, errNone):
		log("")
		log(" Aucune application n'est sélectionnée. Rien n'a été installé.")
		return 1, nil
	case invalid != nil:
		log("✗ Erreur interne : les réglages produits ne sont pas valides. Rien n'a été enregistré.\n  " + invalid.Error())
		return 1, nil
	case err != nil:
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
		if s.agree(title, question, s.small(s.written(false))) != nil {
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
		done := s.busy("Détection des applications…")
		apps, needs := s.missingLogins(ch)
		done()
		questions := append([]question{s.askTimer()}, s.askTold()...)
		for _, n := range needs {
			questions = append(questions, s.askLogin(n.host, func() []appImages { return apps }))
		}
		if s.walk(questions...) != nil { // q : aucune réponse n'est appliquée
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
