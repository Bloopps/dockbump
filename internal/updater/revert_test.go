package updater

import (
	"slices"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/state"
)

// updated : un service mis à jour par l'outil (3.6.2 → 3.6.3). cleanup vrai : l'image précédente est supprimée après le
// succès, comme par défaut.
func updated(t *testing.T, cleanup bool) (*env, *Updater) {
	t.Helper()
	b, u := newJ(t, M{"cleanup": cleanup})
	b.eq(b.cycle(u, true), 0)
	b.posts = nil
	return b, u
}

func (b *env) revert(u *Updater, ask func(string) bool, names ...string) (int, error) {
	b.t.Helper()
	if len(names) == 0 {
		names = []string{"traefik"}
	}
	return u.RevertCmd(names, ask)
}

// pulls : les arguments des `docker pull` faits depuis l'indice n.
func (b *env) pullsSince(n int) [][]string {
	var out [][]string
	for _, c := range b.world.Calls[n:] {
		if len(c) > 1 && c[0] == "docker" && c[1] == "pull" {
			out = append(out, c)
		}
	}
	return out
}

func (b *env) upCommands() [][]string {
	var out [][]string
	for _, c := range b.world.Calls {
		if len(c) > 2 && c[0] == "docker" && c[1] == "compose" && slices.Contains(c, "up") {
			out = append(out, c)
		}
	}
	return out
}

// ── ce que revert fait ──────────────────────────────────────────────────────

// L'image précédente a été supprimée par le nettoyage : elle est retirée par son EMPREINTE, jamais par une étiquette.
func TestRevert_PullsThePreviousDigestWhenTheImageIsGone(t *testing.T) {
	b, u := updated(t, true)
	b.ok(slices.Contains(b.world.Removed, "id-traefik-old"), "le nettoyage a supprimé l'ancienne image")
	mark := len(b.world.Calls)
	rc, err := b.revert(u, nil)
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	b.eq(b.pullsSince(mark), [][]string{{"docker", "pull", "traefik@" + dg(1)}})
	for _, c := range b.pullsSince(mark) {
		b.ok(strings.Contains(c[2], "@sha256:"), "jamais une étiquette")
	}
	b.eq(b.cmds("docker", "tag")[len(b.cmds("docker", "tag"))-1], []string{"docker", "tag", "traefik@" + dg(1), "traefik:v3.6"})
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(1), "le conteneur tourne avec l'ancienne image")
}

// L'image précédente est encore là (garder_ancienne_image) : rien n'est téléchargé, on la reprend par son identifiant.
func TestRevert_ReusesThePreviousImageWhenItIsStillOnDisk(t *testing.T) {
	b, u := updated(t, false)
	mark := len(b.world.Calls)
	rc, err := b.revert(u, nil)
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	b.eq(len(b.pullsSince(mark)), 0)
	tags := b.cmds("docker", "tag")
	b.eq(tags[len(tags)-1], []string{"docker", "tag", "id-traefik-old", "traefik:v3.6"})
	b.eq(b.containerImage("/stack/traefik", "traefik"), "id-traefik-old")
}

// La commande `up` est exactement celle d'une mise à jour : même projet, mêmes fichiers, mêmes options.
func TestRevert_UpCommandIsTheSameAsApplys(t *testing.T) {
	b, u := updated(t, true)
	b.eq(len(b.upCommands()), 1)
	rc, _ := b.revert(u, nil)
	b.eq(rc, 0)
	ups := b.upCommands()
	b.eq(len(ups), 2)
	b.eq(ups[1], ups[0])
	b.ok(slices.Contains(ups[1], "--no-deps") && slices.Contains(ups[1], "--pull") && slices.Contains(ups[1], "never") && slices.Contains(ups[1], "--wait"), "options de apply")
	b.eq(ups[1][len(ups[1])-1], "traefik", "le seul service")
}

func TestRevert_RecordsTheReturnTellsAndRemembersTheImage(t *testing.T) {
	b, u := updated(t, true)
	b.clock.days(1)
	rc, _ := b.revert(u, nil)
	b.eq(rc, 0, b.logtext())
	j := b.journal(u)
	b.eq(len(j), 2)
	e := j[1]
	b.eq(e.Type, state.JournalBack)
	b.eq(e.From, "3.6.3", "version quittée")
	b.eq(e.To, "3.6.2", "version retrouvée")
	b.eq(e.FromDigest, dg(2))
	b.eq(e.ToDigest, dg(1))
	b.eq(e.FromID, id(2))
	b.eq(e.ToID, id(1))
	b.eq(e.Failed, false)
	b.in("vérifié", e.Text)
	b.eq(u.state.Seen["traefik"], id(1), "pas de faux « hors outil » ensuite")
	// une seule ligne de notification
	b.eq(len(b.posts), 1)
	c := b.posted()
	b.in("retour à 3.6.2", c)
	b.eq(strings.Count(c, "retour à"), 1, "une seule ligne")
	// et la sauvegarde de l'état
	s, err := state.Load(b.statePath)
	if err != nil {
		t.Fatal(err)
	}
	b.eq(len(s.JournalOf("traefik")), 2)
	// pas de faux « hors outil » au passage suivant
	b.cycle(u, false)
	for _, x := range b.journal(u) {
		b.ok(x.Type != state.JournalOutside, x.Text)
	}
}

func TestRevert_AsksForConfirmationAndNothingIsDoneWithoutIt(t *testing.T) {
	b, u := updated(t, true)
	mark := len(b.world.Calls)
	var asked []string
	rc, err := b.revert(u, func(q string) bool { asked = append(asked, q); return false })
	b.eq(err, nil)
	b.eq(rc, 1)
	b.eq(asked, []string{"Revenir à 3.6.2 ?"})
	b.eq(len(b.world.Calls[mark:]) > 0, true) // lectures seulement
	for _, c := range b.world.Calls[mark:] {
		b.ok(!(len(c) > 1 && (c[1] == "pull" || c[1] == "tag" || slices.Contains(c, "up"))), "rien ne doit être modifié : "+strings.Join(c, " "))
	}
	b.eq(len(b.journal(u)), 1)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(2))
	// le résumé et l'avertissement unique sont dits avant la question
	b.in("traefik : 3.6.3 → 3.6.2", b.logtext())
	b.in("si 3.6.3 a converti ses données, 3.6.2 pourrait ne plus les lire", b.logtext())
	// confirmé
	rc, _ = b.revert(u, func(string) bool { return true })
	b.eq(rc, 0)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(1))
}

func TestRevert_DryRunChangesNothing(t *testing.T) {
	b, u := updated(t, true)
	b.world.Dry = true
	dry := b.make([]M{svc(nil)}, mk{Settings: M{"default_cooldown": "0"}, Dry: true, NoSave: true})
	dry.state = u.state
	mark := len(b.world.Calls)
	rc, err := b.revert(dry, func(string) bool { t.Error("pas de question en simulation"); return true })
	b.eq(err, nil)
	b.eq(rc, 0)
	b.in("Simulation", b.logtext())
	for _, c := range b.world.Calls[mark:] {
		b.ok(!(len(c) > 1 && (c[1] == "pull" || c[1] == "tag" || slices.Contains(c, "up"))), strings.Join(c, " "))
	}
}

// ── refus : rien n'est fait ─────────────────────────────────────────────────

func (b *env) refused(u *Updater, want string, names ...string) {
	b.t.Helper()
	mark := len(b.world.Calls)
	rc, err := b.revert(u, func(string) bool { b.t.Error("la question ne doit pas être posée"); return true }, names...)
	if err == nil || rc != 0 || !strings.Contains(err.Error(), want) {
		b.t.Fatalf("refus attendu (%q) : rc=%d err=%v", want, rc, err)
	}
	for _, c := range b.world.Calls[mark:] {
		if len(c) > 1 && (c[1] == "pull" || c[1] == "tag" || slices.Contains(c, "up")) {
			b.t.Fatalf("une commande qui modifie a été lancée malgré le refus : %v", c)
		}
	}
}

func TestRevert_RefusesAnUnknownServiceAndNothingInTheJournal(t *testing.T) {
	b, u := updated(t, true)
	b.refused(u, "inconnu : nope", "nope")
	b2 := newBase(t)
	b2.traefik()
	b2.newRemote(1)
	u2 := b2.make([]M{svc(nil)})
	b2.refused(u2, "aucune mise à jour faite par dockbump")
}

func TestRevert_RefusesWhenTheImageChangedSinceTheUpdate(t *testing.T) {
	b, u := updated(t, true)
	// quelqu'un a recréé le conteneur avec une autre image
	b.world.Images["id-other"] = []string{"traefik@" + dg(5)}
	b.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}].ImageID = "id-other"
	b.refused(u, "l'image a changé depuis le "+dayMonth(b.journal(u)[0].At))
	// un changement hors outil, déjà noté, le dit aussi
	b.cycle(u, false)
	b.refused(u, "l'image a changé depuis le")
}

func TestRevert_RefusesAfterAReturnAndForTooOldUpdates(t *testing.T) {
	b, u := updated(t, true)
	rc, _ := b.revert(u, nil)
	b.eq(rc, 0)
	b.refused(u, "déjà revenu à 3.6.2")

	b2, u2 := updated(t, true)
	b2.clock.days(31)
	b2.refused(u2, "plus de 30 jours")
}

func TestRevert_RefusesWhenTheComposeNowNamesAnotherImage(t *testing.T) {
	b, u := updated(t, true)
	b.world.Compose["/stack/traefik"]["traefik"] = "traefik:v3.7"
	b.world.Tags["traefik:v3.7"] = id(2)
	b.refused(u, "l'image indiquée dans le fichier compose a changé")
}

func TestRevert_RefusesAPausedServiceAStoppedContainerAndALostPreviousImage(t *testing.T) {
	b, u := updated(t, true)
	b.hold(u, true, "traefik")
	b.refused(u, "en pause")
	b.hold(u, false, "traefik")
	b.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}].Status = "exited"
	b.refused(u, "conteneur arrêté (exited)")
	b.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}].Status = "running"
	// l'image est supprimée et l'empreinte n'a jamais été gardée
	for i := range u.state.Journal {
		u.state.Journal[i].FromDigest = ""
	}
	b.refused(u, "n'est plus disponible")
}

func TestRevert_WhatAFailedUpdateDidNotChangeCannotBeUndone(t *testing.T) {
	b, u := newJ(t, nil)
	b.world.FailPull[dg(2)] = true
	b.cycle(u, true)
	b.refused(u, "rien modifié")
}

// ── échecs du retour ────────────────────────────────────────────────────────

func TestRevert_AFailedVerificationAlertsAndStops(t *testing.T) {
	b, u := updated(t, true)
	b.world.Restarting[id(1)] = true // l'ancienne image reboucle aussi
	rc, err := b.revert(u, nil)
	b.eq(err, nil)
	b.eq(rc, 1)
	b.eq(len(b.upCommands()), 2, "un seul essai, rien d'autre")
	j := b.journal(u)
	b.eq(len(j), 2)
	b.eq(j[1].Type, state.JournalBack)
	b.eq(j[1].Failed, true)
	b.in("restarting", j[1].Text)
	c := b.posted()
	b.in("Retour impossible", c)
	b.in("Une intervention manuelle est nécessaire", c)
	// l'empreinte quittée reste « déjà tentée » : le retour est voulu
	b.eq(u.state.Get("traefik:v3.6").Failed, true)
}

func TestRevert_ARefusedPullChangesNothingAndSaysSo(t *testing.T) {
	b, u := updated(t, true)
	b.world.FailPull[dg(1)] = true
	mark := len(b.world.Calls)
	rc, _ := b.revert(u, nil)
	b.eq(rc, 1)
	for _, c := range b.world.Calls[mark:] {
		b.ok(!(len(c) > 1 && (c[1] == "tag" || slices.Contains(c, "up"))), "rien d'autre n'est essayé : "+strings.Join(c, " "))
	}
	j := b.journal(u)
	b.eq(j[len(j)-1].Failed, true)
	b.eq(j[len(j)-1].Intact, true)
	b.in("Retour impossible", b.posted())
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(2))
	// une mise à jour intacte et un retour raté ne ferment pas la porte : on peut réessayer
	b.world.FailPull[dg(1)] = false
	rc, _ = b.revert(u, nil)
	b.eq(rc, 0, b.logtext())
}

// ── après le retour ─────────────────────────────────────────────────────────

// Même en mode auto, le passage suivant ne réinstalle pas l'empreinte quittée ; une empreinte plus récente est installée.
func TestRevert_NextAutoPassSkipsTheLeftDigestButTakesANewerOne(t *testing.T) {
	b, u := updated(t, true)
	rc, _ := b.revert(u, nil)
	b.eq(rc, 0)
	upsBefore := len(b.upCommands())
	b.clock.days(1)
	u2 := b.make([]M{svc(nil)}, mk{Settings: M{"default_cooldown": "0", "cleanup": true}})
	b.eq(b.cycle(u2, true), 0)
	b.eq(len(b.upCommands()), upsBefore, "la version quittée n'est pas réinstallée")
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(1))
	b.eq(len(u2.View().New), 1)
	b.in("refusée par votre retour en arrière", u2.View().New[0].Text)
	b.notIn("sans succès", u2.View().New[0].Text)
	// une version plus récente sort : elle est installée
	b.newRemote(3)
	b.world.DigestVersions[dg(3)] = "3.6.4"
	b.clock.days(1)
	u3 := b.make([]M{svc(nil)}, mk{Settings: M{"default_cooldown": "0", "cleanup": true}})
	b.eq(b.cycle(u3, true), 0)
	b.eq(len(b.upCommands()), upsBefore+1)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(3))
	// `now` peut toujours forcer la version quittée
	b.newRemote(2)
	b.clock.days(1)
	u4 := b.make([]M{svc(nil)}, mk{Settings: M{"default_cooldown": "0", "cleanup": true}})
	b.eq(b.nowCmd(u4, true, "traefik"), 0)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(2))
}

// ── groupes ─────────────────────────────────────────────────────────────────

func TestRevert_AGroupIsRevertedAsAWholeAndNeverPartly(t *testing.T) {
	b := newBase(t)
	u := b.make(b.stack(2), mk{Settings: M{"default_cooldown": "0"}})
	b.eq(b.cycle(u, true), 0)
	b.refused(u, "Les services migrate, web utilisent la même image et reviennent en arrière ensemble", "migrate")
	rc, err := u.RevertCmd([]string{"web", "migrate"}, nil)
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	b.eq(ups(b.world)[2:], []string{"migrate", "web"}, "dans l'ordre du fichier")
	b.eq(len(u.state.JournalOf("web")), 2)
}

func TestRevert_TwoUnrelatedServicesAreRefused(t *testing.T) {
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1)
	b.world.Add("other", "/stack/other", "other", "ghcr.io/example/other:1", 1)
	b.newRemote(2)
	b.world.Registry["ghcr.io/example/other:1"] = manifest(2)
	u := b.make([]M{svc(nil), svcN("other", "/stack/other", "", nil)}, mk{Settings: M{"default_cooldown": "0"}})
	b.eq(b.cycle(u, true), 0)
	b.refused(u, "ne se mettent pas à jour ensemble", "traefik", "other")
}

func TestRevert_AMemberNeverTouchedIsSkippedNotRefused(t *testing.T) {
	b := newBase(t)
	u := b.make(b.stack(3), mk{Settings: M{"default_cooldown": "0"}})
	b.world.FailUp[id(2)] = true
	b.eq(b.cycle(u, true), 1) // migrate échoue ; web et admin ne sont pas touchés
	b.world.FailUp[id(2)] = false
	rc, err := u.RevertCmd([]string{"migrate", "web", "admin"}, nil)
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	b.eq(ups(b.world), []string{"migrate", "migrate"}, "seul le service touché est relancé")
}
