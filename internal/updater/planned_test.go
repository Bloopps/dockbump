package updater

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// « Installations prévues » : les heures sont celles des vérifications, et le délai compte de l'une à l'autre.

// tick : ce que systemd répond pendant la vérification que le minuteur vient de lancer (relevé sur un vrai serveur). L'heure de la suivante
// manque : elle n'est calculée qu'à la fin.
func tick(start int64) string {
	return fmt.Sprintf("ActiveState=active\nNextElapseUSecRealtime=\nLastTriggerUSec=@%d\nTimersCalendar={ OnCalendar=*-*-* *:07:00 ; next_elapse=@%d }\n", start, start-298)
}

// quarter : une vérification de l'heure en cours, à 11 min 58 s, comme un vrai serveur les décale.
func (b *env) quarter() int64 { return b.clock.t - b.clock.t%3600 + 11*60 + 58 }

// at lance la vérification automatique partie à start, qui examine l'application after secondes plus tard.
func (b *env) at(u *Updater, start, after int64) *page.Snapshot {
	b.t.Helper()
	b.clock.t, b.world.Systemctl = start+after, tick(start)
	return b.snap(u, true)
}

func TestPlanned_AnInstallHappensAtTheHourAnnounced(t *testing.T) {
	follow := func(b *env, u *Updater, delay int64) {
		t0 := b.quarter()
		want := t0 + 2 + delay*3600 // autant d'heures après la vérification qui l'a vue, à la minute
		for h := range delay {
			s := b.at(u, t0+h*3600, 34-5*h)
			b.eq(len(b.world.Ups), 0, fmt.Sprintf("après %d h sur %d", h, delay))
			b.eq(s.Plan[0].At, want, fmt.Sprintf("heure annoncée après %d h sur %d", h, delay))
			b.eq(s.Timer.Next, int64(0), "ce que systemd n'a pas dit n'est pas recopié")
		}
		b.at(u, t0+delay*3600, 3) // examinée 31 secondes plus tôt que la première fois
		b.eq(len(b.world.Ups), 1, "installée à l'heure annoncée, pas une heure plus tard")
	}
	b, u := pendingSetup(t, M{"mode": "auto", "cooldown": "5h"})
	follow(b, u, 5)
	b = newSec(t) // un correctif de sécurité, et son délai réduit
	follow(b, b.mkSec(M{"mode": "auto"}, mk{PageDir: b.pageDir()}), 6)
}

func TestPlanned_ADelayIsCutByFiveMinutesAtMost(t *testing.T) {
	for _, c := range []struct {
		kw   M
		wait int64
	}{{M{"cooldown": "3d"}, 3*86400 - 300}, {M{"cooldown": "5h"}, 5*3600 - 300}, {M{"cooldown": "1h"}, 3600 - 300}, {M{"cooldown": "20m"}, 1200 - 100}} {
		c.kw["mode"] = "auto"
		b, u := pendingSetup(t, c.kw)
		t0 := b.clock.t
		b.cycle(u, true)
		b.clock.t = t0 + c.wait - 1
		b.cycle(u, true)
		b.eq(len(b.world.Ups), 0, fmt.Sprint(c.kw, " : trop tôt"))
		b.clock.t = t0 + c.wait
		b.cycle(u, true)
		b.eq(len(b.world.Ups), 1, fmt.Sprint(c.kw, " : à temps"))
	}
	// le délai réduit d'un correctif de sécurité (6 h) suit la même règle
	b := newSec(t)
	u := b.mkSec(nil)
	t0 := b.clock.t
	b.cycle(u, true)
	b.clock.t = t0 + 6*3600 - 301
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 0, "correctif : trop tôt")
	b.clock.t++
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 1, "correctif : à temps")
	b.eq(early(0), int64(0))
}

// Le délai réduit n'est pas toujours permis : la page, le journal et `check` annoncent alors le délai normal.
func TestPlanned_AFixWithoutTheShortDelayShowsTheNormalOne(t *testing.T) {
	start := func(kw M, plan string, waits ...string) (*env, *Updater) {
		b := newSec(t)
		b.vers = map[string]string{"traefik:v3.6@" + dg(2): "3.6.3", "traefik:v3.6@" + dg(1): "3.6.2"}
		u := b.mkSec(kw, mk{PageDir: b.pageDir()})
		b.eq(planText(b.snap(u, true)), plan)
		_, _, state := u.statusRow(u.lastEvals[0])
		said := state + "\n" + u.describe(u.lastEvals[0]) + "\n" + facts(u.View().New)
		for _, w := range waits {
			b.in(w, said)
		}
		return b, u
	}
	start(M{"mode": "auto"}, "!traefik 3.6.2 → 3.6.3 dans 21600",
		"encore 6 h (sécurité)", "encore 6 h (délai de sécurité)", "installation dans 6 h (délai réduit)")
	b, u := start(M{"mode": "auto", "security_policy": "alert"}, "!traefik 3.6.2 → 3.6.3 dans 259200",
		"encore 3 j (sécurité)", "encore 3 j sur 3 j", "installation dans 3 j (délai 3 j)")
	b.clock.days(1)
	b.eq(planText(b.snap(u, true)), "!traefik 3.6.2 → 3.6.3 dans 172800")
	b.eq(len(b.world.Ups), 0, "le délai normal s'applique")
	b.clock.days(2)
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 1)
}

func TestPlanned_TheNextCheckIsKnownWhileOneIsRunning(t *testing.T) {
	b, u := quietSetup(t, nil)
	t0 := b.quarter()
	b.clock.t = t0 + 40
	calendar := func(c string) string { return "TimersCalendar={ OnCalendar=" + c + " ; next_elapse=@1 }\n" }
	run := func(last int64, rest string) string {
		return fmt.Sprintf("ActiveState=active\nNextElapseUSecRealtime=\nLastTriggerUSec=@%d\n", last) + rest
	}
	every := calendar("*-*-* *:07:00")
	for name, c := range map[string]struct {
		out  string
		want pace
	}{
		"pendant la vérification":       {tick(t0), pace{t0 + 3600, 3600}},
		"vérification de plus de 2 h":   {run(t0-2*3600, every), pace{t0 + 3600, 3600}},
		"lancée à la main":              {fmt.Sprintf("ActiveState=active\nNextElapseUSecRealtime=@%d\nLastTriggerUSec=@%d\n", t0+900, t0-2700) + every, pace{t0 + 900, 3600}},
		"minuteur adapté":               {run(t0, calendar("*-*-* 03:00:00")), pace{}},
		"deux heures de départ":         {run(t0, calendar("*-*-* *:37:00")+every), pace{}},
		"trois heures de départ":        {run(t0, every+every+every), pace{}},
		"adapté, heure suivante connue": {fmt.Sprintf("ActiveState=active\nNextElapseUSecRealtime=@%d\n", t0+900) + calendar("Mon *-*-* 03:00:00"), pace{t0 + 900, 0}},
		"heure suivante dépassée":       {fmt.Sprintf("ActiveState=active\nNextElapseUSecRealtime=@%d\n", t0), pace{}},
		"minuteur arrêté":               {"ActiveState=inactive\nNextElapseUSecRealtime=\n" + fmt.Sprintf("LastTriggerUSec=@%d\n", t0) + every, pace{}},
		"jamais parti":                  {"ActiveState=active\nNextElapseUSecRealtime=\nLastTriggerUSec=\n" + every, pace{}},
		"systemd muet":                  {"", pace{}},
	} {
		b.world.Systemctl = c.out
		if _, p := u.pageTimer(); p != c.want {
			t.Errorf("%s : %+v, attendu %+v (départ %d)", name, p, c.want, t0)
		}
	}
}

func TestPlanned_TheHourIsTheOneOfACheckInTheWindow(t *testing.T) {
	b, u := quietSetup(t, nil)
	at := func(days, h, m, s int) int64 {
		n := time.Unix(b.clock.t, 0)
		return time.Date(n.Year(), n.Month(), n.Day()+days, h, m, s, 0, n.Location()).Unix()
	}
	b.clock.t = at(0, 12, 12, 30)
	c := &composer{u: u, runs: true, pace: pace{next: at(0, 13, 11, 58), every: 3600}}
	night := textutil.Window{Start: 2 * 60, End: 5 * 60, Set: true}
	for name, x := range map[string]struct {
		ready int64
		w     textutil.Window
		want  int64
	}{
		"prête":                              {at(0, 12, 0, 0), textutil.Window{}, at(0, 13, 12, 0)},
		"prête juste avant une vérification": {at(0, 17, 11, 50), textutil.Window{}, at(0, 17, 12, 0)},
		"prête au départ d'une vérification": {at(0, 17, 11, 58), textutil.Window{}, at(0, 17, 12, 0)},
		"prête juste après":                  {at(0, 17, 12, 30), textutil.Window{}, at(0, 18, 12, 0)},
		"fenêtre de nuit":                    {at(0, 12, 0, 0), night, at(1, 2, 12, 0)},
		"prête pendant la fenêtre":           {at(3, 3, 0, 0), night, at(3, 3, 12, 0)},
		"prête à la fin de la fenêtre":       {at(3, 4, 30, 0), night, at(4, 2, 12, 0)},
		"fenêtre entre deux vérifications":   {at(0, 12, 0, 0), textutil.Window{Start: 2*60 + 15, End: 2*60 + 45, Set: true}, at(1, 2, 15, 0)},
	} {
		if got := c.planned(x.ready, 0, x.w, false).at; got != x.want {
			t.Errorf("%s : %s, attendu %s", name, time.Unix(got, 0).Format("02 15:04:05"), time.Unix(x.want, 0).Format("02 15:04:05"))
		}
	}
}

// Une application n'est nommée seule que si c'est bien elle qui est mise à jour ; sinon, son service l'est aussi.
func TestPlanned_TheServiceIsNamedWhenItIsNotTheApplicationItself(t *testing.T) {
	for _, c := range []struct{ services, updated, want string }{
		{"wiki redis", "wiki", "wiki"},
		{"wiki redis", "redis", "redis"},
		{"wiki redis", "wiki redis", "wiki ; redis"},
		{"web", "web", "wiki"}, // un seul service : l'application, c'est lui
	} {
		b := newBase(t)
		b.gh["example/wiki"], b.vers = ghReply{200, []any{}, "e"}, map[string]string{}
		var svcs []M
		for _, n := range strings.Fields(c.services) {
			ref := "example.org/" + n + ":1"
			b.vers[ref+"@"+dg(1)], b.vers[ref+"@"+dg(2)] = fmt.Sprint(len(n), ".0.0"), fmt.Sprint(len(n), ".1.0")
			b.world.Add(n, "/stack/wiki", n, ref, 1, fakeworld.WithVersion(fmt.Sprint(len(n), ".0.0")))
			if strings.Contains(c.updated, n) {
				b.world.Registry[ref] = manifest(2)
			}
			svcs = append(svcs, svcN("wiki/"+n, "/stack/wiki", n, M{"mode": "auto", "stack": "wiki", "advisories": []string{"example/wiki"}}))
		}
		var got []string
		for _, e := range b.snap(b.mkPage(svcs), false).Plan {
			b.eq(e.App, "wiki", "la ligne à ouvrir")
			got = append(got, e.Name)
		}
		b.eq(strings.Join(got, " ; "), c.want, c.updated+" parmi "+c.services)
	}
}
