package updater

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// pagePlugin : un plugin Traefik de la pile, tel que la veille l'a vu.
type pagePlugin struct {
	PluginInfo
	svc   *pageSvc
	short string             // nom du module (dernier segment), sinon nom dans la configuration
	file  string             // fichier où sa version est écrite
	auto  bool               // l'outil l'installe lui-même
	last  *state.PluginEvent // dernière opération de l'outil sur ce plugin (nil : aucune)
}

func moduleShort(module, name string) string {
	module = strings.TrimRight(module, "/")
	if i := strings.LastIndex(module, "/"); i >= 0 {
		module = module[i+1:]
	}
	return orDefault(module, name)
}

// pluginFailedRecently : la dernière opération de l'outil sur le plugin (installation ou retour) a échoué il y a moins de
// 24 h. Ensuite, le contrôle « déjà en échec » dit ce qu'il reste à faire.
func (u *Updater) pluginFailedRecently(ev *state.PluginEvent) bool {
	return ev != nil && (ev.Type == state.JournalFailed || (ev.Type == state.JournalBack && ev.Failed)) && u.now()-ev.At <= 24*3600
}

// pluginDoneRecently : la dernière opération de l'outil sur le plugin est une installation réussie, de moins de 24 h.
func (u *Updater) pluginDoneRecently(ev *state.PluginEvent) bool {
	return ev != nil && ev.Type == state.JournalDone && u.now()-ev.At <= 24*3600
}

// plugins : les plugins déclarés par un service Traefik.
func (c *composer) plugins(s *pageSvc) []*unit {
	var out []*unit
	for _, info := range c.u.plugins[s.full] {
		p := &pagePlugin{PluginInfo: info, svc: s, short: moduleShort(info.Module, info.Name), file: filepath.Base(s.e.Svc.TraefikConfig),
			auto: pluginsMode(s.e.Svc) == "auto" && c.runs, last: c.u.lastPluginEvent(s.full, info.Name)}
		if p.file == "." || p.file == "" {
			p.file = "le compose"
		}
		out = append(out, c.plugin(p))
	}
	return out
}

// plugin met un plugin en phrases.
func (c *composer) plugin(p *pagePlugin) *unit {
	n := &unit{name: p.short, plug: p, kind: page.KindOK, ver: page.Ver{Cur: stripV(p.Version)}}
	n.mark(p.Name)
	watched := p.Watch != nil && (len(p.Watch.Issues) > 0 || p.Watch.Undecided != "")
	switch {
	case c.u.pluginFailedRecently(p.last):
		c.pluginFailure(n)
		return n
	case watched:
		c.pluginWatched(n)
		return n
	case p.Latest != "":
		c.pluginLate(n)
	case len(p.Vulns) > 0:
		n.kind, n.open, n.flaws = secKind(p.Vulns), true, p.Vulns
		n.say = say(flawWords(p.Vulns, ""), frag(text("pas encore de correctif")))
		if len(p.Vulns) > 1 {
			n.row("À faire", noReleases)
		} else {
			n.row("À faire", noRelease)
		}
		n.pluginVulns(c, p.Vulns, nil)
	case !p.UpToDate:
		n.kind = page.KindPart
		what, why, do := "Plugin non suivi : ", "versions GitHub illisibles", "nouvel essai à la prochaine vérification"
		switch _, ok := textutil.ParseReleaseVersion(p.Version); {
		case p.Repo == "":
			why, do = "module hors GitHub", ""
		case !ok:
			why, do = "version illisible dans "+p.file, ""
		case p.Unread:
			what, why, do = "Plugin ", "pas encore vérifié", "première lecture de GitHub en cours, suite à la prochaine vérification"
		}
		n.say = say(frag(text(what + why)))
		if do != "" {
			n.row("Suivi", text(do))
		}
		n.mark(why)
	}
	if w := p.Watch; w != nil { // installé par l'outil il y a moins de 7 jours, rien à redire
		if n.kind == page.KindOK {
			n.ver = page.Ver{From: stripV(w.From), To: stripV(w.To)}
		}
		n.row("Installé", text("le "+dayMonth(w.At)+", surveillé jusqu'au "+dayMonth(w.Until)))
		if n.kind == page.KindOK {
			if w.Unread {
				n.row("Issues", text("illisibles, nouvel essai à la prochaine vérification"))
			} else {
				n.row("Issues", green("aucune depuis l'installation"))
			}
		}
	}
	if c.u.pluginDoneRecently(p.last) {
		if n.kind == page.KindOK {
			n.done = p.last.At
			n.say = say(frag(green("Plugin mis à jour"), text(" "), livePart(page.PartClock, p.last.At)))
			n.mark("faite", fmt.Sprint(p.last.At))
		}
		c.pluginBack(n)
	}
	return n
}

// pluginBack : le retour à la version d'avant, seulement quand `revert --plugin` l'accepte.
func (c *composer) pluginBack(n *unit) {
	p, svc := n.plug, n.plug.svc.e.Svc
	if done, why := c.u.pluginToRevert(svc, traefik.Plugin{Name: p.Name, Version: p.Version}); why == "" {
		n.row("Revenir", backParts(stripV(done.From), revertPluginCmd(svc.Name, p.Name))...)
	}
}

// pluginFailure : une installation, ou un retour, a échoué il y a moins de 24 h.
func (c *composer) pluginFailure(n *unit) {
	p, ev, svc := n.plug, n.plug.last, n.plug.svc.e.Svc
	n.kind = page.KindFail
	n.mark("echec", fmt.Sprint(ev.At))
	n.ver = page.Ver{From: stripV(ev.From), To: stripV(ev.To)}
	n.say = say(frag(red("Échec"), text(" : plugin non installé")))
	if ev.Type == state.JournalBack {
		n.back = true
		n.say = say(frag(red("Échec"), text(" : retour à "+stripV(ev.To)+" impossible")))
	}
	n.row("Problème", red(textutil.CleanText(ev.Text, 200)))
	if ev.Restored {
		n.row("En place", text(stripV(ev.From)+" remise, vérifiée"))
		return
	}
	n.say = append(n.say, frag(text("configuration à remettre")))
	n.row("Retour", red(textutil.CleanText("impossible, "+ev.Back, 200)))
	if ev.Backup != "" && p.svc.e.Svc.TraefikConfig != "" {
		n.row("Remettre", cmd("sudo cp "+shownArg(ev.Backup)+" "+shownArg(svc.TraefikConfig)), text(" puis "),
			cmd("sudo "+shownCmd(with(base(svc), "restart", svc.Service))))
	}
}

// pluginWatched : la version que l'outil a installée a des issues.
func (c *composer) pluginWatched(n *unit) {
	p, w := n.plug, n.plug.Watch
	n.kind, n.many = page.KindIssue, len(w.Issues)
	n.ver = page.Ver{From: stripV(w.From), To: stripV(w.To)}
	n.row("Installé", text("le "+dayMonth(w.At)+", surveillé jusqu'au "+dayMonth(w.Until)))
	if w.Undecided != "" {
		n.many = -1
		n.mark("issues-trop")
		n.row("Issues", append(frag(amber(fmt.Sprintf("plus de %d", maxIssuesPage)), text(" · ")), linkPart("ouvrir la liste", w.List)...)...)
	}
	n.line = say(frag(amber(fmt.Sprintf("Plus de %d issues", maxIssuesPage)), text(" depuis l'installation")))
	if n.many > 0 {
		n.line = say(frag(amber(some(n.many, "issue", "issues")), text(" depuis l'installation")))
	}
	n.issueRow(w.Issues)
	n.pluginVulns(c, p.Vulns, nil)
	c.pluginBack(n)
	n.ignoreRow(p.Repo, w.Issues)
	if p.Latest != "" && p.Latest != w.To {
		n.row("Disponible", text(stripV(p.Latest)))
	}
}

func (n *unit) issueRow(list []WatchIssue) {
	if len(list) == 0 {
		return
	}
	row := page.Row{Label: plural(len(list), "Issue", "Issues")}
	for _, is := range list {
		row.Issues = append(row.Issues, page.Issue{N: is.N, Title: is.Title, URL: is.URL, After: stripV(is.After)})
		n.mark(fmt.Sprintf("#%d", is.N))
	}
	n.rows = append(n.rows, row)
}

// ignoreRow : de quoi ignorer ces issues, une commande chacune.
func (n *unit) ignoreRow(repo string, list []WatchIssue) {
	var parts []page.Part
	for i, is := range list {
		if i > 0 {
			parts = append(parts, page.Part{K: page.PartBreak})
		}
		parts = append(parts, cmd(ignoreCmd(repo, is.N)))
	}
	n.row("Ignorer", parts...)
}

// pluginVulns : les failles de la version en place ; fixed : celles que la nouvelle version corrige.
func (n *unit) pluginVulns(c *composer, list, fixed []Vuln) {
	n.split(fixed, vulnsWithout(list, fixed), func(label string, list []Vuln) {
		if v := c.u.groupVulns(list, []string{n.plug.Repo}); v != nil {
			n.rows = append(n.rows, page.Row{Label: label, Vulns: v})
			for _, x := range list {
				n.mark(orDefault(x.ID, x.CVE))
			}
		}
	})
}

// pluginLate : une version plus récente existe.
func (c *composer) pluginLate(n *unit) {
	p, k := n.plug, n.plug.Check
	to := stripV(p.Latest)
	n.ver = page.Ver{From: stripV(p.Version), To: to}
	n.mark(to)
	n.flaws = fixedUpTo(p.Vulns, p.Latest)
	n.inst = &install{byHand: "version à changer"}
	n.todo = true
	var hint []page.Part // ce qu'il y a à faire d'autre
	state := CheckReady
	if k != nil {
		state = k.State
	}
	blocked := func(why string) { // en auto : pourquoi elle n'est pas installée ; sinon : à quoi faire attention
		n.block = true
		if p.auto {
			n.row("Installation", amber("bloquée"), text(why))
		} else {
			n.row("Attention", amber(strings.TrimPrefix(why, ", ")))
		}
	}
	wait := func(parts ...page.Part) { hint, n.todo = parts, false }
	switch {
	case k == nil:
	case state == CheckReady || state == CheckWait:
		if !p.auto {
			break
		}
		n.inst, n.todo = c.planned(k.Ready, 0, p.svc.e.Svc.Window, false), false
		after := ", contrôles passés"
		if state == CheckWait {
			after = ", sauf issue bloquante"
		}
		n.rows = append(n.rows, page.Row{Label: "Installation", Plan: true, Parts: frag(n.inst.when(), text(after))})
	case state == CheckManual:
		if p.auto {
			n.row("Installation", text("jamais automatique, version majeure"))
		} else {
			n.row("Attention", amber("version majeure"))
		}
	case k.reason() == whyBreaking:
		blocked(", rupture annoncée")
		hint = frag(text("lire les notes avant de changer la version"))
	case k.reason() == whyVuln:
		blocked(", la " + to + " a " + some(len(k.vulns), "faille connue", "failles connues"))
		wait(text("rien, attendre la version suivante"))
	case k.reason() == whyFailed:
		blocked(", déjà en échec le " + dayMonth(k.failed))
	case k.reason() == whyDate:
		blocked(", date de publication inconnue")
	case k.reason() == whyManyIssue:
		blocked(fmt.Sprintf(", plus de %d issues", maxIssuesPage))
		hint = frag(text("lire les issues avant de changer la version"))
	case k.reason() == whyIssue:
		if p.auto {
			blocked(" par " + some(len(k.issues), "issue", "issues"))
			n.todo = false
		} else {
			n.block, n.todo = true, false // « Attendre » : sa phrase le dit, et la ligne des issues dit pourquoi
		}
	case k.reason() == whyNoIssues, k.key == whyCatalog: // passager : un nouvel essai suffit
		why := "issues GitHub illisibles"
		if k.key == whyCatalog {
			why = "catalogue des plugins injoignable"
		}
		if p.auto {
			n.inst, n.todo = &install{auto: true}, false
			n.rows = append(n.rows, page.Row{Label: "Installation", Plan: true, Parts: frag(text("reportée à la prochaine vérification"))})
			n.row("Problème", text(why))
		} else {
			n.row("Attention", amber(why))
		}
	case k.reason() == whyCatalog && k.other == "":
		blocked(", version absente du catalogue Traefik")
		wait(text("rien, attendre sa publication"))
	case k.reason() == whyCatalog:
		blocked(", " + k.other + " est absent du catalogue Traefik")
		wait(text("rien, attendre sa publication"))
	case k.reason() == whyBadModule:
		blocked(", " + orDefault(k.other, "module") + " illisible pour le catalogue Traefik")
	case k.reason() == whyAPI:
		blocked(", API de Traefik injoignable")
		hint = frag(text("ajouter l'entrée locale "), tagPart("127.0.0.1:8080"), text(" dans "+p.file))
	default: // configuration montée seule, ou impossible à modifier
		blocked("")
		n.row("Problème", red(textutil.CleanText(k.Why, 200)))
	}
	n.row("À faire", hint...)
	if n.block {
		n.mark(k.key)
	}
	if k != nil && k.reason() == whyVuln {
		if v := c.u.groupVulns(k.vulns, []string{p.Repo}); v != nil {
			n.rows = append(n.rows, page.Row{Label: "Dans la " + to, Vulns: v})
		}
	}
	n.pluginVulns(c, p.Vulns, n.flaws)
	switch {
	case k == nil:
	case len(k.issues) > 0:
		n.issueRow(k.issues)
		n.ignoreRow(p.Repo, k.issues)
	case k.reason() == whyManyIssue:
		n.row("Issues", linkPart("ouvrir la liste", page.IssuesURL(p.Repo))...)
	case p.auto:
	case state == CheckReady:
		n.row("Issues", green("aucune ne bloque"))
	case state == CheckWait:
		n.row("Issues", text("vérifiées "), livePart(page.PartIn, k.Ready))
	}
	if link := page.ReleaseURL(p.Repo, orDefault(brokenTag(k), p.Latest)); link != "" {
		n.row("Notes", linkPart(stripV(orDefault(brokenTag(k), p.Latest)), link)...)
	}
	// nature dans la fiche : bloquée se voit ; dans l'application, elle ne pèse que comme une nouvelle version
	n.kind, n.grade = page.KindNew, page.KindNew
	if n.inst.auto {
		n.kind, n.grade = page.KindAuto, page.KindAuto
	}
	if n.block && k.reason() != whyNoIssues {
		n.kind = page.KindIssue
	}
	if len(p.Vulns) > 0 {
		n.grade = secKind(p.Vulns)
		if !n.block {
			n.kind = n.grade
		}
		if len(n.flaws) == 0 { // la version plus récente ne les corrige pas
			n.flaws, n.open = p.Vulns, true
		}
	}
	c.pluginLine(n)
}

// pluginLine : la phrase d'un plugin en retard dans la fiche de l'application : ce que la version corrige, puis quand, ou ce qui
// la retient.
func (c *composer) pluginLine(n *unit) {
	how := frag(text("version à changer"))
	idle := how
	switch {
	case n.block:
		how = n.held()
		idle = how
	case n.inst.auto:
		how, idle = n.how(), frag(haltedToo)
	case n.plug.Check != nil && n.plug.Check.State == CheckManual:
		how = frag(text("version majeure"))
		idle = how
	}
	what := flawWords(n.flaws, "")
	switch {
	case len(n.flaws) > 0 && n.open:
		n.line = say(what, frag(text("non "+plural(len(n.flaws), "corrigée", "corrigées")+" par la nouvelle version")))
		return
	case len(n.flaws) > 0:
		what = append(frag(text("Corrige ")), what...)
		n.line, n.idle = say(what, how), say(what, idle)
	case n.inst.auto && !n.block:
		n.line, n.idle = say(append(frag(text("S'installe ")), how...)), say(frag(halted))
	default:
		how = slices.Clone(how)
		how[0].T = upperFirst(how[0].T)
		n.line = say(how)
	}
	if same(n.line, n.idle) {
		n.idle = nil
	}
}

// brokenTag : la release qui annonce la rupture : ce sont ses notes qu'il faut lire ("" : aucune).
func brokenTag(k *PluginCheck) string {
	if k == nil {
		return ""
	}
	return k.broken
}

// waits : des issues ouvertes demandent d'attendre ; la ligne de l'application dit seulement que le plugin est bloqué.
func (n *unit) waits() bool {
	return n.plug != nil && n.block && !n.plug.auto && n.plug.Check != nil && n.plug.Check.reason() == whyIssue
}

// held : ce qui retient la nouvelle version d'un plugin.
func (n *unit) held() []page.Part {
	k := n.plug.Check
	switch k.reason() {
	case whyIssue:
		state := plural(len(k.issues), "ouverte", "ouvertes")
		if slices.ContainsFunc(k.issues, func(i WatchIssue) bool { return i.After != "" }) {
			state = plural(len(k.issues), "signalée", "signalées")
		}
		return frag(amber("attendre"), text(" : "+some(len(k.issues), "issue", "issues")+" "+state))
	case whyManyIssue:
		return frag(amber(fmt.Sprintf("plus de %d issues à lire", maxIssuesPage)))
	case whyBreaking:
		return frag(amber("rupture annoncée"))
	case whyVuln:
		return frag(amber("attendre"), text(" la version suivante"))
	}
	if n.plug.auto {
		return frag(amber("installation bloquée"))
	}
	return frag(amber("à vérifier avant"))
}
