package updater

import (
	"errors"
	"strings"
	"testing"
)

// newDigestSec : Traefik en `v3.6` (étiquette flottante), image SANS étiquette de version ; un avis touche < 3.6.3.
func newDigestSec(t *testing.T) *env {
	b := newBase(t)
	b.traefik()
	b.newRemote(2)
	b.gh["traefik/traefik"] = ghReply{200, b.advs(), "etag-1"}
	b.vers = map[string]string{}
	return b
}

// Les deux versions viennent du registre : correctif confirmé et accéléré SANS télécharger la candidate pour la lire.
func TestDigestVersion_FastTrackWithoutPullingTheCandidate(t *testing.T) {
	b := newDigestSec(t)
	b.vers["traefik:v3.6@"+dg(1)] = "v3.6.2"
	b.vers["traefik:v3.6@"+dg(2)] = "v3.6.3"
	u := b.mkSec(nil)
	b.cycle(u, true)
	b.in("Correctif de sécurité détecté", b.posted())
	b.eq(len(b.cmds("docker", "pull")), 0, "la candidate n'est pas téléchargée pour lire sa version")
	b.in("version v3.6.3 retrouvée par empreinte", b.logtext())
	b.clock.days(7.0 / 24) // 7 h : moins que 3 jours, plus que le délai de sécurité
	b.eq(b.cycle(u, true), 0)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(2))
	b.in("traefik : v3.6.2 → v3.6.3", b.posted())
}

// Candidate introuvable par empreinte et sans étiquette après téléchargement : jamais d'accélération.
func TestDigestVersion_UnknownCandidateIsNotAccelerated(t *testing.T) {
	b := newDigestSec(t)
	b.vers["traefik:v3.6@"+dg(1)] = "v3.6.2"
	u := b.mkSec(nil)
	b.cycle(u, true)
	b.in("sa version est inconnue : le délai normal s'applique", b.posted())
	b.eq(len(b.cmds("docker", "pull")), 1, "repli : téléchargement pour lire l'étiquette")
	b.clock.days(7.0 / 24)
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 0, "délai normal de 3 jours")
}

// Version en cours inconnue partout : l'avis devient une alerte « à vérifier », rien n'est accéléré.
func TestDigestVersion_UnknownCurrentVersionAlerts(t *testing.T) {
	b := newDigestSec(t)
	b.vers["traefik:v3.6@"+dg(2)] = "v3.6.3"
	u := b.mkSec(nil)
	b.cycle(u, true)
	b.in("La version installée est inconnue", b.posted())
	b.clock.days(7.0 / 24)
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 0)
}

// Le nom de l'étiquette (« v3.6.2 ») donne la version en cours seulement si l'image en cours est à jour.
func TestDigestVersion_TagNameGivesCurrentVersionOnlyWhenUpToDate(t *testing.T) {
	t.Run("à jour", func(t *testing.T) {
		b := newBase(t)
		b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6.2", 1)
		b.gh["traefik/traefik"] = ghReply{200, b.advs(), "etag-1"}
		b.cycle(b.mkSec(nil), true)
		b.in("Faille de sécurité sans correctif : traefik 3.6.2", b.posted())
	})
	t.Run("compose passé à v3.6.3, conteneur pas encore recréé", func(t *testing.T) {
		b := newBase(t)
		b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6.3", 1)
		b.world.Registry["traefik:v3.6.3"] = manifest(2)
		b.gh["traefik/traefik"] = ghReply{200, b.advs(), "etag-1"}
		b.cycle(b.mkSec(nil), true)
		// l'image en cours n'est PAS forcément 3.6.3 : la version reste inconnue, l'avis est à vérifier
		b.in("La version installée est inconnue", b.posted())
	})
}

// Une empreinte garde sa version : une seule requête ; un échec définitif n'est retenté qu'au bout d'un jour.
func TestDigestVersion_CachedInStateAndMissRetriedDaily(t *testing.T) {
	b := newDigestSec(t)
	b.vers["traefik:v3.6@"+dg(1)] = "v3.6.2"
	b.cycle(b.mkSec(nil), true)
	calls := len(b.verCalls)
	b.eq(calls, 2, strings.Join(b.verCalls, ", ")) // en cours (trouvée) + candidate (aucune étiquette)
	b.cycle(b.mkSec(nil), true)                    // nouvel Updater : l'état sur disque fait foi
	b.eq(len(b.verCalls), calls, "rien de redemandé le même jour")
	b.clock.days(1.1)
	b.cycle(b.mkSec(nil), true)
	b.eq(len(b.verCalls), calls+1, "seule la candidate sans correspondance est redemandée")
	b.eq(b.verCalls[len(b.verCalls)-1], "traefik:v3.6@"+dg(2))
}

// Une panne du registre n'est pas mémorisée (réessayée au passage suivant) et se lit dans le journal.
func TestDigestVersion_OutageIsLoggedNotCached(t *testing.T) {
	b := newDigestSec(t)
	b.verErr = errors.New("registre ghcr.io injoignable")
	b.cycle(b.mkSec(nil), true)
	b.in("version non retrouvée par empreinte (registre ghcr.io injoignable)", b.logtext())
	n := len(b.verCalls)
	b.cycle(b.mkSec(nil), true)
	b.ok(len(b.verCalls) > n, "réessayé au passage suivant")
}

// Les notes de release se comparent à la version retrouvée par empreinte.
func TestDigestVersion_ReleaseNotesCompareToDigestVersion(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.vers = map[string]string{"traefik:v3.6@" + dg(1): "v3.6.2"}
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.3", "Fixes CVE-2026-4242"), release(b.clock, "v3.6.2", ""))
	u := b.make([]M{svc(M{"release_notes": true, "release_notes_repos": []string{"traefik/traefik"}})})
	b.cycle(u, true)
	b.notIn("Notes de version non lues", b.posted())
	b.in("CVE-2026-4242", b.posted())
}

// Une étiquette de version partielle (souvent héritée de l'image de base : 24.04 d'Ubuntu) ne passe qu'en dernier : les
// notes se comparent à la version retrouvée par empreinte, comme la veille de sécurité. Sans rien d'autre, elle sert.
func TestDigestVersion_PartialLabelComesAfterTheRegistry(t *testing.T) {
	for _, viaRegistry := range []bool{true, false} {
		b := newBase(t)
		b.traefik()
		b.world.Labels["id-traefik-old"] = map[string]any{"org.opencontainers.image.version": "24.04"}
		b.vers = map[string]string{}
		if viaRegistry {
			b.vers["traefik:v3.6@"+dg(1)] = "v3.6.2"
		}
		b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.3", "Fixes CVE-2026-4242"), release(b.clock, "v24.10.0", "Fixes CVE-2026-5151"))
		u := b.make([]M{svc(M{"release_notes": true, "release_notes_repos": []string{"traefik/traefik"}})})
		b.cycle(u, true)
		b.notIn("Notes de version non lues", b.posted())
		b.in("CVE-2026-5151", b.posted(), "plus récente que les deux")
		if viaRegistry {
			b.in("CVE-2026-4242", b.posted(), "comparée à 3.6.2, pas à 24.04")
			b.in("traefik 3.6.2 → v24.10.0 (2 versions)", b.posted())
		} else {
			b.notIn("CVE-2026-4242", b.posted(), "rien d'autre : 24.04 sert")
			b.in("traefik 24.04 → v24.10.0", b.posted())
		}
	}
}
