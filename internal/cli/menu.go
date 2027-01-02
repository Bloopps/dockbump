package cli

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/tomlmini"
)

// Menu de `edit` : tous les réglages du fichier, sans écrire de TOML. Rien n'est écrit avant l'enregistrement (résumé,
// confirmation) ; seules des valeurs valides peuvent être choisies ou saisies. La logique (menu) est séparée du terminal
// (runScreen) pour être testée touche par touche.

// menuStack : une pile suivie ou détectée.
type menuStack struct {
	name     string
	cand     *candidate // services détectés (nil : pile introuvable sur le serveur)
	orig     bool       // suivie dans le fichier
	on       bool       // suivie après l'enregistrement
	ignOrig  []string   // « ignorer » du fichier
	ign      []string
	traefik  []string // services Traefik dont la configuration est connue
	noAPI    string   // pourquoi les plugins ne peuvent pas passer en auto ("" : possible)
	services []string // services qui ont une table dans le fichier
}

// target : ce que règle un écran : toutes les applications, une pile, ou un service (un groupe : tous ses membres).
type target struct {
	stack    string
	services []string
}

func (t target) scopes() []scope {
	if len(t.services) == 0 {
		return []scope{{stack: t.stack}}
	}
	out := make([]scope, len(t.services))
	for i, s := range t.services {
		out[i] = scope{t.stack, s}
	}
	return out
}

type screenKind int

const (
	screenHome screenKind = iota
	screenTarget
	screenAdvanced
	screenServices
	screenAdd
	screenList
)

type screen struct {
	kind screenKind
	t    target
	set  *setting // screenList
	cur  int
}

// menuRow : une ligne d'écran. Sans action possible (pick faux), le curseur la saute.
type menuRow struct {
	pick        bool
	label       string
	value, note string // note : estompée, coupée la première
	set         *setting
	t           target
	open        *screen
	stack       *menuStack // ligne d'une pile (accueil, ajout)
	sub         *subRow    // ligne d'un service
	item        int        // screenList : rang de l'élément ; -1 : en ajouter un
	act         func()
	help        string
}

// menuInput : une saisie en cours.
type menuInput struct {
	ask, buf, err string
	dial          *dial // la valeur se règle avec les flèches au lieu de s'écrire
	apply         func(string) error
}

type values map[scope]map[string][]string

type menu struct {
	stacks    []*menuStack
	orig, cur values
	screens   []*screen
	input     *menuInput
	msg       string
	github    string // conseil pour « Lecture de GitHub » ("" : rien à conseiller)
	leaving   bool   // « abandonner ? » attend une réponse
	height    int
}

// newMenu : le fichier (text) et ce qui a été détecté. traefik : par pile, ses services Traefik et pourquoi leurs plugins
// ne peuvent pas passer en auto.
func newMenu(text string, detected []*stacks.Stack, traefik map[string]traefikInfo) (*menu, error) {
	ch, err := checkChoices([]byte(text))
	if err != nil {
		return nil, err
	}
	doc, err := tomlmini.Parse([]byte(text))
	if err != nil {
		return nil, err
	}
	m := &menu{orig: values{}, cur: values{}, screens: []*screen{{kind: screenHome}}}
	read := func(sc scope, t *tomlmini.Table) {
		m.orig[sc], m.cur[sc] = map[string][]string{}, map[string][]string{}
		for _, k := range t.Keys() {
			if s := settingOf(k); s != nil {
				v, _ := t.Get(k)
				m.orig[sc][k], m.cur[sc][k] = s.decode(v), s.decode(v)
			}
		}
	}
	read(scope{}, doc.Root)
	for _, t := range doc.Order {
		if t.Parent == "" {
			read(scope{stack: t.Name}, t)
		} else {
			read(scope{t.Parent, t.Name}, t)
		}
	}
	cands := map[string]*candidate{}
	for _, c := range describeCandidates(detected) {
		cands[c.st.Name] = c
	}
	add := func(name string, on bool) *menuStack {
		s := &menuStack{name: name, cand: cands[name], orig: on, on: on, traefik: traefik[name].services, noAPI: traefik[name].problem}
		m.stacks = append(m.stacks, s)
		return s
	}
	for _, sc := range ch.Stacks {
		s := add(sc.Name, true)
		s.ignOrig, s.ign = slices.Clone(sc.Ignorer), slices.Clone(sc.Ignorer)
		s.services = sc.SvcOrder
	}
	for _, st := range detected {
		if ch.Stack(st.Name) == nil && len(cands[st.Name].follow) > 0 {
			add(st.Name, false)
		}
	}
	slices.SortStableFunc(m.stacks, func(a, b *menuStack) int { return cmp.Compare(a.name, b.name) })
	return m, nil
}

type traefikInfo struct {
	services []string
	problem  string
}

func (m *menu) stackOf(name string) *menuStack {
	for _, s := range m.stacks {
		if s.name == name {
			return s
		}
	}
	return nil
}

func (s *menuStack) subs() []*subRow {
	if s.cand == nil {
		return nil
	}
	return s.cand.subs
}

// isDatabase : le service est une base de données.
func (m *menu) isDatabase(sc scope) bool {
	st := m.stackOf(sc.stack)
	return st != nil && slices.ContainsFunc(st.subs(), func(sr *subRow) bool { return sr.db && slices.Contains(sr.names, sc.service) })
}

func (s *menuStack) follows(sr *subRow) bool {
	return !slices.ContainsFunc(sr.names, func(n string) bool { return slices.Contains(s.ign, n) })
}

// known : le service existe encore dans la pile.
func (s *menuStack) known(name string) bool {
	if s.cand == nil {
		return true // pile introuvable : on ne sait pas
	}
	return slices.ContainsFunc(s.cand.st.Services, func(x *stacks.Service) bool { return x.Name == name })
}

// ── valeurs ──

// inherited : la valeur si rien n'est écrit pour sc, et d'où elle vient.
func (m *menu) inherited(vs values, sc scope, s *setting) ([]string, string) {
	up := []struct {
		sc   scope
		from string
	}{}
	if sc.service != "" {
		up = append(up, struct {
			sc   scope
			from string
		}{scope{stack: sc.stack}, "comme l'application"})
	}
	if sc.stack != "" {
		up = append(up, struct {
			sc   scope
			from string
		}{scope{}, "réglage commun"})
	}
	for _, u := range up {
		if v := vs[u.sc][s.key]; v != nil {
			if s.key == keyMode && v[0] == "auto" && m.isDatabase(sc) {
				return []string{"notify"}, "base de données : prévenir par défaut"
			}
			return v, u.from
		}
	}
	from := "par défaut"
	if sc.stack != "" && s.root {
		from = "réglage commun"
	}
	mode := "notify"
	if s.key == keyPlugins {
		mode = m.value(vs, sc, settingOf(keyMode))[0]
	}
	return s.defaultOf(mode), from
}

// value : la valeur qui s'applique.
func (m *menu) value(vs values, sc scope, s *setting) []string {
	if v := vs[sc][s.key]; v != nil {
		return v
	}
	v, _ := m.inherited(vs, sc, s)
	return v
}

// text : la valeur d'une cible en clair, et sa note (d'où elle vient, services qui diffèrent).
func (m *menu) text(vs values, t target, s *setting) (string, string) {
	scs := t.scopes()
	v := m.value(vs, scs[0], s)
	for _, sc := range scs[1:] {
		if !s.same(m.value(vs, sc, s), v) {
			return "différent", "selon le service"
		}
	}
	note := ""
	if vs[scs[0]][s.key] == nil {
		_, note = m.inherited(vs, scs[0], s)
		if s.none != "" && note == "par défaut" {
			note = ""
		}
	}
	if t.stack != "" && len(t.services) == 0 {
		if own := m.ownServices(vs, t.stack, s.key); len(own) > 0 {
			note = strings.TrimPrefix(note+" · sauf "+strings.Join(own, ", "), " · ")
		}
	}
	return s.show(v), note
}

// ownServices : les services de la pile qui ont leur propre valeur.
func (m *menu) ownServices(vs values, stack, key string) []string {
	var out []string
	for sc, kv := range vs {
		if sc.stack == stack && sc.service != "" && kv[key] != nil {
			out = append(out, sc.service)
		}
	}
	slices.Sort(out)
	return out
}

// set donne une valeur à une cible (nil : la retire du fichier). Revenir à la valeur du fichier, ou choisir celle qui
// s'appliquerait sans rien écrire, ne laisse aucun changement inutile.
func (m *menu) set(t target, s *setting, v []string) {
	for _, sc := range t.scopes() {
		if m.cur[sc] == nil {
			m.cur[sc] = map[string][]string{}
		}
		up, _ := m.inherited(m.cur, sc, s)
		switch {
		case v == nil:
			delete(m.cur[sc], s.key)
		case s.same(v, m.orig[sc][s.key]):
			m.cur[sc][s.key] = m.orig[sc][s.key]
		case s.same(v, up) && (m.orig[sc][s.key] == nil || s.root): // un mode déjà écrit reste écrit, changé sur place
			delete(m.cur[sc], s.key)
		default:
			m.cur[sc][s.key] = slices.Clone(v)
		}
		if s.key == keyURL { // l'adresse et ses codes vont ensemble
			switch {
			case m.cur[sc][keyURL] == nil:
				delete(m.cur[sc], keyCodes)
			case m.cur[sc][keyCodes] == nil:
				m.cur[sc][keyCodes] = []string{"200"}
				if v := m.orig[sc][keyCodes]; v != nil {
					m.cur[sc][keyCodes] = v
				}
			}
		}
	}
}

// blocked : pourquoi une valeur ne peut pas être choisie ("" : possible).
func (m *menu) blocked(t target, s *setting, v string) string {
	if s.key == keyPlugins && v == "auto" {
		if st := m.stackOf(t.stack); st != nil && st.noAPI != "" {
			return "Installation automatique impossible pour l'instant : l'API de Traefik ne répond pas (" + st.noAPI + "). Voir « Plugins Traefik » dans docs/DEPLOIEMENT.md."
		}
	}
	if st := m.stackOf(t.stack); s.key == keyMode && v == "auto" && len(t.services) == 0 && st != nil && st.cand != nil && onlyDatabases(st.cand) {
		return "L'installation automatique d'une base de données se choisit pour elle seule, dans « Services »."
	}
	return ""
}

// step : la valeur suivante (d = 1) ou précédente (d = -1), sans boucler ; wrap : en boucle (touche m).
func (m *menu) step(t target, s *setting, d int, wrap bool) {
	scs := t.scopes()
	cur := m.value(m.cur, scs[0], s)
	opts := s.choices(m.orig[scs[0]][s.key], cur)
	i := slices.IndexFunc(opts, func(o string) bool { return s.same([]string{o}, cur) })
	for range opts {
		i += d
		if wrap {
			i = (i + len(opts)) % len(opts)
		}
		if i < 0 || i >= len(opts) {
			return
		}
		if why := m.blocked(t, s, opts[i]); why != "" {
			m.msg = why
			continue
		}
		m.set(t, s, []string{opts[i]})
		return
	}
}

// ── écrans ──

func (m *menu) top() *screen { return m.screens[len(m.screens)-1] }

func (m *menu) hasTraefik(t target) bool {
	st := m.stackOf(t.stack)
	if st == nil || len(st.traefik) == 0 {
		return false
	}
	return len(t.services) == 0 || slices.ContainsFunc(t.services, func(n string) bool { return slices.Contains(st.traefik, n) })
}

func (m *menu) settingRow(t target, s *setting) menuRow {
	v, note := m.text(m.cur, t, s)
	if n := m.unsavedNote(t, s); n != unsaved {
		note = n
	}
	r := menuRow{pick: true, label: s.label, value: v, note: note, set: s, t: t, help: s.help}
	if s.kind == kindList {
		r.open = &screen{kind: screenList, t: t, set: s}
	}
	return r
}

// commonLabel : la ligne de l'accueil qui mène aux réglages de toutes les applications.
const commonLabel = "Réglages communs"

// unsaved : un changement qui n'est pas encore dans le fichier ; unsavedMark : le début de toute note qui en signale un.
const (
	unsavedMark = "●"
	unsaved     = unsavedMark + " non enregistré"
)

// unsavedNote : la valeur du fichier si c'est ce réglage qui change (courte, pour tenir sur la ligne : le bas de l'écran dit que rien
// n'est enregistré), sinon la marque.
func (m *menu) unsavedNote(t target, s *setting) string {
	for _, c := range m.changesOf(t) {
		if c.label == s.label {
			return unsavedMark + " avant : " + c.before
		}
	}
	return unsaved
}

// serviceChanged : un de ces services change, par ses réglages ou parce qu'il est suivi ou non.
func (m *menu) serviceChanged(st *menuStack, names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool {
		return len(m.changesOf(target{st.name, []string{n}})) > 0 || slices.Contains(st.ign, n) != slices.Contains(st.ignOrig, n)
	})
}

// pending : « 2 changements non enregistrés » ; "" sans changement.
func (m *menu) pending() string {
	n := m.changeCount()
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d %s", n, plural(n, "changement non enregistré", "changements non enregistrés"))
}

// anyMode : un mode de la cible, ou de ce qu'elle contient, est l'un de modes. key : keyMode ou keyPlugins.
func (m *menu) anyMode(t target, key string, modes ...string) bool {
	if t.stack == "" {
		return slices.ContainsFunc(m.stacks, func(st *menuStack) bool { return st.on && m.anyMode(target{stack: st.name}, key, modes...) })
	}
	if key == keyPlugins && !m.hasTraefik(t) {
		return false
	}
	scopes := t.scopes()
	if st := m.stackOf(t.stack); len(t.services) == 0 {
		for _, x := range st.serviceTargets() {
			for _, sc := range x.scopes() {
				if key == keyMode || slices.Contains(st.traefik, sc.service) {
					scopes = append(scopes, sc)
				}
			}
		}
	}
	return slices.ContainsFunc(scopes, func(sc scope) bool { return slices.Contains(modes, m.value(m.cur, sc, settingOf(key))[0]) })
}

// applies : le réglage a un effet dans la cible. Un délai n'en a aucun quand rien ne s'installe automatiquement : le montrer ferait
// croire qu'une version « Prévenir » finira par s'installer.
func (m *menu) applies(t target, s *setting) bool {
	auto := m.anyMode(t, keyMode, "auto") || (t.stack == "" && m.value(m.cur, scope{}, settingOf(keyTool))[0] == "auto")
	switch s.key {
	case keyDelay:
		return auto
	case keyHours:
		return auto || m.anyMode(t, keyPlugins, "auto")
	case keySecure, keyFast: // les contrôles d'un plugin les suivent, même pour prévenir
		return auto || m.anyMode(t, keyPlugins, "auto", "notify")
	}
	return true
}

// settingRows : les réglages d'une cible qui ont un effet, ou un changement pas encore enregistré, courants (adv faux) ou avancés.
func (m *menu) settingRows(t target, adv bool) []menuRow {
	var out []menuRow
	for _, s := range settingsList {
		if s.adv != adv || s.key == keyURL || s.key == keyCodes || !s.at(t.scopes()[0]) || (s.key == keyPlugins && !m.hasTraefik(t)) {
			continue
		}
		if r := m.settingRow(t, s); m.applies(t, s) || strings.HasPrefix(r.note, unsavedMark) {
			out = append(out, r)
		}
	}
	if !adv || t.stack == "" {
		return out
	}
	// adresse à tester : propre à chaque service, même dans un groupe
	names := t.services
	if len(names) == 0 {
		if subs := m.stackOf(t.stack).subs(); len(subs) == 1 {
			names = subs[0].names
		}
	}
	for _, n := range names {
		one := target{t.stack, []string{n}}
		for _, k := range []string{keyURL, keyCodes} {
			if k == keyCodes && m.cur[scope{t.stack, n}][keyURL] == nil {
				continue
			}
			r := m.settingRow(one, settingOf(k))
			if len(names) > 1 {
				r.label += " (" + n + ")"
			}
			out = append(out, r)
		}
	}
	return out
}

// showServices : la pile a des services à régler ou à écarter un par un.
func (m *menu) showServices(st *menuStack) bool {
	if len(st.subs()) > 1 || len(st.ign) > 0 || (st.cand != nil && onlyDatabases(st.cand)) {
		return true
	}
	for _, n := range st.services {
		for k := range m.orig[scope{st.name, n}] {
			if k != keyURL && k != keyCodes {
				return true
			}
		}
		if !st.known(n) {
			return true
		}
	}
	return false
}

func (m *menu) rows() []menuRow {
	sc := m.top()
	st := m.stackOf(sc.t.stack)
	gap := menuRow{}
	switch sc.kind {
	case screenHome:
		return m.homeRows()
	case screenTarget:
		out := m.settingRows(sc.t, false)
		if st != nil && len(sc.t.services) == 0 && m.showServices(st) {
			n := 0
			for _, sr := range st.subs() {
				if st.follows(sr) {
					n += len(sr.names)
				}
			}
			v := fmt.Sprintf("%d %s", n, plural(n, "suivi", "suivis"))
			note := ""
			for _, t := range st.serviceTargets() {
				if m.serviceChanged(st, t.services) {
					note = unsaved
				}
			}
			out = append(out, menuRow{pick: true, label: "Services", value: v, note: note, open: &screen{kind: screenServices, t: sc.t},
				help: "Choisir les services à suivre, ou donner à l'un d'eux ses propres réglages."})
		}
		n, note := 0, ""
		for _, r := range m.settingRows(sc.t, true) {
			if strings.HasPrefix(r.note, unsavedMark) {
				note = unsaved
			}
			if r.set != nil && m.cur[r.t.scopes()[0]][r.set.key] != nil {
				n++
			}
		}
		v := ""
		if n > 0 {
			v = fmt.Sprintf("%d %s", n, plural(n, "réglé", "réglés"))
		}
		out = append(out, menuRow{pick: true, label: "Réglages avancés", value: v, note: note, open: &screen{kind: screenAdvanced, t: sc.t},
			help: "Sécurité, notes de version, dépôt GitHub, adresse à tester : à changer seulement en cas de besoin."})
		if st != nil && len(sc.t.services) == 0 {
			out = append(out, gap, menuRow{pick: true, label: "Ne plus suivre " + st.name, act: func() { m.toggleStack(st) },
				help: "dockbump ne surveille plus cette application. Ses conteneurs ne sont pas touchés."})
		}
		return out
	case screenAdvanced:
		return m.settingRows(sc.t, true)
	case screenServices:
		return m.serviceRows(st)
	case screenAdd:
		var out []menuRow
		for _, s := range m.stacks {
			if !s.on && !s.orig {
				n := len(s.cand.follow)
				out = append(out, menuRow{pick: true, label: s.name, value: fmt.Sprintf("%d %s", n, plural(n, "service", "services")), stack: s,
					help: "Entrée : suivre cette application. Ses nouvelles versions vous seront annoncées."})
			}
		}
		if len(out) == 0 {
			out = append(out, menuRow{label: "Toutes les applications détectées sont déjà suivies."})
		}
		return out
	case screenList:
		v := m.value(m.cur, sc.t.scopes()[0], sc.set)
		var out []menuRow
		for i, x := range v {
			out = append(out, menuRow{pick: true, label: x, item: i, help: sc.set.help})
		}
		return append(out, menuRow{pick: true, label: "+ Ajouter", item: -1, help: sc.set.help})
	}
	return nil
}

func (m *menu) homeRows() []menuRow {
	root := target{}
	var common []string
	if s := settingOf(keyDelay); m.applies(root, s) {
		delay, _ := m.text(m.cur, root, s)
		common = append(common, "Délai "+delay)
	}
	help := "Ils valent pour toutes les applications. Chacune peut aussi avoir les siens."
	if s := settingOf(keyHours); m.applies(root, s) {
		hours, _ := m.text(m.cur, root, s)
		common = append(common, lowerFirst(hours))
	} else {
		help += " Le délai et les heures d'installation apparaissent dès qu'une application s'installe automatiquement."
	}
	mark := ""
	if len(m.changesOf(root)) > 0 {
		mark = unsaved
	}
	out := []menuRow{{pick: true, label: commonLabel, value: textutil.UpperFirst(strings.Join(common, " · ")), note: mark, open: &screen{kind: screenTarget},
		help: help}, {}}
	for _, st := range m.stacks {
		if !st.on && !st.orig {
			continue
		}
		t := target{stack: st.name}
		r := menuRow{pick: true, label: st.name, stack: st, open: &screen{kind: screenTarget, t: t}, set: settingOf(keyMode), t: t}
		if !st.on {
			r.value, r.note, r.open, r.set = "ne sera plus suivie", unsaved, nil, nil
			r.help = "x ou Entrée : suivre de nouveau cette application."
			out = append(out, r)
			continue
		}
		r.value, _ = m.text(m.cur, t, settingOf(keyMode))
		r.help = r.set.optionHelp(m.value(m.cur, scope{stack: st.name}, r.set))
		var notes []string
		switch {
		case !st.orig:
			notes = append(notes, "● nouvelle, non enregistrée")
		case len(m.stackChanges(st)) > 0:
			notes = append(notes, m.unsavedNote(t, settingOf(keyMode)))
		}
		for _, k := range []string{keyDelay, keyHours} {
			if v := m.cur[scope{stack: st.name}][k]; v != nil && m.applies(t, settingOf(k)) {
				notes = append(notes, settingOf(k).show(v))
			}
		}
		if m.hasTraefik(t) {
			v, _ := m.text(m.cur, t, settingOf(keyPlugins))
			notes = append(notes, "plugins : "+v)
		}
		if own := m.ownServices(m.cur, st.name, keyMode); len(own) > 0 {
			notes = append(notes, "sauf "+strings.Join(own, ", "))
		}
		if st.cand == nil {
			notes = append(notes, "introuvable sur le serveur")
		}
		r.note = strings.Join(notes, " · ")
		out = append(out, r)
	}
	return append(out, menuRow{}, menuRow{pick: true, label: "+ Suivre une autre application", open: &screen{kind: screenAdd},
		help: "Applications de ce serveur qui ne sont pas encore suivies."})
}

func (m *menu) serviceRows(st *menuStack) []menuRow {
	var out []menuRow
	for _, sr := range st.subs() {
		t := target{st.name, sr.names}
		r := menuRow{pick: true, label: "[x] " + strings.Join(sr.names, " + "), sub: sr, stack: st, t: t,
			open: &screen{kind: screenTarget, t: t}, help: "Entrée : modifier ses réglages. Espace : le suivre ou non."}
		r.value, _ = m.text(m.cur, t, settingOf(keyMode))
		keys := map[string]bool{}
		for _, sc := range t.scopes() {
			for k := range m.cur[sc] {
				keys[k] = m.applies(t, settingOf(k))
			}
		}
		maps.DeleteFunc(keys, func(_ string, counts bool) bool { return !counts })
		if own := len(keys); own > 0 {
			r.note = fmt.Sprintf("%d %s", own, plural(own, "réglage à part", "réglages à part"))
		}
		changed := m.serviceChanged(st, sr.names)
		if changed {
			r.note = strings.TrimSuffix(unsaved+" · "+r.note, " · ")
		}
		if len(sr.names) > 1 {
			r.note = strings.TrimPrefix(r.note+" · même image : mis à jour ensemble", " · ")
		}
		if !st.follows(sr) {
			r.label, r.value, r.note, r.open = "[ ]"+strings.TrimPrefix(r.label, "[x]"), "non suivi", map[bool]string{true: unsaved}[changed], nil
			r.help = "Espace : le suivre."
		}
		out = append(out, r)
	}
	for _, n := range append(slices.Clone(st.services), st.ignOrig...) {
		if !st.known(n) && (m.cur[scope{st.name, n}] != nil || slices.Contains(st.ign, n)) {
			out = append(out, menuRow{pick: true, label: "    " + n, value: "n'existe plus", note: "x : retirer ses réglages",
				act: func() { m.forget(st, n) }, help: "Ce service a des réglages, mais n'existe plus dans l'application."})
		}
	}
	if st.cand != nil {
		for _, ex := range st.cand.excludedRaw {
			out = append(out, menuRow{label: "    " + ex.name, note: "non suivi : " + shortReason(ex.reason)})
		}
	}
	return out
}

func (s *setting) optionHelp(v []string) string {
	if len(v) == 1 {
		for _, o := range s.opts {
			if o.val == v[0] && o.help != "" {
				return textutil.UpperFirst(o.help) + "."
			}
		}
	}
	return s.help
}

// ── actions ──

func (m *menu) toggleStack(st *menuStack) {
	st.on = !st.on
	if !st.on && !st.orig { // ajoutée puis retirée : rien ne reste
		for sc := range m.cur {
			if sc.stack == st.name {
				delete(m.cur, sc)
			}
		}
		st.ign = nil
	}
	if !st.on {
		m.screens = m.screens[:1]
	}
}

func (m *menu) toggleService(st *menuStack, sr *subRow) {
	if !st.follows(sr) {
		st.ign = slices.DeleteFunc(st.ign, func(n string) bool { return slices.Contains(sr.names, n) })
		for _, n := range sr.names { // ses réglages à part reviennent
			if o := m.orig[scope{st.name, n}]; o != nil {
				m.cur[scope{st.name, n}] = cloneValues(o)
			}
		}
		return
	}
	left := 0
	for _, x := range st.subs() {
		if x != sr && st.follows(x) {
			left++
		}
	}
	if left == 0 {
		m.msg = "C'est le dernier service suivi. Pour tout arrêter, choisissez « Ne plus suivre » dans l'écran précédent."
		return
	}
	for _, n := range sr.names { // dans l'ordre du fichier s'il y était déjà
		delete(m.cur, scope{st.name, n})
		st.ign = append(st.ign, n)
	}
	st.ign = inOrder(st.ign, st.ignOrig)
}

// inOrder : les noms de ref d'abord, dans leur ordre, puis les autres.
func inOrder(list, ref []string) []string {
	var out []string
	for _, n := range ref {
		if slices.Contains(list, n) {
			out = append(out, n)
		}
	}
	for _, n := range list {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func cloneValues(kv map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range kv {
		out[k] = v
	}
	return out
}

func (m *menu) forget(st *menuStack, name string) {
	delete(m.cur, scope{st.name, name})
	st.ign = slices.DeleteFunc(st.ign, func(n string) bool { return n == name })
}

func (m *menu) ask(s *setting, start string, apply func([]string)) {
	m.input = &menuInput{ask: s.ask, buf: start, apply: func(text string) error {
		v, err := s.parse(text)
		if err != nil {
			return err
		}
		apply(v)
		return nil
	}}
	if s.dialed() {
		m.input.dial = newDial(s.key == keyHours, start)
	}
}

// setItem change un élément d'une liste (i = -1 : l'ajoute ; v vide : le retire).
func (m *menu) setItem(t target, s *setting, i int, v string) {
	list := slices.Clone(m.value(m.cur, t.scopes()[0], s))
	switch {
	case v == "":
		list = slices.Delete(list, i, i+1)
	case i >= 0:
		list[i] = v
	case !slices.Contains(list, v):
		list = append(list, v)
	}
	if len(list) == 0 {
		list = nil
	}
	m.set(t, s, list)
}

// ── touches ──

const (
	keyUp, keyDown, keyLeft, keyRight = "\x1b[A", "\x1b[B", "\x1b[D", "\x1b[C"
	keyEsc, keyEnter, keyBack         = "\x1b", "\r", "\x7f"
)

var keyAlias = map[string]string{"\x1bOA": keyUp, "\x1bOB": keyDown, "\x1bOC": keyRight, "\x1bOD": keyLeft, "k": keyUp, "j": keyDown,
	"h": keyLeft, "l": keyRight, "\n": keyEnter, "\x08": keyBack, "\x1b[3~": "x", "X": "x", "S": "s", "Q": "q", "M": "m", "R": "r", "\x04": "\x03"}

// key applique une touche : keyDone pour enregistrer, keyQuit pour tout abandonner.
func (m *menu) key(k string) int {
	if m.input != nil {
		return m.inputKey(k)
	}
	if a, ok := keyAlias[k]; ok {
		k = a
	}
	if k == "\x03" {
		return keyQuit
	}
	if m.leaving {
		m.leaving, m.msg = false, ""
		switch k {
		case "o", "O", "y":
			return keyQuit
		case "s":
			return keyDone
		}
		return keyContinue
	}
	m.msg = ""
	sc := m.top()
	rows := m.rows()
	sc.cur = m.valid(rows, sc.cur, 1)
	switch k {
	case "s":
		if m.changeCount() == 0 {
			m.msg = "Aucun changement à enregistrer."
			return keyContinue
		}
		return keyDone
	case keyEsc, keyBack, "q":
		if len(m.screens) > 1 {
			m.screens = m.screens[:len(m.screens)-1]
			return keyContinue
		}
		if m.changeCount() > 0 {
			m.leaving = true
			m.msg = m.pending() + ". Quitter sans enregistrer ? o : oui · s : enregistrer · une autre touche : rester"
			return keyContinue
		}
		return keyQuit
	case keyUp:
		sc.cur = m.valid(rows, sc.cur-1, -1)
		return keyContinue
	case keyDown:
		sc.cur = m.valid(rows, sc.cur+1, 1)
		return keyContinue
	}
	if sc.cur >= len(rows) || !rows[sc.cur].pick {
		return keyContinue
	}
	r := rows[sc.cur]
	m.rowKey(sc, r, k)
	if r.set != nil && m.top() == sc && (sc.kind == screenTarget || sc.kind == screenAdvanced) { // des lignes ont pu apparaître au-dessus
		if i := slices.IndexFunc(m.rows(), func(x menuRow) bool { return x.set == r.set && x.label == r.label }); i >= 0 {
			sc.cur = i
		}
	}
	return keyContinue
}

// rowKey : une touche sur la ligne r.
func (m *menu) rowKey(sc *screen, r menuRow, k string) {
	switch {
	case r.act != nil:
		if k == keyEnter || k == "x" {
			r.act()
		}
	case sc.kind == screenList:
		switch {
		case k == "r":
			m.set(sc.t, sc.set, nil)
		case k == "x" && r.item >= 0:
			m.setItem(sc.t, sc.set, r.item, "")
		case k == keyEnter || k == keyRight:
			start := ""
			if r.item >= 0 {
				start = r.label
			}
			m.ask(sc.set, start, func(v []string) { m.setItem(sc.t, sc.set, r.item, v[0]) })
		}
	case sc.kind == screenAdd:
		if k == keyEnter || k == " " {
			m.toggleStack(r.stack)
			m.screens = m.screens[:1]
			for i, x := range m.rows() { // le curseur sur l'application ajoutée
				if x.stack == r.stack {
					m.top().cur = i
				}
			}
			m.msg = r.stack.name + " sera suivie. Mode : Prévenir. Touche m : changer de mode."
		}
	case sc.kind == screenHome && r.stack != nil && !r.stack.on:
		if k == "x" || k == keyEnter || k == " " {
			m.toggleStack(r.stack)
		}
	case sc.kind == screenHome && r.stack != nil && k == "x":
		m.toggleStack(r.stack)
	case r.sub != nil && (k == " " || k == "x"):
		m.toggleService(r.stack, r.sub)
	case (sc.kind == screenHome && r.stack != nil || r.sub != nil && r.open != nil) && k == "m":
		m.step(r.t, settingOf(keyMode), 1, true)
	case r.open != nil:
		switch k {
		case keyEnter, keyRight:
			m.screens = append(m.screens, r.open)
		case "r":
			if r.set != nil && sc.kind != screenHome {
				m.set(r.t, r.set, nil)
			}
		}
	case r.set != nil:
		m.settingKey(r, k)
	}
}

func (m *menu) settingKey(r menuRow, k string) {
	s := r.set
	free := len(s.opts) == 0 && s.kind != kindBool
	switch {
	case k == "r" && s.key == keyCodes:
		m.set(r.t, s, []string{"200"})
	case k == "r" || (k == "x" && s.key == keyURL):
		m.set(r.t, s, nil)
	case (k == keyRight || k == keyLeft || k == " ") && !free:
		m.step(r.t, s, map[bool]int{true: -1, false: 1}[k == keyLeft], k == " ")
	case k == keyEnter && s.ask != "", k == keyRight && free:
		start := ""
		if v := m.cur[r.t.scopes()[0]][s.key]; free && v != nil {
			start = strings.Join(v, ", ")
		} else if v := m.value(m.cur, r.t.scopes()[0], s); s.dialed() && len(v) == 1 { // le réglage part de la valeur en place
			start = v[0]
		}
		m.ask(s, start, func(v []string) { m.set(r.t, s, v) })
	case k == keyEnter:
		m.step(r.t, s, 1, true)
	}
}

// valid : la ligne sélectionnable la plus proche de i dans le sens d, sinon dans l'autre.
func (m *menu) valid(rows []menuRow, i, d int) int {
	i = min(max(i, 0), len(rows)-1)
	for _, dir := range []int{d, -d} {
		for j := i; j >= 0 && j < len(rows); j += dir {
			if rows[j].pick {
				return j
			}
		}
	}
	return max(i, 0)
}

func (m *menu) inputKey(k string) int {
	in := m.input
	switch {
	case k == "\x03":
		return keyQuit
	case k == keyEsc:
		m.input = nil
		return keyContinue
	case in.dial != nil && (k == "\r" || k == "\n"):
		in.buf = in.dial.text()
	case in.dial != nil:
		in.dial.key(k)
		in.err = ""
		return keyContinue
	}
	switch k {
	case "\r", "\n":
		if err := in.apply(in.buf); err != nil {
			in.err = err.Error()
			return keyContinue
		}
		m.input = nil
	case keyBack, "\x08":
		_, n := utf8.DecodeLastRuneInString(in.buf)
		in.buf, in.err = in.buf[:len(in.buf)-n], ""
	case "\x15": // Ctrl-U
		in.buf, in.err = "", ""
	default:
		if r, n := utf8.DecodeRuneInString(k); n == len(k) && r >= 0x20 && r != utf8.RuneError && len(in.buf) < 500 {
			in.buf, in.err = in.buf+k, ""
		}
	}
	return keyContinue
}
