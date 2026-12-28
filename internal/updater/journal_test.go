package updater

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/state"
)

// newJ : un service Traefik en 3.6.2, une version 3.6.3 prête, appliquée sans délai.
func newJ(t *testing.T, settings M) (*env, *Updater) {
	t.Helper()
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	b.newRemote(2)
	b.world.DigestVersions[dg(2)] = "3.6.3"
	s := M{"default_cooldown": "0"}
	for k, v := range settings {
		s[k] = v
	}
	return b, b.make([]M{svc(nil)}, mk{Settings: s})
}

func (b *env) journal(u *Updater) []state.JournalEntry { return u.state.JournalOf("traefik") }

func TestJournal_ASuccessfulUpdateIsRecordedWithImagesAndDigests(t *testing.T) {
	b, u := newJ(t, nil)
	b.eq(b.cycle(u, true), 0)
	j := b.journal(u)
	b.eq(len(j), 1, b.logtext())
	e := j[0]
	b.eq(e.Type, state.JournalDone)
	b.eq(e.Name, "traefik")
	b.eq(e.At, b.clock.t)
	b.eq(e.From, "3.6.2")
	b.eq(e.To, "3.6.3")
	b.eq(e.FromID, "id-traefik-old", "image précédente : identifiant")
	b.eq(e.FromDigest, dg(1), "image précédente : empreinte du registre")
	b.eq(e.ToID, id(2), "image installée : identifiant du conteneur recréé")
	b.eq(e.ToDigest, dg(2), "image installée : empreinte du registre")
	b.eq(e.Container, "traefik")
	b.eq(e.Ref, "traefik:v3.6")
	b.in("vérifié", e.Text)
	b.eq(e.Intact, false)
	b.eq(u.state.Seen["traefik"], id(2), "l'image en cours est retenue : pas de faux « hors outil » au passage suivant")
	// l'état écrit sur le disque porte le journal
	s, err := state.Load(b.statePath)
	if err != nil {
		t.Fatal(err)
	}
	b.eq(len(s.JournalOf("traefik")), 1)
}

func TestJournal_AFailedUpdateIsRecordedWithItsReason(t *testing.T) {
	// la vérification échoue : le conteneur boucle
	b, u := newJ(t, nil)
	b.world.Restarting[id(2)] = true
	b.eq(b.cycle(u, true), 1)
	j := b.journal(u)
	b.eq(len(j), 1)
	b.eq(j[0].Type, state.JournalFailed)
	b.eq(j[0].From, "3.6.2")
	b.eq(j[0].To, "3.6.3")
	b.eq(j[0].ToID, id(2), "le conteneur tourne avec la nouvelle image : retour possible")
	b.in("restarting", j[0].Text)
	b.eq(j[0].Intact, false)
	b.eq(u.state.Seen["traefik"], id(2))

	// compose up lui-même échoue
	b2, u2 := newJ(t, nil)
	b2.world.FailUp[id(2)] = true
	b2.eq(b2.cycle(u2, true), 1)
	e := b2.journal(u2)[0]
	b2.eq(e.Type, state.JournalFailed)
	b2.in("docker compose up a échoué", e.Text)
	b2.ok(e.ToID != "", "l'image du conteneur est lue même quand up a échoué")
}

func TestJournal_APullOrTagFailureChangedNothingAndSaysSo(t *testing.T) {
	b, u := newJ(t, nil)
	b.world.FailPull[dg(2)] = true
	b.eq(b.cycle(u, true), 1)
	j := b.journal(u)
	b.eq(len(j), 1)
	b.eq(j[0].Type, state.JournalFailed)
	b.eq(j[0].Intact, true, "rien n'a été modifié")
	b.in("téléchargement impossible", j[0].Text)
	b.eq(j[0].ToID, "")
}

func TestJournal_UntouchedMembersOfAGroupAreRecordedAsIntact(t *testing.T) {
	b := newBase(t)
	u := b.make(b.stack(3), mk{Settings: M{"default_cooldown": "0"}})
	b.world.FailUp[id(2)] = true
	b.eq(b.cycle(u, true), 1)
	b.eq(len(u.state.JournalOf("migrate")), 1)
	b.eq(u.state.JournalOf("migrate")[0].Intact, false)
	for _, n := range []string{"web", "admin"} {
		j := u.state.JournalOf(n)
		b.eq(len(j), 1, n)
		b.eq(j[0].Intact, true, n+" n'a pas été touché")
	}
	b.in("sudo dockbump revert migrate web admin", b.allPosts(), "le retour se demande pour toute l'unité")
}

func TestJournal_NothingIsWrittenInASimulation(t *testing.T) {
	b, u := newJ(t, nil)
	b.world.Dry = true
	dry := b.make([]M{svc(nil)}, mk{Settings: M{"default_cooldown": "0"}, Dry: true, NoSave: true})
	_ = u
	b.eq(b.cycle(dry, true), 0)
	b.eq(len(dry.state.Journal), 0)
	b.eq(len(dry.state.Seen), 0)
}

// Une image qui change sans que l'outil l'ait appliquée (Watchtower, compose à la main) est notée « hors-outil » ; ce que
// l'outil fait lui-même ne l'est jamais.
func TestJournal_AChangeMadeOutsideTheToolIsNoted(t *testing.T) {
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	b.newRemote(1) // à jour
	u := b.make([]M{svc(nil)})
	b.eq(b.cycle(u, false), 0)
	b.eq(len(b.journal(u)), 0, "le premier passage n'a rien à comparer")
	b.eq(u.state.Seen["traefik"], "id-traefik-old")
	b.eq(b.cycle(u, false), 0)
	b.eq(len(b.journal(u)), 0, "même image : rien")

	// un autre outil recrée le conteneur avec une nouvelle image (3.6.9)
	b.world.Images["id-outside"] = []string{"traefik@" + dg(3)}
	b.world.Labels["id-outside"] = map[string]any{"org.opencontainers.image.version": "3.6.9"}
	b.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}].ImageID = "id-outside"
	b.newRemote(3)
	b.clock.days(1)
	b.eq(b.cycle(u, false), 0)
	j := b.journal(u)
	b.eq(len(j), 1)
	b.eq(j[0].Type, state.JournalOutside)
	b.eq(j[0].Text, "nouvelle image 3.6.9, hors dockbump")
	b.eq(j[0].To, "3.6.9")
	b.eq(j[0].FromID, "id-traefik-old")
	b.eq(j[0].ToID, "id-outside")
	b.eq(u.state.Seen["traefik"], "id-outside")
	b.eq(b.cycle(u, false), 0)
	b.eq(len(b.journal(u)), 1, "noté une seule fois")
}

func TestJournal_TheToolsOwnUpdateIsNeverNotedAsOutside(t *testing.T) {
	b, u := newJ(t, nil)
	b.eq(b.cycle(u, true), 0) // met à jour : l'image change, c'est l'outil
	b.clock.days(1)
	b.eq(b.cycle(u, false), 0)
	b.eq(b.cycle(u, true), 0)
	for _, e := range b.journal(u) {
		b.ok(e.Type != state.JournalOutside, "faux « hors outil » : "+e.Text)
	}
	b.eq(len(b.journal(u)), 1)
}

func TestJournal_AFailedUpdateIsNeverNotedAsOutsideAtTheNextPass(t *testing.T) {
	b, u := newJ(t, nil)
	b.world.Restarting[id(2)] = true
	b.eq(b.cycle(u, true), 1)
	b.clock.days(1)
	b.cycle(u, false)
	for _, e := range b.journal(u) {
		b.ok(e.Type != state.JournalOutside, "faux « hors outil » : "+e.Text)
	}
}

// Le texte d'une sortie de commande (hostile : très long, contrôles, mentions) reste borné et nettoyé dans le journal.
func TestJournal_TextFromOutsideIsBoundedAndCleaned(t *testing.T) {
	b, u := newJ(t, nil)
	orig := b.world.Run
	u.run = wrapRunner{b.world, func(argv []string, mutating bool, timeout time.Duration) dockerx.Result {
		if argv[0] == "docker" && argv[1] == "compose" && contains(argv, "up") {
			return dockerx.Result{RC: 1, Err: "\x1b[31m@everyone\x00 " + strings.Repeat("é", 2000)}
		}
		return orig(argv, mutating, timeout)
	}}
	b.cycle(u, true)
	e := b.journal(u)[0]
	b.ok(utf8.RuneCountInString(e.Text) <= 300 && !strings.ContainsAny(e.Text, "\x00\x1b") && utf8.ValidString(e.Text), e.Text)
	b.in("docker compose up a échoué", e.Text)
}

func TestJournal_UnreadableSeenForRemovedServicesAreForgotten(t *testing.T) {
	b, u := newJ(t, nil)
	u.state.Seen["gone"] = "id-x"
	b.eq(b.cycle(u, true), 0)
	_, found := u.state.Seen["gone"]
	b.eq(found, false)
}
