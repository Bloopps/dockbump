package updater

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Instantané de la page, les applications : une pile Compose suivie donne une ligne (nature, versions, phrase) et une fiche.
// La ligne dit le plus pressant ; la fiche dit le reste, sans le répéter.

// pageApp : une application en cours de composition.
type pageApp struct {
	name    string
	svcs    []*pageSvc
	units   []*unit // services (réunis quand ils disent la même chose), puis plugins
	stopped int     // services arrêtés
	out     page.App
	tool    bool // dockbump lui-même (aucun service)
	todo    bool // une action attend le propriétaire
}

// apps range les services évalués par application, dans l'ordre d'arrivée.
func (c *composer) apps(evals []*Eval) []*pageApp {
	var apps []*pageApp
	index := map[string]*pageApp{}
	facts := map[*pageApp][]*pageSvc{}
	for _, e := range evals {
		s := c.u.pageFacts(e)
		if s == nil {
			continue
		}
		a := index[appName(e)]
		if a == nil {
			a = &pageApp{name: appName(e)}
			index[a.name] = a
			apps = append(apps, a)
		}
		if s.stopped() {
			a.stopped++
			continue
		}
		facts[a] = append(facts[a], s)
	}
	c.common = commonMode(facts)
	for _, a := range apps {
		a.svcs = facts[a]
		for _, s := range a.svcs {
			a.units = append(a.units, c.service(s))
		}
		a.units = merge(a.units)
		for _, s := range a.svcs {
			a.units = append(a.units, c.plugins(s)...)
		}
		c.compose(a)
	}
	return apps
}

// commonMode : le réglage (mode, délai) le plus courant parmi les services suivis.
func commonMode(facts map[*pageApp][]*pageSvc) modeKey {
	count := map[modeKey]int{}
	for _, svcs := range facts {
		for _, s := range svcs {
			count[modeKeyOf(s.e.Svc)]++
		}
	}
	var best modeKey
	for k, n := range count {
		if m := count[best]; n > m || (n == m && (k.mode < best.mode || (k.mode == best.mode && k.cooldown < best.cooldown))) {
			best = k
		}
	}
	return best
}

// merge réunit les services qui disent exactement la même chose (« app, worker ») : une phrase, une fiche.
func merge(units []*unit) []*unit {
	var out []*unit
	byKey := map[string]*unit{}
	for _, n := range units {
		if !n.loud() {
			out = append(out, n)
			continue
		}
		data, _ := json.Marshal([]any{n.kind, n.ver, n.say, n.rows, n.acts, n.stamp, n.moveKey()})
		if first := byKey[string(data)]; first != nil {
			first.svcs = append(first.svcs, n.svcs...)
			first.name += ", " + n.name
			continue
		}
		byKey[string(data)] = n
		out = append(out, n)
	}
	for _, n := range out {
		for i := range n.rows {
			if r := &n.rows[i]; len(n.svcs) > 1 && r.Label == "Image" {
				r.Label = "Images"
				r.Parts = frag(text(strings.Replace(r.Parts[0].T, "privée", "privées", 1)))
			}
		}
	}
	return out
}

// main : le service qui porte le nom de l'application, ou son seul service (nil : aucun).
func (a *pageApp) main() *unit {
	for _, n := range a.units {
		if n.plug == nil && (len(n.svcs) == len(a.svcs) || n.name == a.name) {
			return n
		}
	}
	return nil
}

// compose écrit la ligne et la fiche d'une application.
func (c *composer) compose(a *pageApp) {
	var loud, shown, quiet []*unit // qui parle sur la ligne ; qui a sa place dans la fiche ; qui n'a rien à dire
	for _, n := range a.units {
		if n.move != nil {
			n.swap = c.swapOf(n)
		}
		if n.image != nil {
			n.acts = append(c.installActs(n.svcs, n.image), n.acts...)
		}
		switch {
		case n.loud():
			loud, shown = append(loud, n), append(shown, n)
		case detailed(n):
			shown = append(shown, n)
		default:
			quiet = append(quiet, n)
		}
		a.todo = a.todo || n.todo
	}
	sort.SliceStable(shown, func(i, j int) bool { return page.Rank[shown[i].kind] < page.Rank[shown[j].kind] })
	sort.SliceStable(loud, func(i, j int) bool { return loud[i].rank() < loud[j].rank() })
	out := &a.out
	out.Name, out.Kind = a.name, page.KindOK
	if len(loud) > 0 {
		out.Kind = loud[0].kindOf()
	}
	main := a.main()
	out.Ver = a.version(main, loud)
	out.Say, out.Halt = a.sentence(main, loud, false), a.sentence(main, loud, true)
	if same(out.Say, out.Halt) {
		out.Halt = nil
	}
	out.Sig = a.sig(loud)
	out.Sheet = c.sheet(a, main, shown, quiet)
	if t := onlyTag(out); t != "" { // rien d'autre à dire : le tag se lit sur la ligne, sans fiche à ouvrir
		out.Tag, out.Sheet = t, nil
	}
}

// onlyTag : le tag d'une application à jour dont la fiche ne dirait rien de plus ("" : elle en dit plus).
func onlyTag(a *page.App) string {
	sh := a.Sheet
	if a.Kind != page.KindOK || len(a.Say) > 0 || sh == nil || len(sh.Rows) != 1 || len(sh.Items)+len(sh.Rest)+len(sh.Acts) > 0 {
		return ""
	}
	if r := sh.Rows[0]; r.Label == tagLabel && len(r.Parts) == 1 {
		return r.Parts[0].T
	}
	return ""
}

func (n *unit) moveKey() string {
	if n.move == nil {
		return ""
	}
	return n.move.from + " " + n.move.to
}

// detailed : sans rien dire sur la ligne, l'unité a une fiche qui dit plus que son étiquette.
func detailed(n *unit) bool {
	return len(n.acts) > 0 || slices.ContainsFunc(n.rows, func(r page.Row) bool { return r.Label != tagLabel && r.Label != "Mode" })
}

func same(x, y [][]page.Part) bool {
	a, _ := json.Marshal(x)
	b, _ := json.Marshal(y)
	return string(a) == string(b)
}

// version : la colonne des versions : celle de ce que la ligne annonce, jamais celle d'un service quand la phrase parle d'un
// autre.
func (a *pageApp) version(main *unit, loud []*unit) page.Ver {
	switch {
	case len(loud) > 0 && loud[0] == main:
		return main.ver
	case len(loud) > 0 && loud[0].rank() < page.Rank[page.KindPart]:
		return page.Ver{}
	case main != nil:
		return page.Ver{Cur: main.ver.Cur}
	case len(a.svcs) > 0:
		return page.Ver{Cur: a.svcs[0].cur}
	}
	return page.Ver{}
}

// ── la phrase de la ligne ───────────────────────────────────────────────────

// phrase : ce que l'unité dit, selon que l'outil tourne ou non.
func (n *unit) phrase(stopped bool) [][]page.Part {
	if stopped && n.halt != nil {
		return n.halt
	}
	return n.say
}

// sentence : ce que la ligne dit de l'application. stopped : l'outil ne tourne plus.
func (a *pageApp) sentence(main *unit, loud []*unit, stopped bool) [][]page.Part {
	if len(loud) == 0 {
		return nil
	}
	lead := loud[0]
	var with []*unit // les unités aussi pressantes que la première
	for _, n := range loud {
		if n.rank() == lead.rank() || (lead.kindOf() == page.KindGrave && n.kindOf() == page.KindSec) {
			with = append(with, n)
		}
	}
	if len(a.units) == 1 || (len(loud) == 1 && lead == main) {
		return lead.phrase(stopped)
	}
	switch lead.kindOf() {
	case page.KindFail:
		return named(lead, stopped)
	case page.KindIssue:
		total := 0
		for _, n := range with {
			if n.many < 0 {
				return say(frag(amber(fmt.Sprintf("Plus de %d issues", maxIssuesPage)), text(" depuis l'installation d'un plugin")))
			}
			total += n.many
		}
		where := " depuis l'installation d'un plugin"
		if len(with) > 1 {
			where = fmt.Sprintf(" depuis l'installation de %d plugins", len(with))
		}
		return say(frag(amber(some(total, "issue", "issues")), text(where)))
	case page.KindGrave, page.KindSec:
		return securitySentence(with, loud, stopped)
	case page.KindNew, page.KindAuto:
		return newsSentence(main, loud, stopped)
	case page.KindPart:
		if n := len(with); n > 1 && !allSay(with) {
			return say(frag(text(fmt.Sprintf("Suivi incomplet pour %d services", serviceCount(with)))))
		} else if n > 1 {
			return lead.phrase(stopped)
		}
		return named(lead, stopped)
	case page.KindOK:
		if lead.done != 0 {
			last := lead
			for _, n := range with {
				if n.done > last.done {
					last = n
				}
			}
			return last.say
		}
		return lead.say
	}
	return named(lead, stopped)
}

func allSay(units []*unit) bool {
	return !slices.ContainsFunc(units, func(n *unit) bool { return !same(n.say, units[0].say) })
}

func serviceCount(units []*unit) int {
	t := 0
	for _, n := range units {
		t += max(1, len(n.svcs))
	}
	return t
}

// named : la phrase d'un seul service parmi d'autres, avec son nom.
func named(n *unit, stopped bool) [][]page.Part {
	list := n.phrase(stopped)
	if n.plug != nil || len(list) == 0 || len(list[0]) == 0 {
		return list
	}
	head := slices.Clone(list[0])
	switch {
	case n.kind == page.KindFail && len(head) > 1: // « Échec : 1.1.0 ne repart pas »
		head[1].T = " : " + n.name + " " + strings.TrimPrefix(head[1].T, " : ")
	default:
		head[0].T = n.name + " : " + lowerFirst(head[0].T)
	}
	return append([][]page.Part{head}, list[1:]...)
}

func upperFirst(s string) string {
	for _, r := range s {
		return strings.ToUpper(string(r)) + s[len(string(r)):]
	}
	return s
}

func lowerFirst(s string) string {
	for _, r := range s {
		return strings.ToLower(string(r)) + s[len(string(r)):]
	}
	return s
}

// securitySentence : les failles de l'application réunies : ce qui se corrige d'abord, sinon ce qui attend un correctif.
func securitySentence(with, loud []*unit, stopped bool) [][]page.Part {
	var fix, open []*unit
	var fixed, waiting []Vuln
	for _, n := range with {
		if n.fixes() {
			fix = append(fix, n)
			fixed = append(fixed, vulnsWithout(n.flaws, fixed)...)
			continue
		}
		open = append(open, n)
		waiting = append(waiting, vulnsWithout(n.flaws, waiting)...)
	}
	if len(fix) == 0 {
		if len(open) == 1 {
			return named(open[0], stopped)
		}
		return say(flawWords(waiting), frag(text("pas encore de correctif")))
	}
	what := frag(byNotes)
	if len(fixed) > 0 {
		what = append(frag(text("Corrige ")), flawWords(fixed)...)
	}
	return say(what, fixHow(fix, loud, stopped))
}

// fixHow : quand ces correctifs seront installés : le premier que l'outil installera, sinon ce qu'il y a à faire.
func fixHow(fix, loud []*unit, stopped bool) []page.Part {
	first := fix[0]
	for _, n := range fix {
		if n.block { // le correctif lui-même est bloqué
			return blockedWords(fix)
		}
		if n.inst.auto && (!first.inst.auto || n.inst.at < first.inst.at) {
			first = n
		}
	}
	switch {
	case stopped && first.inst.auto:
		return frag(haltedToo)
	case slices.ContainsFunc(loud, func(n *unit) bool { return n.block }):
		return blockedWords(loud)
	}
	return first.how()
}

// blockedWords : « 1 issue bloque un plugin », « 2 plugins bloqués ».
func blockedWords(units []*unit) []page.Part {
	n, issues := 0, 0
	for _, x := range units {
		if x.block {
			n++
			if x.plug.Check != nil {
				issues += len(x.plug.Check.issues)
			}
		}
	}
	switch {
	case n == 1 && issues > 0:
		return frag(amber(some(issues, "issue bloque", "issues bloquent") + " un plugin"))
	case n == 1:
		return frag(amber("1 plugin bloqué"))
	}
	return frag(amber(some(n, "plugin bloqué", "plugins bloqués")))
}

// newsSentence : les nouvelles versions de l'application.
func newsSentence(main *unit, loud []*unit, stopped bool) [][]page.Part {
	var svcs, plugs []*unit
	for _, n := range loud {
		switch k := n.kindOf(); {
		case k != page.KindNew && k != page.KindAuto:
		case n.plug != nil:
			plugs = append(plugs, n)
		default:
			svcs = append(svcs, n)
		}
	}
	var out [][]page.Part
	switch count := serviceCount(svcs); {
	case count == 0:
	case len(svcs) == 1 && svcs[0] == main:
		out = svcs[0].phrase(stopped)
	case count == 1:
		out = named(svcs[0], stopped)
	default:
		out = append(say(frag(text(some(count, "service", "services")))), severalHow(svcs, stopped))
	}
	if len(plugs) == 0 {
		return out
	}
	look := 0
	for _, n := range plugs {
		if !n.inst.auto {
			look++
		}
	}
	out = append(out[:min(len(out), 1):min(len(out), 1)], frag(text(some(len(plugs), "plugin en retard", "plugins en retard"))))
	if len(out) > 1 {
		return out
	}
	switch {
	case look == 0 && stopped:
		return append(out, frag(haltedToo))
	case look == 0:
		first := plugs[0]
		for _, n := range plugs {
			if n.inst.at != 0 && (first.inst.at == 0 || n.inst.at < first.inst.at) {
				first = n
			}
		}
		return append(out, frag(text(plural(len(plugs), "s'installe ", "le premier s'installe ")), first.inst.when()))
	case len(plugs) == 1 && plugs[0].block:
		return append(out, blockedWords(plugs))
	case len(plugs) == 1:
		return append(out, frag(text("à changer dans "+plugs[0].plug.file)))
	case look < len(plugs):
		return append(out, frag(text(fmt.Sprintf("%d à regarder", look))))
	}
	return out
}

// severalHow : quand plusieurs services seront mis à jour : le premier que l'outil installera, sinon depuis quand ils
// peuvent l'être.
func severalHow(svcs []*unit, stopped bool) []page.Part {
	var first *unit
	together := true
	for _, n := range svcs {
		if n.inst.auto && (first == nil || n.inst.at < first.inst.at) {
			first = n
		}
		together = together && *n.inst == *svcs[0].inst
	}
	switch {
	case first != nil && stopped:
		return frag(haltedToo)
	case first != nil && together:
		return frag(text("s'installent "), first.inst.when())
	case first != nil:
		return frag(text("le premier s'installe "), first.inst.when())
	}
	oldest := svcs[0]
	for _, n := range svcs {
		if n.inst.byHand == "" && (oldest.inst.byHand != "" || n.seen < oldest.seen) {
			oldest = n
		}
	}
	if oldest.inst.byHand != "" {
		return frag(text("tags à changer"))
	}
	return frag(text("disponible depuis "), livePart(page.PartSince, oldest.seen))
}

// sig : la signature de ce que la ligne annonce, sans rien qui dépende de l'heure du passage : la page la compare à la
// visite précédente pour marquer ce qui est nouveau. Une application qui n'a rien à dire a toujours la même.
func (a *pageApp) sig(loud []*unit) string {
	parts := []string{a.out.Kind}
	for _, n := range loud {
		if n.kindOf() == page.KindAuto || n.kindOf() == page.KindNew { // l'arrivée de la version, pas son échéance
			parts[0] = page.KindNew
		}
		parts = append(parts, strings.Join(append([]string{n.name}, n.stamp...), ","))
	}
	if len(loud) == 0 {
		return page.KindOK
	}
	return textutil.Truncate(strings.Join(parts, "|"), 600)
}

// ── la fiche ────────────────────────────────────────────────────────────────

func (c *composer) sheet(a *pageApp, main *unit, shown, quiet []*unit) *page.Sheet {
	sh := &page.Sheet{Plain: a.out.Kind == page.KindOK}
	shared := a.sharedTag()
	flat := len(shown) == 1 && (shown[0] == main || len(a.units) == 1)
	var alone *unit
	switch {
	case flat:
		alone = shown[0]
	case len(shown) == 0 && len(a.units) == 1:
		alone, quiet = quiet[0], nil
	}
	if alone != nil {
		sh.Rows, sh.Acts, sh.Swap = alone.rows, alone.acts, alone.swap
		if len(alone.svcs) > 1 {
			if a.out.Kind == page.KindOK {
				quiet = append(quiet, alone)
			} else {
				sh.Rows = append(sh.Rows, page.Row{Label: "Services", Parts: frag(text(alone.name))})
			}
		}
	} else {
		c.items(a, sh, shown, shared)
		if shared != "" && len(a.svcs) > 1 {
			sh.Rows = append(sh.Rows, page.Row{Label: tagLabel, Parts: frag(tagPart(shared))})
		}
	}
	if len(a.svcs) == 1 && alone == nil {
		shared = "" // un seul service parmi des plugins : son étiquette se lit à côté de lui
	}
	for _, n := range quiet {
		for _, s := range n.svcs {
			row := page.Svc{Name: s.short, Ver: s.cur}
			if s.tag != shared {
				row.Tag = s.tag
			}
			sh.Rest = append(sh.Rest, row)
		}
		if n.plug != nil {
			sh.Rest = append(sh.Rest, page.Svc{Name: n.name, Ver: n.ver.Cur})
		}
		for _, r := range n.rows {
			if r.Label == "Mode" && alone == nil {
				sh.Rows = append(sh.Rows, page.Row{Label: "Mode", Parts: frag(text(n.name + " : " + r.Parts[0].T))})
			}
		}
	}
	sort.SliceStable(sh.Rest, func(i, j int) bool { return sh.Rest[i].Name < sh.Rest[j].Name })
	if h := c.history(a, shown); len(h) > 0 {
		sh.Rows = append(sh.Rows, page.Row{Label: "Historique", Hist: h})
	}
	if sh.Swap == nil && len(sh.Acts)+len(sh.Items)+len(sh.Rows)+len(sh.Rest) == 0 {
		return nil
	}
	return sh
}

// items : une entrée par service ou plugin qui a quelque chose à dire. Quand plusieurs services attendent une image, les
// installer (ou pas) se dit une fois, pour toute l'application.
func (c *composer) items(a *pageApp, sh *page.Sheet, shown []*unit, shared string) {
	var waiting []*unit
	for _, n := range shown {
		if n.image != nil && n.kind != page.KindFail {
			waiting = append(waiting, n)
		}
	}
	together := len(waiting) > 1
	if together {
		var svcs []*pageSvc
		all := install{auto: true}
		for _, n := range waiting {
			svcs = append(svcs, n.svcs...)
			all.auto = all.auto && n.image.auto && !n.image.now // « sans attendre » : aucun n'est prêt
		}
		sh.Acts = c.installActs(svcs, &all)
	}
	for _, n := range shown {
		it := page.Item{Name: n.name, Kind: n.kind, Ver: n.ver, Acts: n.acts, Swap: n.swap}
		if together && slices.Contains(waiting, n) {
			it.Acts = n.acts[2:]
		}
		for _, r := range n.rows {
			if r.Label == tagLabel && shared != "" && len(r.Parts) == 1 && len(a.svcs) > 1 {
				continue // dite une fois pour l'application
			}
			it.Rows = append(it.Rows, r)
		}
		if len(shown) > 1 { // la ligne de l'application ne dit pas tout de chacun
			it.Say, it.Halt = n.say, n.halt
			if len(it.Say) == 0 {
				it.Say, it.Halt = n.line, n.idle
			}
			if len(it.Acts) == 0 {
				it.Acts = nil
			}
		}
		sh.Items = append(sh.Items, it)
	}
}

// sharedTag : l'étiquette commune à tous les services suivis de l'application ("" : elles diffèrent ou sont inconnues).
func (a *pageApp) sharedTag() string {
	tag := ""
	for _, s := range a.svcs {
		if s.tag == "" || (tag != "" && s.tag != tag) {
			return ""
		}
		tag = s.tag
	}
	return tag
}

// history : au plus trois événements du journal, les plus récents d'abord. Rien quand le seul événement est déjà ce que dit
// la ligne.
func (c *composer) history(a *pageApp, shown []*unit) []page.Hist {
	u := c.u
	several := len(a.svcs) > 1
	var out []page.Hist
	add := func(at int64, t string) {
		if t != "" {
			out = append(out, page.Hist{At: at, Text: textutil.CleanText(t, 200)})
		}
	}
	for _, s := range a.svcs {
		for _, en := range slices.Backward(u.state.JournalOf(s.full)) {
			from, to := versionIn(en.From, en.FromDigest), versionIn(en.To, en.ToDigest)
			what := orDefault(stripV(to), "nouvelle image")
			var t string
			switch en.Type {
			case state.JournalDone:
				t = what
				if from != "" && from != to {
					t = stripV(from) + " → " + what
				}
			case state.JournalFailed:
				t = what + " ne repart pas"
				if en.Intact {
					t = what + " non installée"
				}
			case state.JournalBack:
				t = "retour à " + orDefault(stripV(to), "la version d'avant")
				if en.Failed {
					t += " impossible"
				}
			case state.JournalOutside:
				t = en.Text
			}
			if several && t != "" {
				t = s.short + " : " + t
			}
			add(en.At, t)
		}
	}
	short := map[string]string{}
	for _, n := range a.units {
		if n.plug != nil {
			short[n.plug.svc.full+"\x00"+n.plug.Name] = n.name
		}
	}
	for _, ev := range slices.Backward(u.state.PluginJournal) {
		if !slices.ContainsFunc(a.svcs, func(s *pageSvc) bool { return s.full == ev.Name }) {
			continue
		}
		from, to := stripV(ev.From), stripV(ev.To)
		t := orDefault(short[ev.Name+"\x00"+ev.Plugin], ev.Plugin) + " : "
		switch {
		case ev.Type == state.JournalDone:
			t += from + " → " + to
		case ev.Type == state.JournalFailed && ev.Restored:
			t += to + " non installé"
		case ev.Type == state.JournalFailed:
			t += to + " non installé, retour impossible"
		case ev.Failed:
			t += "retour à " + to + " impossible"
		default:
			t += "retour à " + to
		}
		add(ev.At, t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	if len(out) == 1 {
		for _, n := range shown {
			if n.done == out[0].At || n.kind == page.KindFail || (n.plug != nil && n.plug.last != nil && n.plug.last.At == out[0].At) {
				return nil
			}
		}
	}
	return out[:min(len(out), 3)]
}

// ── failles et liens ────────────────────────────────────────────────────────

// releaseLink : le lien de la release d'une version, dans les notes lues pour le service ("" : introuvable).
func (u *Updater) releaseLink(e *Eval, version string) string {
	want, ok := textutil.ParseReleaseVersion(version)
	if !ok || !e.Svc.ReleaseNotes {
		return ""
	}
	for _, repo := range e.notesRepos() {
		if l := u.repoRelease(repo, want); l != "" {
			return l
		}
	}
	return ""
}

func (u *Updater) repoRelease(repo string, want textutil.Version) string {
	for _, r := range u.cachedReleases(repo) {
		if v, ok := textutil.ParseReleaseVersion(r.Tag); ok && !r.Draft && v.Compare(want) == 0 {
			return page.ReleaseURL(repo, r.Tag)
		}
	}
	return ""
}

// sevOf : gravité d'une faille pour la page.
func sevOf(sev string) string {
	switch sev {
	case page.SevCritical, page.SevHigh, page.SevMedium, page.SevLow:
		return sev
	}
	return page.SevUnknown
}

var sevOrder = []string{page.SevCritical, page.SevHigh, page.SevMedium, page.SevLow, page.SevUnknown}

// depName : le paquet d'un avis global, sous une forme courte (« github.com/go-jose/go-jose/v4 » : « go-jose »).
func depName(pkg string) string {
	pkg = strings.TrimRight(strings.TrimSpace(pkg), "/")
	parts := strings.Split(pkg, "/")
	for len(parts) > 1 && len(parts[len(parts)-1]) > 1 && parts[len(parts)-1][0] == 'v' && strings.Trim(parts[len(parts)-1][1:], "0123456789") == "" {
		parts = parts[:len(parts)-1]
	}
	return textutil.CleanText(parts[len(parts)-1], 60)
}

// groupVulns range des failles par version qui les corrige, de la plus ancienne à la plus récente ; celles dont la
// version est inconnue à la fin. projects : dépôts du projet (pour ne signaler « dépendance » que les autres paquets).
func (u *Updater) groupVulns(vulns []Vuln, projects []string) *page.Vulns {
	if len(vulns) == 0 {
		return nil
	}
	byVersion := map[string][]Vuln{}
	var versions []string
	for _, v := range vulns {
		k := vulnFixVersion(v)
		if _, ok := textutil.ParseReleaseVersion(k); !ok {
			k = ""
		}
		if _, ok := byVersion[k]; !ok {
			versions = append(versions, k)
		}
		byVersion[k] = append(byVersion[k], v)
	}
	sort.SliceStable(versions, func(i, j int) bool {
		a, aok := textutil.ParseReleaseVersion(versions[i])
		b, bok := textutil.ParseReleaseVersion(versions[j])
		if aok && bok {
			return a.Compare(b) < 0
		}
		return aok && !bok
	})
	out := &page.Vulns{}
	for _, ver := range versions {
		g := page.VGroup{Version: textutil.CleanText(ver, 40)}
		list := byVersion[ver]
		want, _ := textutil.ParseReleaseVersion(ver)
		for _, v := range list {
			if v.FixedURL != "" && page.ValidReleaseURL(v.FixedURL) && stripV(v.FixedTag) == ver {
				g.Notes = v.FixedURL
			}
		}
		for _, v := range list {
			if g.Notes == "" && ver != "" && v.Source == VulnRepo && v.Repo != "" {
				g.Notes = u.repoRelease(v.Repo, want)
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			return slices.Index(sevOrder, sevOf(list[i].Sev)) < slices.Index(sevOrder, sevOf(list[j].Sev))
		})
		for _, v := range list {
			if v.Source == VulnNotes {
				if id := orDefault(v.ID, v.CVE); id != "" {
					g.Cited = append(g.Cited, id)
				}
				continue
			}
			g.Items = append(g.Items, vulnItem(v, projects))
		}
		out.Groups = append(out.Groups, g)
	}
	return out
}

func vulnItem(v Vuln, projects []string) page.VItem {
	item := page.VItem{Sev: sevOf(v.Sev), Title: textutil.CleanText(v.Summary, 200), GHSA: v.ID, CVE: v.CVE}
	repo := ""
	if v.Source == VulnRepo {
		repo = v.Repo
	}
	item.URL = page.AdvisoryURL(repo, v.ID)
	if item.CVE != "" {
		if item.CVEURL = page.CVEURL(item.CVE); item.CVEURL == "" {
			item.CVE = ""
		}
	}
	if v.Source == VulnGlobal && v.Pkg != "" {
		name := depName(v.Pkg)
		own := slices.ContainsFunc(projects, func(p string) bool {
			_, last, _ := strings.Cut(p, "/")
			return strings.EqualFold(last, name)
		})
		if !own {
			item.Dep = name
		}
	}
	return item
}
