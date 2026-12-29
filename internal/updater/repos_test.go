package updater

import (
	"errors"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/state"
)

// newDetect : Traefik 3.6.2 (étiquette de version), SANS `advisories` dans la configuration ; l'image désigne son
// dépôt par l'étiquette OCI. Un avis touche < 3.6.3 ; la candidate est 3.6.3.
func newDetect(t *testing.T, source string) *env {
	b := newBase(t)
	iid := b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	if source != "" {
		b.world.Labels[iid]["org.opencontainers.image.source"] = source
	}
	b.newRemote(2)
	b.world.DigestVersions[dg(2)] = "3.6.3"
	b.gh["traefik/traefik"] = ghReply{200, b.advs(), "etag-1"}
	return b
}

func (b *env) tagCalls() int {
	n := 0
	for _, c := range b.ghCalls {
		if strings.Contains(c.url, "/releases/tags/") {
			n++
		}
	}
	return n
}

// Dépôt désigné par l'image et confirmé par la release de sa version : avis lus, raccourci du délai permis.
func TestRepoDetection_ConfirmedRepoEnablesAdvisoriesAndFastTrack(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.3", ""), release(b.clock, "v3.6.2", ""))
	u := b.make([]M{svc(nil)})
	b.cycle(u, true)
	b.in("dépôt GitHub de traefik : traefik/traefik (certain, d'après étiquette de l'image)", b.logtext())
	b.in("Correctif de sécurité détecté", b.posted())
	b.clock.days(7.0 / 24)
	b.eq(b.cycle(u, true), 0)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(2), "accéléré : dépôt certain")
}

// Dépôt valide mais version absente de ses releases : probable, alertes seulement, jamais d'accélération.
func TestRepoDetection_ProbableRepoNeverFastTracks(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.7.0", ""))
	u := b.make([]M{svc(nil)})
	b.cycle(u, true)
	b.in("traefik/traefik (probable", b.logtext())
	b.in("Correctif de sécurité disponible", b.posted())
	b.in("dépôt GitHub traefik/traefik à confirmer", b.posted())
	b.clock.days(7.0 / 24)
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 0, "délai normal de 3 jours")
}

// Sans étiquette : la description Docker Hub propose ; le dépôt d'empaquetage (sans release) est écarté.
func TestRepoDetection_DockerHubDescriptionCandidates(t *testing.T) {
	b := newDetect(t, "")
	b.hubDesc = map[string]string{"traefik:v3.6": "Empaqueté par github.com/acme/traefik-docker (github.com/acme/traefik-docker). Logiciel : https://github.com/traefik/traefik"}
	b.ghRel["acme/traefik-docker"] = ghReply{200, []any{}, ""}
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	b.cycle(b.make([]M{svc(nil)}), true)
	b.in("dépôt GitHub de traefik : traefik/traefik (certain, d'après description Docker Hub)", b.logtext())
	b.in("Correctif de sécurité détecté", b.posted())
}

// Un agent et son serveur ont publié le même numéro : le dépôt de l'agent est retenu, et les failles du serveur ne sont pas les siennes.
func TestRepoDetection_TheAgentIsNotItsServer(t *testing.T) {
	b := newBase(t)
	b.world.Add("agent", "/stack/agent", "agent", "acme/agent:latest", 1, fakeworld.WithVersion("1.4.0"))
	b.world.Registry["acme/agent:latest"] = manifest(1)
	b.hubDesc = map[string]string{"acme/agent:latest": "Pour https://github.com/acme/server (github.com/acme/server). Code : https://github.com/acme/agent"}
	for _, r := range []string{"acme/server", "acme/agent"} {
		b.releasesOf(r, "e1", release(b.clock, "v1.4.0", ""))
	}
	b.gh["acme/server"] = ghReply{200, b.advs(advRange("< 1.9.0")), "e"}
	u := b.make([]M{svcN("agent", "/stack/agent", "agent", M{"mode": "notify"})})
	b.cycle(u, true)
	b.in("dépôt GitHub de agent : acme/agent (certain, d'après description Docker Hub)", b.logtext())
	b.notIn(ghsaDefault(), b.posted())
	b.notIn("dépôt", facts(u.View().Check))
}

// Aucune source : rien n'est demandé à GitHub, aucune veille, et le journal le dit.
func TestRepoDetection_NoSourceNoGitHubCall(t *testing.T) {
	b := newDetect(t, "")
	b.cycle(b.make([]M{svc(nil)}), true)
	b.eq(len(b.ghCalls), 0)
	b.in("dépôt GitHub de traefik : aucun détecté", b.logtext())
	b.eq(len(b.posts), 0)
}

// `advisories` écrit dans la configuration : la détection ne tourne pas.
func TestRepoDetection_ConfiguredAdvisoriesSkipDetection(t *testing.T) {
	b := newDetect(t, "https://github.com/other/thing")
	b.releasesOf("other/thing", "e1", release(b.clock, "v3.6.2", ""))
	b.cycle(b.mkSec(nil), true)
	b.eq(b.tagCalls(), 0)
	b.notIn("other/thing", b.logtext())
}

// Mémorisé par service et par image : rien de redemandé avant le délai ; une panne ne remplace pas le dernier résultat.
func TestRepoDetection_CachedAndOutageKeepsLastResult(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	notify := []M{svc(M{"mode": "notify"})} // l'image ne change pas pendant le test
	b.cycle(b.make(notify), true)
	n := b.tagCalls()
	b.ok(n > 0, "détection faite")
	b.clock.days(1)
	b.cycle(b.make(notify), true)
	b.eq(b.tagCalls(), n, "dépôt certain : pas revérifié avant une semaine")
	b.clock.days(7)
	b.ghRel["traefik/traefik"] = ghReply{code: 0} // GitHub injoignable
	b.cycle(b.make(notify), true)
	b.in("dépôt GitHub non vérifié (GitHub injoignable)", b.logtext())
	st, _ := state.Load(b.statePath)
	b.eq(st.Repos["traefik"].Repo, "traefik/traefik", "le dernier résultat reste")
	b.eq(st.Repos["traefik"].Level, "certain")
}

// L'image désigne un autre dépôt : nouvelle détection et alerte unique.
func TestRepoDetection_RepoChangeIsReportedOnce(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	b.releasesOf("traefik-labs/traefik", "e1", release(b.clock, "v3.6.2", ""))
	notify := []M{svc(M{"mode": "notify"})}
	b.cycle(b.make(notify), true)
	b.notIn("Dépôt GitHub changé", b.posted(), "première détection : pas un changement")
	b.world.Labels["id-traefik-old"]["org.opencontainers.image.source"] = "https://github.com/traefik-labs/traefik"
	b.clock.days(8)
	b.cycle(b.make(notify), true)
	b.in("Dépôt GitHub changé : traefik", b.posted())
	b.in("Nouveau dépôt : traefik-labs/traefik", b.posted())
	b.clock.days(8)
	b.cycle(b.make(notify), true)
	b.eq(strings.Count(b.posted(), "Dépôt GitHub changé"), 1, "alerte unique")
}

// Notes de release demandées sans dépôt écrit : le dépôt détecté est lu.
func TestRepoDetection_ReleaseNotesUseDetectedRepo(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.gh = map[string]ghReply{} // pas d'avis : seules les notes parlent
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.3", "Fixes CVE-2026-4242"), release(b.clock, "v3.6.2", ""))
	b.cycle(b.make([]M{svc(M{"release_notes": true})}), true)
	b.in("CVE-2026-4242", b.posted())
}

// Un service retiré de la configuration est oublié.
func TestRepoDetection_PrunedWithService(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	st, _ := state.Load(b.statePath)
	st.Repos["ancien"] = &state.Repo{At: b.clock.now(), Level: "certain", Repo: "a/b"}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	b.cycle(b.make([]M{svc(nil)}), true)
	st, _ = state.Load(b.statePath)
	b.ok(st.Repos["ancien"] == nil, "service retiré : oublié")
	b.ok(st.Repos["traefik"] != nil, "service présent : gardé")
}

// Limite de débit GitHub : la détection s'arrête pour ce passage (les autres services ne sont pas interrogés) et
// reprend au passage suivant. Une panne de Docker Hub n'est pas mémorisée non plus.
func TestRepoDetection_RateLimitStopsThePass(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	iid := b.world.Add("web", "/stack/web", "web", "nginx:1", 1, fakeworld.WithVersion("1.29.0"))
	b.world.Labels[iid]["org.opencontainers.image.source"] = "https://github.com/nginx/nginx"
	b.releasesOf("nginx/nginx", "e1", release(b.clock, "1.29.0", ""))
	b.ghRel["traefik/traefik"] = ghReply{code: 429}
	services := []M{svc(M{"mode": "notify"}), svcN("web", "/stack/web", "", M{"mode": "notify"})}
	b.cycle(b.make(services), true)
	b.in("détection des dépôts GitHub suspendue", b.logtext())
	for _, c := range b.ghCalls {
		b.notIn("nginx/nginx", c.url, "plus aucune requête après la limite de débit")
	}
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	b.cycle(b.make(services), true)
	b.in("dépôt GitHub de web : nginx/nginx (certain", b.logtext(), "repris au passage suivant")
	b.in("dépôt GitHub de traefik : traefik/traefik (certain", b.logtext())
}

func TestRepoDetection_DockerHubOutageNotCached(t *testing.T) {
	b := newDetect(t, "")
	b.hubErr = errors.New("Docker Hub injoignable")
	b.cycle(b.make([]M{svc(M{"mode": "notify"})}), true)
	b.in("traefik : dépôt GitHub non vérifié (Docker Hub injoignable)", b.logtext())
	b.hubErr = nil
	b.hubDesc = map[string]string{"traefik:v3.6": "https://github.com/traefik/traefik"}
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	b.cycle(b.make([]M{svc(M{"mode": "notify"})}), true)
	b.in("traefik/traefik (certain, d'après description Docker Hub)", b.logtext(), "réessayé sans attendre le délai")
}

// L'image change (mise à jour appliquée) : la détection est refaite aussitôt, avec la nouvelle version.
func TestRepoDetection_RedoneWhenImageChanges(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.3", ""), release(b.clock, "v3.6.2", ""))
	u := b.make([]M{svc(nil)})
	b.cycle(u, true)
	b.clock.days(7.0 / 24)
	b.cycle(u, true)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(2))
	b.world.Labels[id(2)]["org.opencontainers.image.source"] = "https://github.com/traefik/traefik"
	b.ghCalls = nil
	b.cycle(b.make([]M{svc(nil)}), true)
	b.ok(b.tagCalls() > 0, "nouvelle image : détection refaite avant le délai d'une semaine")
	var urls []string
	for _, c := range b.ghCalls {
		urls = append(urls, c.url)
	}
	b.in("/repos/traefik/traefik/releases/tags/3.6.3", strings.Join(urls, "\n"), "version de la nouvelle image")
}

// check : le dépôt retenu est dit une seule fois par service.
func TestRepoDetection_CheckSaysItOnce(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	b.cycle(b.make([]M{svc(nil)}), false)
	b.eq(strings.Count(b.logtext(), "dépôt GitHub de traefik : traefik/traefik (certain"), 1)
}
