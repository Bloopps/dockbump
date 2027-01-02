package updater

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Instantané de la page, l'ensemble : la réponse en tête, les installations prévues, ce qui n'est pas suivi, les réglages.

// headline : la réponse en tête de page. Tant que des failles n'ont encore jamais été lues, rien ne permet de dire « tout est à jour » :
// une ligne le dit, et elle devient le titre quand il n'y a rien à faire.
func (c *composer) headline(apps []*pageApp) page.Verdict {
	v, n := verdict(apps), 0
	for _, a := range apps {
		if c.u.unread(a) {
			n++
		}
	}
	if n == 0 {
		return v
	}
	const title = "Première vérification en cours"
	what := "ailles pas encore lues pour " + some(n, "application", "applications")
	if v.Tone != page.ToneGreen {
		if len(v.Parts) > 0 {
			v.Parts = append(v.Parts, page.Part{K: page.PartBreak})
		}
		v.Parts = append(v.Parts, text(title+" : f"+what))
		return v
	}
	v = page.Verdict{Tone: page.ToneBlue, Icon: page.IconClock, Title: title, Parts: frag(text("F" + what))}
	if c.next != 0 {
		v.Parts = append(v.Parts, text(", suite "), livePart(page.PartClock, c.next))
	}
	return v
}

// unread : une partie des failles ou des notes de version de l'application n'a encore jamais été lue, parce que son tour n'est pas venu.
// Un service dont les failles ne peuvent pas être suivies n'attend rien : sa ligne le dit déjà.
func (u *Updater) unread(a *pageApp) bool {
	q := u.quota()
	waiting := func(flaws, notes []string) bool {
		return slices.ContainsFunc(flaws, func(r string) bool { return waits(q, u.state.Advisories, r, kindFlaws) }) ||
			slices.ContainsFunc(notes, func(r string) bool { return waits(q, u.state.Releases, r, kindReleases) })
	}
	return slices.ContainsFunc(a.svcs, func(s *pageSvc) bool {
		if !isActive(s.e) || s.gap == gapVersion || s.gap == gapShort {
			return false
		}
		var notes []string
		if s.e.Svc.ReleaseNotes {
			notes = s.e.notesRepos()
		}
		return slices.Contains(q.hunted, s.e.Svc.Name) || waiting(s.e.advisoryRepos(), notes)
	}) || slices.ContainsFunc(a.units, func(n *unit) bool {
		return n.plug != nil && n.plug.Repo != "" && waiting([]string{n.plug.Repo}, []string{n.plug.Repo})
	})
}

// verdict répond à « y a-t-il quelque chose à faire ? » : le plus pressant d'abord, une phrase et au plus un complément.
func verdict(apps []*pageApp) page.Verdict {
	pick := func(f func(*pageApp) bool) []*pageApp {
		var out []*pageApp
		for _, a := range apps {
			if f(a) {
				out = append(out, a)
			}
		}
		return out
	}
	has := func(f func(*unit) bool) func(*pageApp) bool {
		return func(a *pageApp) bool { return slices.ContainsFunc(a.units, f) }
	}
	kind := func(k ...string) func(*pageApp) bool {
		return func(a *pageApp) bool { return slices.Contains(k, a.out.Kind) }
	}
	count := func(f func(*unit) int) int {
		n := 0
		for _, a := range apps {
			for _, x := range a.units {
				n += f(x)
			}
		}
		return n
	}
	fail := pick(kind(page.KindFail))
	todo := pick(func(a *pageApp) bool { return a.todo && a.out.Kind != page.KindFail })
	watched := pick(has(func(n *unit) bool { return n.many != 0 }))
	secFix := func(n *unit) bool { return n.todo && n.fixes() }
	secTodo := pick(func(a *pageApp) bool { return a.out.Kind != page.KindFail && has(secFix)(a) })
	number := len(fail) + len(todo) + len(watched)
	appsWord := func(n int) string { return some(n, "application", "applications") }
	switch {
	case len(apps) == 0 || !slices.ContainsFunc(apps, func(a *pageApp) bool { return len(a.svcs) > 0 }):
		return page.Verdict{Tone: page.ToneAmber, Icon: page.IconWarn, Title: "Aucune application suivie"}
	case len(fail) > 0:
		v := page.Verdict{Tone: page.ToneRed, Icon: page.IconFail, Title: failedTitle(apps), Count: number}
		if len(todo) > 0 {
			v.Parts = frag(text("et " + appsWord(len(todo)) + " à mettre à jour"))
		}
		return v
	case len(todo) > 0:
		v := page.Verdict{Tone: page.ToneBlue, Icon: page.IconUp, Title: appsWord(len(todo)) + " à mettre à jour", Count: number}
		if len(todo) == 1 && todo[0].tool {
			v.Title = "Nouvelle version de dockbump"
		}
		if len(secTodo) > 0 {
			v.Tone, v.Icon = page.ToneSec, page.IconShield
			if slices.ContainsFunc(secTodo, has(func(n *unit) bool { return secFix(n) && graveCount(n.flaws) > 0 })) {
				v.Tone = page.ToneRed
			}
			v.Parts = frag(text("pour la sécurité"))
			if len(secTodo) < len(todo) {
				v.Parts = frag(text(fmt.Sprintf("dont %d pour la sécurité", len(secTodo))))
			}
		}
		return v
	case len(watched) > 0:
		total, who, many := 0, []string{}, false
		for _, a := range watched {
			for _, n := range a.units {
				if n.many != 0 {
					total, many, who = total+max(n.many, 0), many || n.many < 0, append(who, n.name)
				}
			}
		}
		title := some(total, "issue", "issues") + " depuis une installation"
		if many {
			title = fmt.Sprintf("Plus de %d issues depuis une installation", maxIssuesPage)
		}
		return page.Verdict{Tone: page.ToneAmber, Icon: page.IconWarn, Title: title, Parts: frag(text(joinCapped(who, 2))), Count: number}
	}
	// à partir d'ici, rien n'attend le propriétaire
	soon := func(f func(*unit) bool) *install { // la première installation automatique dont l'heure est connue
		var first *install
		for _, a := range apps {
			for _, n := range a.units {
				if n.inst != nil && n.inst.auto && f(n) && (first == nil || (n.inst.at != 0 && (first.at == 0 || n.inst.at < first.at))) {
					first = n.inst
				}
			}
		}
		return first
	}
	any := func(*unit) bool { return true }
	if n := count(func(x *unit) int { return map[bool]int{true: max(1, len(x.svcs))}[x.fixes() && x.inst.auto] }); n > 0 {
		lead := "S'installe "
		if n > 1 {
			lead = "Le premier s'installe "
		}
		return page.Verdict{Tone: page.ToneSec, Icon: page.IconShield, Title: some(n, "correctif", "correctifs") + " de sécurité",
			Parts: frag(text(lead), soon((*unit).fixes).when()), Count: n}
	}
	if n := count(func(x *unit) int { return map[bool]int{true: len(x.flaws)}[len(x.flaws) > 0 && (x.open || x.block)] }); n > 0 {
		return page.Verdict{Tone: page.ToneSec, Icon: page.IconShield, Title: some(n, "faille", "failles") + " en attente de correctif",
			Parts: frag(text("Rien à installer pour l'instant"))}
	}
	calm := page.Verdict{Tone: page.ToneGreen, Icon: page.IconCheck, Title: "Rien à faire"}
	if in := soon(any); in != nil {
		calm.Parts = frag(text("Prochaine installation "), in.when())
		return calm
	}
	if n := count(func(x *unit) int { return map[bool]int{true: 1}[x.block] }); n > 0 {
		calm.Parts = frag(text(some(n, "mise à jour bloquée", "mises à jour bloquées")))
		return calm
	}
	if half := pick(kind(page.KindAsk, page.KindPart, page.KindHold)); len(half) > 0 {
		calm.Title = "Rien à mettre à jour"
		calm.Parts = frag(text("Suivi incomplet pour " + appsWord(len(half))))
		return calm
	}
	calm.Title = "Tout est à jour"
	return calm
}

// failedTitle : une mise à jour, un retour en arrière, ou les deux.
func failedTitle(apps []*pageApp) string {
	n, back := 0, 0
	for _, a := range apps {
		for _, x := range a.units {
			if x.kind == page.KindFail {
				n++
				if x.back {
					back++
				}
			}
		}
	}
	switch {
	case back == 0:
		return some(n, "mise à jour a échoué", "mises à jour ont échoué")
	case back == n:
		return some(n, "retour en arrière a échoué", "retours en arrière ont échoué")
	}
	return some(n, "échec", "échecs")
}

// plan : les installations que l'outil fera tout seul, dont l'heure est connue, la première d'abord.
func plan(apps []*pageApp) []page.Event {
	var out []page.Event
	for _, a := range apps {
		imgs := 0
		for _, n := range a.units {
			if n.image != nil && n.image.at != 0 {
				imgs++
			}
		}
		for _, n := range a.units {
			in := n.image
			name := a.name
			if n.plug != nil || a.tool {
				in, name = n.inst, n.name
			} else if imgs > 1 {
				name = n.name
			}
			if in == nil || !in.auto || in.at == 0 {
				continue
			}
			ev := page.Event{App: a.name, Name: name, At: in.at, Sec: n.fixes(), Ver: n.ver}
			if n.inst != nil && n.inst.byHand != "" { // la ligne parle d'une autre version que celle qui s'installe
				ev.Sec, ev.Ver = false, page.Ver{From: n.svcs[0].cur, To: n.svcs[0].to, Img: n.svcs[0].to == ""}
			}
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// offWhys : une raison d'écart (son début), et ce que la page en dit.
var offWhys = []struct{ prefix, why string }{
	{"image construite", "Image construite sur ce serveur"},
	{"image locale", "Image locale, absente des registres"},
	{"image épinglée", "Version figée dans le compose"},
	{"choisi dans", "Choisi dans les réglages"},
	{"Watchtower", "Autre outil de mise à jour"},
}

func offWhy(reason string) string {
	for _, w := range offWhys {
		if strings.HasPrefix(reason, w.prefix) {
			return w.why
		}
	}
	return textutil.UpperFirst(external(shortReason(reason), 60))
}

// off : ce que l'outil ne suit pas, volontairement : conteneurs arrêtés et services écartés d'office, par nom.
func (u *Updater) off(apps []*pageApp, evals []*Eval) *page.Off {
	out, whole, seen := &page.Off{}, 0, map[string]bool{}
	add := func(name, why string) {
		if !seen[name] {
			seen[name] = true
			out.Items = append(out.Items, page.OffItem{Name: name, Why: why})
		}
	}
	gone := map[string]bool{}
	for _, a := range apps {
		if len(a.svcs) == 0 && a.stopped > 0 {
			gone[a.name] = true
			whole++
			add(a.name, "Application arrêtée")
		}
	}
	for _, e := range evals {
		if e.Status == "skipped" && (e.Kind == "pinned" || e.Kind == "local") {
			add(e.Svc.Name, offWhy(e.Detail))
		} else if s := (&pageSvc{e: e, last: u.lastEvent(e.Svc.Name)}); s.stopped() && !gone[appName(e)] {
			add(e.Svc.Name, "Service arrêté")
		}
	}
	for _, sk := range u.skipped {
		if sk.Reason != "" {
			add(sk.Name, offWhy(sk.Reason))
		}
	}
	if len(out.Items) == 0 {
		return nil
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].Name < out.Items[j].Name })
	var sum []string
	if whole > 0 {
		sum = append(sum, some(whole, "application", "applications"))
	}
	if n := len(out.Items) - whole; n > 0 {
		sum = append(sum, some(n, "service", "services"))
	}
	out.Sum = joinAnd(sum)
	return out
}

// settings : les réglages communs, en fragments courts. Jamais l'adresse des notifications.
func (c *composer) settings(apps []*pageApp) []string {
	var out []string
	other, plugins, auto := 0, false, false
	for _, a := range apps {
		differs := false
		for _, s := range a.svcs {
			svc := s.e.Svc
			differs = differs || scheduled(svc) != (c.common.mode == "auto")
			if len(c.u.plugins[svc.Name]) > 0 {
				plugins, auto = true, auto || pluginsMode(svc) == "auto"
			}
		}
		if differs {
			other++
		}
	}
	mixed := func(how string) string {
		if other == 0 {
			return ""
		}
		return ", " + how + " pour " + some(other, "application", "applications")
	}
	switch {
	case !c.runs:
		out = append(out, "Installation : à la main, le minuteur ne fait que vérifier")
	case c.common.mode == "auto":
		t := "Installation : automatique après " + delayWords(c.common.cooldown)
		if fast, sev := c.fast(apps); fast != 0 {
			t += ", " + delayWords(fast) + " pour un correctif " + sev
		}
		out = append(out, t+mixed("à la main"))
	case c.common.mode != "":
		out = append(out, "Installation : à la main"+mixed("automatique"))
	}
	switch {
	case plugins && auto && c.runs:
		out = append(out, "Plugins Traefik : automatiques après "+delayWords(pluginDelay))
	case plugins && c.runs && (c.common.mode == "auto" || other > 0):
		out = append(out, "Plugins Traefik : à la main")
	}
	return append(out, "Notifications : "+c.u.notifyName())
}

// fast : le délai raccourci d'un correctif de sécurité, quand tous les services au réglage commun ont le même.
func (c *composer) fast(apps []*pageApp) (delay int64, sev string) {
	for _, a := range apps {
		for _, s := range a.svcs {
			svc := s.e.Svc
			if modeKeyOf(svc) != c.common {
				continue
			}
			if svc.SecurityPolicy != "fast" || svc.SecurityCooldown >= svc.Cooldown || (delay != 0 && delay != svc.SecurityCooldown) {
				return 0, ""
			}
			delay, sev = svc.SecurityCooldown, "de sécurité"
			if svc.MinSeverity == "high" || svc.MinSeverity == "critical" {
				sev = "grave"
			}
		}
	}
	return delay, sev
}

// notifyName : où partent les alertes, seulement quand une adresse est lisible. Jamais l'adresse.
func (u *Updater) notifyName() string {
	if u.notifier == nil || u.notifier.URL() == "" {
		return "aucune"
	}
	switch u.cfg.Settings.NotifyFormat {
	case "discord":
		return "Discord"
	case "ntfy":
		return "ntfy"
	}
	return "JSON"
}
