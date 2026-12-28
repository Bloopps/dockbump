package updater

import (
	"os"
	"strings"
	"testing"
)

// « Ne rien faire » : ni version, ni avis, ni note de release annoncés. Rien n'est noté comme annoncé : tout part le jour où
// le service change de mode.
func TestQuiet_ManualIsNeverAnnouncedAndNothingIsLostOnModeChange(t *testing.T) {
	setup := func(mode string, b *env) *Updater {
		return b.mkRel(rel{version: "v3.6.2", svc: M{"mode": mode, "advisories": []string{"traefik/traefik"}}})
	}
	b := newRel(t)
	b.newRemote(2)
	b.gh["traefik/traefik"] = ghReply{200, b.advs(), "a"}
	b.releases("e1", release(b.clock, "v3.7.14", "CVE-2026-1111"), release(b.clock, "v3.7.15", "improved security"))
	u := setup("manual", b)
	b.cycle(u, true)
	b.eq(len(b.posts), 0, b.posted())
	b.eq(len(b.world.Ups), 0)
	b.in("CVE-2026-1111", b.logtext(), "le journal, lui, dit tout")
	b.ok(len(u.View().New) == 1, "check la montre toujours")
	b.clock.days(1)
	b.cycle(setup("notify", b), true)
	b.eq(len(b.posts), 1)
	for _, want := range []string{"CVE-2026-1111", "GHSA-", "Nouvelles versions disponibles", "La sécurité est mentionnée"} {
		b.in(want, b.posted())
	}
}

// Sans adresse de notification, rien n'est noté comme annoncé : après set-webhook, tout part.
func TestQuiet_WithoutWebhookNothingIsMarkedAnnounced(t *testing.T) {
	b := newRel(t)
	b.newRemote(2)
	b.releases("e1", release(b.clock, "v3.7.14", "CVE-2026-1111"))
	url, err := os.ReadFile(b.urlFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b.urlFile); err != nil {
		t.Fatal(err)
	}
	kw := rel{svc: M{"mode": "notify"}}
	b.cycle(b.mkRel(kw), true)
	b.eq(len(b.posts), 0)
	if err := os.WriteFile(b.urlFile, url, 0o600); err != nil {
		t.Fatal(err)
	}
	b.clock.days(1)
	b.cycle(b.mkRel(kw), true)
	b.eq(len(b.posts), 1)
	b.in("CVE-2026-1111", b.posted())
	b.in("Nouvelles versions disponibles", b.posted())
}

// Une étiquette complète dépassée par une release n'est pas « à jour » : elle est dans les nouvelles versions.
func TestView_AFixedTagWithANewerReleaseIsNotUpToDate(t *testing.T) {
	b, u := twSetup(t, "1.32.0-alpine", "1.32.0", "1.33.0", "1.32.0")
	b.cycle(u, false)
	v := u.View()
	b.eq(len(v.UpToDate), 0)
	b.eq(len(v.New), 1)
	b.in("1.32.0 → 1.33.0", v.New[0].Text)
	b.in("« 1.32.0-alpine » n'évoluera plus", v.New[0].Text)
	b2, u2 := twSetup(t, "1.32.0-alpine", "1.32.0", "1.32.0")
	b2.cycle(u2, false)
	b2.eq(len(u2.View().UpToDate), 1, "la dernière release : à jour")
}

func TestJoinCapped(t *testing.T) {
	items := strings.Split("abcdef", "")
	for n, want := range map[int]string{6: "a, b, c, d, e et f", 5: "a, b, c, d, e et 1 autre", 2: "a, b et 4 autres"} {
		if got := joinCapped(items, n); got != want {
			t.Errorf("%d : %q, attendu %q", n, got, want)
		}
	}
}

// Le nom d'une pile suffit quand elle n'a qu'un service, ou un seul groupe ; sinon il faut dire lequel.
func TestRevert_AStackNameIsEnoughWhenItLeavesNoDoubt(t *testing.T) {
	b := newBase(t)
	u := b.make(b.stack(2), mk{Settings: M{"default_cooldown": "0"}})
	b.eq(b.cycle(u, true), 0)
	for _, s := range u.cfg.Services {
		s.Stack = "boutique"
	}
	rc, err := u.RevertCmd([]string{"boutique"}, nil)
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	b.eq(ups(b.world)[2:], []string{"migrate", "web"})
	b.refused(u, "inconnu : autre", "autre")

	b2 := newBase(t)
	u2 := b2.make(b2.manualStack([]string{"p", "q"}, nil), mk{Settings: M{"default_cooldown": "0"}})
	b2.eq(b2.cycle(u2, true), 0)
	for _, s := range u2.cfg.Services {
		s.Stack = "deux"
	}
	b2.refused(u2, "deux a plusieurs services. Indiquez lequel : p, q", "deux")
}
