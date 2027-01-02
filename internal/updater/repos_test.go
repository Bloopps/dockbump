package updater

import (
	"errors"
	"fmt"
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

// asked : ce qui a été demandé à GitHub, dans l'ordre, sans la racine des adresses.
func (b *env) asked() []string {
	out := []string{}
	for _, c := range b.ghCalls {
		out = append(out, strings.TrimPrefix(c.url, "https://api.github.com/repos/"))
	}
	return out
}

// app déclare un service qui prévient, son image à jour (version 1.4.0 dans ses étiquettes), et le dépôt qu'elle désigne ("" : aucun).
func (b *env) app(name, image string, n int, source string) M {
	iid := b.world.Add(name, "/stack/"+name, name, image, n, fakeworld.WithVersion("1.4.0"))
	if source != "" {
		b.world.Labels[iid]["org.opencontainers.image.source"] = "https://github.com/" + source
	}
	return svcN(name, "/stack/"+name, "", M{"mode": "notify", "release_notes": true})
}

// versions : n releases v2.<n-1>.0 … v2.0.0, puis celles données.
func (b *env) versions(repo string, n int, older ...string) {
	var rels []M
	for i := n - 1; i >= 0; i-- {
		rels = append(rels, release(b.clock, fmt.Sprintf("v2.%d.0", i), ""))
	}
	for _, tag := range older {
		rels = append(rels, release(b.clock, tag, ""))
	}
	b.releasesOf(repo, "r", rels...)
	b.gh[repo] = ghReply{200, []any{}, "a"}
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
	b.notIn("other/thing", strings.Join(b.asked(), " ")+b.logtext())
}

// Mémorisé par service et par image ; une panne ne remplace pas le dernier résultat.
func TestRepoDetection_CachedAndOutageKeepsLastResult(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	u := b.make([]M{svc(M{"mode": "notify"})}) // l'image ne change pas pendant le test
	b.cycle(u, true)
	found := u.state.Repos["traefik"].At
	b.eq(found, b.clock.now(), "détection faite")
	b.clock.days(1.0 / 24)
	b.cycle(u, true)
	b.eq(u.state.Repos["traefik"].At, found, "une heure après : rien à revérifier")
	b.clock.days(8)
	b.ghRel["traefik/traefik"] = ghReply{code: 0} // GitHub injoignable
	b.cycle(u, true)
	b.in("dépôt GitHub non vérifié (GitHub ne répond pas)", b.logtext())
	st, _ := state.Load(b.statePath)
	b.eq(st.Repos["traefik"].Repo, "traefik/traefik", "le dernier résultat reste")
	b.eq(st.Repos["traefik"].Level, "certain")
	b.eq(st.Repos["traefik"].At, found, "toujours à revérifier")
}

// Chaque image a son heure : une fois par semaine pour un dépôt certain, une fois par jour sinon, jamais toutes ensemble.
func TestRepoFresh_EachImageHasItsOwnHour(t *testing.T) {
	const start = 1_000_000
	for level, keep := range map[string]int64{"certain": 7 * day, "probable": day, "aucun": day} {
		perHour := map[int64]int{}
		for i := range 200 {
			e := &Eval{Ref: fmt.Sprintf("acme/app%d:latest", i), OldDigest: "sha256:a"}
			prev, due := &state.Repo{At: start, Digest: "sha256:a", Level: level}, []int64{}
			for now := int64(start); now <= start+3*keep; now += 3600 { // une vérification par heure
				if !repoFresh(prev, e, now) {
					due = append(due, now)
					prev.At = now
				}
			}
			if len(due) != 3 || due[0]-start > keep || due[1]-due[0] != keep || due[2]-due[1] != keep {
				t.Fatalf("%s, image %d : revérifiée à %v", level, i, due)
			}
			perHour[due[1]]++
		}
		for at, n := range perHour {
			if most := 200*3600/int(keep)*2 + 6; n > most {
				t.Errorf("%s : %d images revérifiées à la même heure (%d)", level, n, at)
			}
		}
	}
	e := &Eval{Ref: "acme/app:latest", OldDigest: "sha256:b"}
	if repoFresh(nil, e, start) || repoFresh(&state.Repo{At: start, Digest: "sha256:a", Level: "certain"}, e, start) {
		t.Error("jamais cherché, ou image changée : à chercher tout de suite")
	}
	if repoFresh(&state.Repo{At: start + 1000*day, Digest: "sha256:b", Level: "certain"}, e, start) {
		t.Error("une date à venir (horloge corrigée) ne bloque pas la revérification")
	}
}

// Une seule lecture sert à la recherche du dépôt, à tous les services qui en viennent et aux notes de version ; la description Docker Hub
// n'est demandée qu'une fois par image.
func TestRepoDetection_NothingIsAskedTwice(t *testing.T) {
	b := newBase(t)
	services := []M{b.app("ml", "acme/ml:latest", 2, "acme/old-suite"), b.app("web", "acme/web:latest", 1, "acme/suite"),
		b.app("worker", "acme/web:latest", 1, "acme/suite"), b.app("doc", "acme/doc:latest", 3, "acme/doc")}
	b.hubDesc = map[string]string{"acme/ml:latest": "https://github.com/acme/suite"}
	b.releasesOf("acme/suite", "e1", release(b.clock, "v1.5.0", "Fixes CVE-2026-4242"), release(b.clock, "v1.4.0", ""))
	for i, r := range b.ghRel["acme/suite"].body.([]any) { // « old-suite » est l'ancien nom de « suite »
		r.(M)["html_url"] = fmt.Sprintf("https://github.com/acme/suite/releases/tag/%d", i)
	}
	b.ghRel["acme/old-suite"] = b.ghRel["acme/suite"]
	b.gh["acme/suite"] = ghReply{200, []any{}, "a"}
	u := b.make(services)
	b.cycle(u, true)
	b.eq(b.asked(), []string{"acme/old-suite/releases?per_page=30", "acme/doc/releases?per_page=30", "acme/suite/security-advisories?per_page=50"})
	b.eq(b.hubCalls, []string{"acme/ml:latest", "acme/web:latest", "acme/doc:latest"})
	for _, name := range []string{"web", "worker", "ml"} {
		b.eq(*u.state.Repos[name], state.Repo{At: b.clock.now(), Digest: u.state.Repos[name].Digest, Level: "certain", Repo: "acme/suite", Source: "étiquette de l'image"})
	}
	b.eq(u.state.Repos["doc"].Level, "aucun")
	b.in("CVE-2026-4242", b.posted(), "les notes lues par la recherche sont exploitées")
	b.ok(u.state.Releases["acme/old-suite"] == nil && u.state.Releases["acme/doc"] == nil, "seulement les dépôts retenus")

	// ensuite : la liste courte, avec l'ETag de la première lecture
	b.ghCalls = nil
	b.clock.days(1.0 / 24)
	b.cycle(u, true)
	b.eq(b.asked(), []string{"acme/suite/releases?per_page=10", "acme/suite/security-advisories?per_page=50"})
	b.eq(b.ghCalls[0].etag, "e1")
}

// Une version plus ancienne que la liste est cherchée par son étiquette, une fois pour tous les services du dépôt. Un brouillon ne compte pas.
func TestRepoDetection_OldVersionIsAskedByItsTag(t *testing.T) {
	b := newBase(t)
	services := []M{b.app("web", "acme/web:latest", 1, "acme/suite"), b.app("ml", "acme/ml:latest", 2, "acme/suite"), b.app("draft", "acme/draft:latest", 3, "acme/draft")}
	b.versions("acme/suite", 35, "v1.4.0")
	b.releasesOf("acme/draft", "r", release(b.clock, "v1.5.0", ""), release(b.clock, "v1.4.0", "", relDraft()))
	u := b.make(services)
	b.cycle(u, true)
	b.eq(b.asked()[:4], []string{"acme/suite/releases?per_page=30", "acme/suite/releases/tags/1.4.0", "acme/suite/releases/tags/v1.4.0", "acme/draft/releases?per_page=30"})
	b.eq(u.state.Repos["web"].Level, "certain")
	b.eq(u.state.Repos["ml"].Level, "certain")
	b.eq(u.state.Repos["draft"].Level, "probable", "brouillon : pas publié")
}

// Des notes très longues : la liste dépasse la limite de lecture. GitHub n'est pas en panne, une liste plus courte est lue.
func TestRepoDetection_AListTooLongToReadIsNotAnOutage(t *testing.T) {
	for _, most := range []int{10, 1} {
		b := newBase(t)
		services := []M{b.app("web", "acme/web:latest", 1, "acme/web"), b.app("ml", "acme/ml:latest", 2, "acme/ml")}
		b.versions("acme/web", 12, "v1.4.0")
		b.versions("acme/ml", 1, "v1.4.0")
		b.ghLong["acme/web"] = most
		u := b.make(services)
		b.cycle(u, true)
		b.eq(b.asked()[:4], []string{"acme/web/releases?per_page=30", "acme/web/releases?per_page=10", "acme/web/releases/tags/1.4.0", "acme/web/releases/tags/v1.4.0"})
		b.eq(u.state.Repos["web"].Level, "certain")
		b.eq(u.state.Repos["ml"].Level, "certain", "la recherche continue")
		b.ok(u.state.Advisories["acme/web"].Ok, "les failles sont lues")
		b.eq(len(b.githubFact(u)), 0, "GitHub répond")
		if most == 10 {
			b.eq(len(u.state.Releases["acme/web"].Items), 10)
			b.eq(facts(u.View().Check), "")
		} else {
			b.in("acme/web|réponse de GitHub trop longue pour être lue (notes de version). Nouvel essai à la prochaine vérification", facts(u.View().Check))
		}
	}
}

// Réseau coupé : une demande suffit, la recherche s'arrête pour toutes les applications et reprend à la vérification suivante.
func TestRepoDetection_ASilenceStopsTheSearch(t *testing.T) {
	b := newBase(t)
	services := []M{b.app("web", "acme/web:latest", 1, "acme/web"), b.app("worker", "acme/web:latest", 1, "acme/web"), b.app("ml", "acme/ml:latest", 2, "acme/ml")}
	b.ghRel["acme/web"], b.ghRel["acme/ml"] = ghReply{code: 0}, ghReply{code: 0}
	u := b.make(services)
	b.cycle(u, true)
	b.eq(b.asked(), []string{"acme/web/releases?per_page=30"})
	b.eq(strings.Count(b.logtext(), "détection des dépôts GitHub suspendue"), 1)
	b.eq(facts(u.View().Check), "warn|GitHub|ne répond pas. La recherche des dépôts reprendra à la prochaine vérification")
	b.versions("acme/web", 1, "v1.4.0")
	b.versions("acme/ml", 1, "v1.4.0")
	b.clock.days(1.0 / 24)
	b.cycle(u, true)
	b.eq(len(u.state.Repos), 3)
	b.eq(facts(u.View().Check), "")
}

// Un dépôt qui refuse l'accès n'est demandé qu'une fois, et n'arrête pas la recherche des autres.
func TestRepoDetection_AForbiddenRepoIsAskedOnce(t *testing.T) {
	b := newBase(t)
	services := []M{b.app("web", "acme/web:latest", 1, "acme/suite"), b.app("ml", "acme/ml:latest", 2, "acme/suite"), b.app("doc", "acme/doc:latest", 3, "acme/doc")}
	b.ghRel["acme/suite"] = ghReply{code: 403}
	b.versions("acme/doc", 1, "v1.4.0")
	u := b.make(services)
	b.cycle(u, true)
	b.eq(b.asked(), []string{"acme/suite/releases?per_page=30", "acme/doc/releases?per_page=30", "acme/doc/security-advisories?per_page=50"})
	for _, name := range []string{"web", "ml"} {
		b.in(name+"|dépôt GitHub non vérifié (GitHub refuse l'accès (HTTP 403)). Nouvel essai à la prochaine vérification", facts(u.View().Check))
		b.ok(u.state.Repos[name] == nil, "une erreur n'est pas mémorisée")
	}
	b.eq(u.state.Repos["doc"].Level, "certain")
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
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.3", "")) // seule la nouvelle version est publiée
	u := b.make([]M{svc(nil)})
	b.cycle(u, true)
	b.eq(u.state.Repos["traefik"].Level, "probable")
	b.clock.days(3)
	b.cycle(u, true)
	b.eq(b.containerImage("/stack/traefik", "traefik"), id(2))
	b.world.Labels[id(2)]["org.opencontainers.image.source"] = "https://github.com/traefik/traefik"
	b.clock.days(1.0 / 1440)
	b.cycle(u, true)
	b.eq(u.state.Repos["traefik"].At, b.clock.now(), "nouvelle image : détection refaite sans attendre son heure")
	b.eq(u.state.Repos["traefik"].Level, "certain", "version de la nouvelle image")
}

// check : le dépôt retenu est dit une seule fois par service.
func TestRepoDetection_CheckSaysItOnce(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	b.cycle(b.make([]M{svc(nil)}), false)
	b.eq(strings.Count(b.logtext(), "dépôt GitHub de traefik : traefik/traefik (certain"), 1)
}
