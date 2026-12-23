package updater

import (
	"testing"

	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/registry"
)

// twSetup : un service dont l'étiquette du compose est `tag` et dont l'image en cours porte la version `version`, avec le
// flux de releases `tags` d'un dépôt certain (écrit dans la configuration).
func twSetup(t *testing.T, tag, version string, tags ...string) (*env, *Updater) {
	t.Helper()
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:"+tag, 1, fakeworld.WithVersion(version))
	b.world.Registry["traefik:"+tag] = manifest(1) // à jour
	b.gh["traefik/traefik"] = ghReply{200, []any{}, "e"}
	rels := make([]M, len(tags))
	for i, tg := range tags {
		rels[i] = release(b.clock, tg, "")
	}
	b.releasesOf("traefik/traefik", "r", rels...)
	u := b.make([]M{svc(M{"advisories": []string{"traefik/traefik"}, "release_notes": true})})
	return b, u
}

func (b *env) tagWatch(u *Updater) TagWatch {
	b.t.Helper()
	b.eq(b.cycle(u, false), 0, b.logtext())
	return u.lastEvals[0].TagWatch
}

func TestTagForm(t *testing.T) {
	for tag, want := range map[string]string{"v1.8.1": registry.TagFull, "1.8.1": registry.TagFull, "0.21.2-alpine": registry.TagFull,
		"v3.6": registry.TagMinor, "18-alpine": registry.TagMajor, "3": registry.TagMajor, "v3": registry.TagMajor,
		"latest": "", "main": "", "stable": "", "alpine": "", "1.2.3.4": ""} {
		if got := registry.TagForm(tag); got != want {
			t.Errorf("TagForm(%q) = %q, attendu %q", tag, got, want)
		}
	}
}

// Étiquette complète : elle ne bougera jamais, la version stable la plus récente est à choisir à la main.
func TestTagWatch_AFullTagNeverMovesSoANewerStableReleaseIsFlagged(t *testing.T) {
	b, u := twSetup(t, "v1.8.1", "v1.8.1", "v1.8.2", "v1.8.3", "v1.8.1", "v1.8.0") // le flux n'est pas rangé : on garde la plus haute
	w := b.tagWatch(u)
	b.ok(w.Stale != nil, "étiquette à changer")
	b.eq(w.Stale.Tag, "v1.8.3")
	b.eq(w.Stale.URL, "https://github.com/traefik/traefik/releases/tag/v1.8.3")
	b.ok(w.Stale.Pub > 0, "date de la release")
	b.eq(w.Major == nil, true)
	b.eq(len(b.posts), 0, "aucune notification")
	b.eq(len(b.world.Ups), 0)
}

func TestTagWatch_NothingWhenTheTagIsTheLatestStableRelease(t *testing.T) {
	b, u := twSetup(t, "v1.8.1", "v1.8.1", "v1.8.1", "v1.8.0")
	w := b.tagWatch(u)
	b.eq(w, TagWatch{})
	// pré-versions, brouillons, étiquettes illisibles et plus anciennes ne comptent pas
	b2, u2 := twSetup(t, "v1.8.1", "v1.8.1", "v2.0.0-rc1", "nightly", "v1.8.1")
	b2.ghRel["traefik/traefik"] = ghReply{200, []any{release(b2.clock, "v2.0.0", "", relPre()), release(b2.clock, "v1.9.0", "", relDraft()),
		release(b2.clock, "v1.8.2-rc1", ""), release(b2.clock, "v1.8.1", "")}, "r2"}
	b2.eq(b2.tagWatch(u2), TagWatch{})
}

// Un flux deviné pourrait annoncer le contraire de la vérité : seul un dépôt certain parle.
func TestTagWatch_OnlyACertainRepoSpeaks(t *testing.T) {
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v1.8.1", 1, fakeworld.WithVersion("v1.8.1"))
	b.world.Registry["traefik:v1.8.1"] = manifest(1)
	b.releasesOf("traefik/traefik", "r", release(b.clock, "v1.8.3", ""))
	// dépôt seulement donné pour les notes, ni écrit dans la configuration ni détecté certain
	u := b.make([]M{svc(M{"release_notes": true, "release_notes_repos": []string{"traefik/traefik"}})})
	b.eq(b.tagWatch(u), TagWatch{})
	// notes éteintes : le flux n'est pas lu
	b2, _ := twSetup(t, "v1.8.1", "v1.8.1", "v1.8.3")
	u2 := b2.make([]M{svc(M{"advisories": []string{"traefik/traefik"}, "release_notes": false})})
	b2.eq(b2.tagWatch(u2), TagWatch{})
	for _, c := range b2.ghCalls {
		b2.notIn("/releases", c.url)
	}
}

// Étiquette N ou X.Y : elle suit sa branche ; seule une MAJEURE plus récente lui échappe.
func TestTagWatch_AMajorReleaseIsFlaggedForABranchTag(t *testing.T) {
	for _, tag := range []string{"v3.6", "v3", "3.6", "3"} {
		b, u := twSetup(t, tag, "v3.6.2", "v4.0.0", "v4.0.1", "v3.7.0", "v3.6.5", "v3.6.2")
		w := b.tagWatch(u)
		b.ok(w.Major != nil, tag)
		b.eq(w.Major.Tag, "v4.0.1", tag+" : la plus récente des majeures")
		b.eq(w.Major.URL, "https://github.com/traefik/traefik/releases/tag/v4.0.1")
		b.eq(w.Stale == nil, true, tag)
	}
	// une version de la même majeure, même plus récente, n'est pas une majeure
	b, u := twSetup(t, "v3.6", "v3.6.2", "v3.9.0", "v3.6.5")
	b.eq(b.tagWatch(u), TagWatch{})
	// et une majeure plus ancienne non plus
	b2, u2 := twSetup(t, "v3", "v3.6.2", "v2.45.1")
	b2.eq(b2.tagWatch(u2), TagWatch{})
}

func TestTagWatch_AFloatingTagTakesEverythingSoThereIsNothingToSay(t *testing.T) {
	for _, tag := range []string{"latest", "main", "stable"} {
		b, u := twSetup(t, tag, "v3.6.2", "v4.0.0", "v3.7.0")
		b.eq(b.tagWatch(u), TagWatch{}, tag)
	}
}

func TestTagWatch_NeedsAReadableCurrentVersionAndAnActiveService(t *testing.T) {
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:3", 1) // étiquette N, aucune version lisible dans l'image
	b.world.Registry["traefik:3"] = manifest(1)
	b.gh["traefik/traefik"] = ghReply{200, []any{}, "e"}
	b.releasesOf("traefik/traefik", "r", release(b.clock, "v4.0.0", ""))
	u := b.make([]M{svc(M{"advisories": []string{"traefik/traefik"}, "release_notes": true})})
	b.eq(b.tagWatch(u), TagWatch{})
	// en pause : rien
	b2, u2 := twSetup(t, "v1.8.1", "v1.8.1", "v1.8.3")
	b2.hold(u2, true, "traefik")
	b2.eq(b2.tagWatch(u2), TagWatch{})
}
