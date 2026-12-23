package updater

import (
	"fmt"
	"slices"

	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/selfupdate"
)

// Instantané de la page, dockbump lui-même : une ligne comme celle d'une application, seulement quand il y a quelque chose à
// en dire (nouvelle version, échec, mise à jour faite depuis moins de 24 h).

const toolName = "dockbump"

// tool : la ligne de l'outil. nil : à jour, non vérifié (`maj_dockbump = "manual"`) ou compilation locale. Lit la dernière
// release connue : une panne de GitHub ne fait pas disparaître une version déjà vue.
func (c *composer) tool(apps []*pageApp) *pageApp {
	u, t := c.u, c.u.tool
	if t == nil || t.Mode == "manual" {
		return nil
	}
	cur, done, now := t.Current, u.state.ToolDone, u.now()
	if done != nil && done.From == cur && done.At >= u.startOfPass { // installée par ce passage : il tourne encore avec l'ancienne
		cur = done.To
	}
	n := &unit{name: toolName}
	switch rel := u.state.Tool; {
	case rel != nil && selfupdate.Newer(rel.Tag, cur):
		c.toolNew(n, cur, rel.Tag, rel.Ready)
	case done != nil && done.To == cur && now-done.At < 86400:
		n.kind, n.done, n.say = page.KindOK, done.At, doneSay(done.At, 0)
		n.ver = page.Ver{From: stripV(done.From), To: stripV(done.To)}
		n.mark("faite", fmt.Sprint(done.At))
		n.row("Notes", linkPart(n.ver.To, page.ReleaseURL(selfupdate.Repo, done.To))...)
	default:
		return nil
	}
	a := &pageApp{name: toolName, tool: true, units: []*unit{n}}
	if slices.ContainsFunc(apps, func(o *pageApp) bool { return o.name == toolName }) { // une pile porte déjà ce nom
		a.name = toolName + " (cet outil)"
	}
	c.compose(a)
	return a
}

// toolNew : une nouvelle version de l'outil : à installer soi-même, prévue, ou refusée par ce passage.
func (c *composer) toolNew(n *unit, cur, tag string, ready int64) {
	t := c.u.tool
	n.ver = page.Ver{From: stripV(cur), To: stripV(tag)}
	n.mark(tag)
	notes := linkPart(n.ver.To, page.ReleaseURL(selfupdate.Repo, tag))
	const cmd = "sudo dockbump update"
	if c.u.toolError != "" {
		n.kind = page.KindFail
		n.say = say(frag(red("Échec"), text(" : "+n.ver.To+" non installée")))
		n.act("Réessayer", cmd)
		n.row("Problème", red(c.u.toolError))
		n.row("Notes", notes...)
		return
	}
	same := selfupdate.SameLine(tag, cur)
	if c.runs && t.installs() && same {
		n.inst = c.planned(ready+t.Cooldown, t.Window, false)
		n.act("Installer sans attendre", cmd)
	} else {
		n.inst, n.seen = &install{}, ready
		n.act("Installer", cmd)
	}
	n.announce()
	if !same && len(notes) > 0 {
		notes = append(notes, text(", à lire avant d'installer"))
	}
	n.row("Notes", notes...)
}

// installs : l'outil peut se mettre à jour seul.
func (t *Tool) installs() bool { return t.Mode == "auto" && t.Install != nil }
