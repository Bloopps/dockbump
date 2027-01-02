package updater

import (
	"fmt"
	"sort"

	"github.com/Bloopps/dockbump/internal/page"
)

// group : les groupes de la page : problèmes, sécurité, nouvelles versions, suivi incomplet, à jour.
var group = map[string]int{page.KindFail: 0, page.KindIssue: 0, page.KindGrave: 1, page.KindSec: 1, page.KindNew: 2, page.KindAuto: 2,
	page.KindAsk: 3, page.KindPart: 3, page.KindHold: 3, page.KindOK: 4}

// lessApp : l'ordre de la page : le groupe ; les failles graves, ou à confirmer, d'abord ; ce qui attend le propriétaire, puis
// ce que l'outil installera, le premier d'abord, puis ce qui attend un correctif ; à jour : la mise à jour la plus récente
// d'abord ; le nom.
func lessApp(x, y *pageApp) bool {
	if a, b := group[x.out.Kind], group[y.out.Kind]; a != b {
		return a < b
	}
	if a, b := page.Rank[x.out.Kind], page.Rank[y.out.Kind]; a != b && (group[x.out.Kind] <= 1 || min(a, b) == page.Rank[page.KindAsk]) {
		return a < b
	}
	a, b := x.turn(), y.turn()
	if a[0] != b[0] {
		return a[0] < b[0]
	}
	if a[1] != b[1] {
		return a[1] < b[1]
	}
	return x.name < y.name
}

// turn : quand l'application aura son tour, dans son groupe.
func (a *pageApp) turn() [2]int64 {
	if a.out.Kind == page.KindOK {
		done := int64(0)
		for _, n := range a.units {
			done = max(done, n.done)
		}
		if done == 0 {
			if len(a.out.Say) > 0 {
				return [2]int64{1, 0}
			}
			return [2]int64{2, 0}
		}
		return [2]int64{0, -done}
	}
	if a.todo {
		seen := int64(0)
		for _, n := range a.units {
			if n.seen != 0 && (seen == 0 || n.seen < seen) {
				seen = n.seen
			}
		}
		return [2]int64{0, seen}
	}
	at, planned := int64(0), false
	for _, n := range a.units {
		if n.inst != nil && n.inst.auto {
			if !planned || n.inst.at < at {
				at = n.inst.at // 0 : au prochain passage, avant toutes les heures connues
			}
			planned = true
		}
	}
	if planned {
		return [2]int64{1, at}
	}
	return [2]int64{2, 0}
}

// pageSnapshot compose l'instantané d'un passage complet.
func (u *Updater) pageSnapshot(cmd string, start int64, exit int, evals []*Eval) *page.Snapshot {
	snap := &page.Snapshot{Schema: page.Schema, Start: start, End: u.now(), Cmd: cmd, Exit: exit, Apps: []page.App{}}
	if snap.Timer = u.pageTimer(); snap.Timer != nil {
		snap.Timer.Mode = u.passage
	}
	c := &composer{u: u, runs: u.passage != "check"}
	if snap.Timer != nil && snap.Timer.Next > u.now() {
		c.next = snap.Timer.Next
	}
	u.lastEvals = evals
	apps := c.apps(evals)
	if a := c.tool(apps); a != nil {
		apps = append(apps, a)
	}
	sort.SliceStable(apps, func(i, j int) bool { return lessApp(apps[i], apps[j]) })
	for _, a := range apps {
		if len(a.units) > 0 { // une application entièrement arrêtée est dans « Non suivis »
			snap.Apps = append(snap.Apps, a.out)
		}
	}
	snap.Verdict = c.headline(apps)
	snap.Plan = plan(apps)
	snap.Off = u.off(apps, evals)
	snap.Settings = c.settings(apps)
	u.countFixes(apps)
	return snap
}

// countFixes retient combien de failles chaque image en attente corrige : après l'installation, la nouvelle version n'a
// plus ces failles et rien d'autre ne le dirait (« 8 failles corrigées »).
func (u *Updater) countFixes(apps []*pageApp) {
	for _, a := range apps {
		for _, s := range a.svcs {
			if rec := u.state.Get(s.e.Ref); s.waiting && rec != nil && rec.Digest == s.e.Remote {
				rec.Fixes = len(s.fixed)
			}
		}
	}
}

// writePage écrit l'instantané à la fin d'un passage complet (check, run), de façon atomique. Rien n'est écrit sans
// dossier de page, ni quand l'état n'est pas écrit non plus (simulation). Un échec d'écriture est dit, sans faire
// échouer le passage.
func (u *Updater) writePage(apply bool, start int64, exit int, evals []*Eval) {
	if u.pageDir == "" || !u.persist {
		return
	}
	cmd := "check"
	if apply {
		cmd = "run"
	}
	if err := page.Write(u.pageDir, u.pageSnapshot(cmd, start, exit, evals)); err != nil {
		u.log(fmt.Sprintf("  page : instantané non écrit (%v)", err))
		u.add(secCheck, Fact{Mark: MarkWarn, Who: "page", Text: "la page web n'a pas pu être mise à jour : " + fmt.Sprint(err)})
	}
}
