package updater

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/state"
)

func TestGithubAdvice_ShortestIntervalThatFits(t *testing.T) {
	for lists, hours := range map[int]int64{0: 1, 35: 1, 50: 1, 51: 2, 100: 2, 101: 3, 200: 4, 201: 6, 400: 8, 600: 12, 1200: 24, 9000: 24} {
		if got := GithubAdvice(lists); got != hours*3600 {
			t.Errorf("%d listes : %d h, attendu %d h", lists, got/3600, hours)
		}
	}
	for _, c := range []struct {
		lists int
		token bool
		want  string
	}{{0, false, ""}, {35, false, "Conseillé : 1 h. Vos applications demandent 35 requêtes"}, {120, false, "Conseillé : 3 h. "}, {120, true, "Un jeton GitHub est enregistré : 1 h convient"}} {
		if got := GithubHint(c.lists, c.token); !strings.HasPrefix(got, c.want) || (c.want == "") != (got == "") {
			t.Errorf("%+v : %q", c, got)
		}
	}
}

// many : n dépôts, soit deux listes chacun (failles, notes de version).
func (b *env) many(n int) *Updater {
	var repos []string
	for i := range n {
		repo := fmt.Sprintf("acme/app%02d", i)
		repos = append(repos, repo)
		b.gh[repo] = ghReply{200, []any{}, "a"}
		b.releasesOf(repo, "r", release(b.clock, "v3.7.13", ""))
	}
	return b.mkRel(rel{repos: repos, svc: M{"advisories": repos, "mode": "notify"}})
}

func (b *env) githubFact(u *Updater) (out []Fact) {
	for _, f := range u.view.Check {
		if f.Who == "GitHub" {
			out = append(out, f)
		}
	}
	return out
}

// Trop d'applications pour une lecture par heure : jamais plus de 50 requêtes par heure, et chaque liste est lue à son tour, même quand
// l'écart entre deux vérifications varie.
func TestQuota_NeverAboveTheLimitAndEveryListInTurn(t *testing.T) {
	b := newRel(t)
	u := b.many(40)
	type call struct{ at int64 }
	var calls []call
	last := map[string]int64{}
	for i := range 24 {
		b.ghCalls = nil
		b.cycle(u, true)
		now := b.clock.now()
		for _, c := range b.ghCalls {
			calls = append(calls, call{now})
			last[strings.SplitN(c.url, "?", 2)[0]] = now
		}
		n := 0
		for _, c := range calls {
			if now-c.at < 58*60 {
				n++
			}
		}
		if n > 50 {
			t.Fatalf("vérification %d : %d requêtes en une heure", i, n)
		}
		facts := b.githubFact(u)
		switch i {
		case 0:
			b.eq(len(b.ghCalls), 50)
			b.eq(len(facts), 2)
			b.eq(facts[0].Mark, MarkInfo)
			b.in("première lecture en cours : 30 listes restent à lire", facts[0].Text)
			b.eq(facts[1].Text, "Vos applications demandent 80 requêtes à chaque lecture. dockbump se limite à 50 par heure, car GitHub en accepte 60 sans jeton. Intervalle conseillé : 2 h (réglage actuel : 1 h)")
			b.eq(facts[1].More[len(facts[1].More)-1], "sudo dockbump edit")
		case 3:
			b.eq(len(last), 80, "tout est lu")
			b.eq(len(facts), 1, "il ne reste que le conseil")
		}
		if i >= 6 {
			for l, at := range last {
				if now-at > 4*3600 {
					t.Fatalf("vérification %d : %s n'est plus lue depuis %d min", i, l, (now-at)/60)
				}
			}
		}
		b.clock.days([]float64{55, 65, 60}[i%3] / 1440)
	}
	b.eq(u.state.Github.Lists, 80)
	n := 0
	for _, p := range b.posts {
		if strings.Contains(p.content(), "sudo dockbump edit") {
			n++
		}
	}
	b.eq(n, 1, "le conseil n'est envoyé qu'une fois")
	b.in("intervalle conseillé, 2 h", b.allPosts())

	// le conseil suivi : plus rien à dire, et moins de requêtes
	u.cfg.Settings.AdvisoryPoll = 7200
	b.ghCalls = nil
	for range 6 {
		b.cycle(u, true)
		b.eq(len(b.githubFact(u)), 0)
		b.clock.days(60.0 / 1440)
	}
	b.ok(len(b.ghCalls) <= 3*80+50, fmt.Sprint(len(b.ghCalls)))
}

// Beaucoup trop d'applications, et une vérification sur deux trop tôt pour GitHub : la file d'attente n'oublie personne.
func TestQuota_TheQueueForgetsNobody(t *testing.T) {
	b := newRel(t)
	u := b.many(100)
	last := map[string]int64{}
	for i := range 60 {
		b.ghCalls = nil
		b.cycle(u, true)
		for _, c := range b.ghCalls {
			last[strings.SplitN(c.url, "?", 2)[0]] = b.clock.now()
		}
		if i >= 10 {
			b.eq(len(last), 200)
			for l, at := range last {
				if h := (b.clock.now() - at) / 3600; h > 9 {
					t.Fatalf("vérification %d : %s n'est plus lue depuis %d h", i, l, h)
				}
			}
		}
		b.clock.days([]float64{55, 65}[i%2] / 1440)
	}
}

func TestQuota_TheOldestInTheQueueGoesFirst(t *testing.T) {
	b := newRel(t)
	u := b.many(4)
	u.state.Github = &state.GithubUse{Calls: []state.GithubCalls{{At: b.clock.now(), N: 47}},
		Late: []string{"acme/app03/releases", "acme/app03/security-advisories", "acme/app02/releases", "acme/app01/releases"}}
	b.cycle(u, true)
	var got []string
	for _, c := range b.ghCalls {
		got = append(got, strings.TrimPrefix(strings.SplitN(c.url, "?", 2)[0], "https://api.github.com/repos/"))
	}
	slices.Sort(got)
	b.eq(got, []string{"acme/app02/releases", "acme/app03/releases", "acme/app03/security-advisories"})
	b.eq(u.state.Github.Late[0], "acme/app01/releases", "garde sa place")
	b.eq(len(u.state.Github.Late), 5)
}

// Le cas courant : tout tient en une heure. Aucun message, et tout est relu à chaque vérification.
func TestQuota_NothingToSayWhenOneHourFits(t *testing.T) {
	b := newRel(t)
	u := b.many(17)
	for range 3 {
		b.ghCalls = nil
		b.cycle(u, true)
		b.eq(len(b.ghCalls), 34)
		b.eq(len(b.githubFact(u)), 0)
		b.clock.days(60.0 / 1440)
	}
	// une vérification un peu en avance relit aussi (s'il reste de quoi) ; une autre, aussitôt après, non
	u.state.Github.Calls, b.ghCalls = nil, nil
	b.cycle(u, true)
	b.clock.days(10.0 / 1440)
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 34)
	b.clock.days(45.0 / 1440)
	u.state.Github = nil
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 68, "55 min après")
	b.eq(u.state.Github.Lists, 34)
	b.clock.days(60.0 / 1440)
	b.cycle(u, true)
	b.clock.days(60.0 / 1440)
	// un intervalle plus long est respecté
	u.cfg.Settings.AdvisoryPoll = 3 * 3600
	b.ghCalls = nil
	for range 2 {
		b.cycle(u, true)
		b.clock.days(60.0 / 1440)
	}
	b.eq(len(b.ghCalls), 0, "une et deux heures plus tard : rien à relire")
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 34)
}

// Limite atteinte (un autre programme partage l'adresse) : une requête, une ligne, et tout est vraiment relu une heure après.
func TestQuota_OneLineForARefusalAndARealRetry(t *testing.T) {
	b := newRel(t)
	u := b.many(17)
	b.cycle(u, true)
	b.clock.days(60.0 / 1440)
	limit := func(code int) {
		for repo := range b.gh {
			b.gh[repo], b.ghRel[repo] = ghReply{code: code}, ghReply{code: code}
		}
	}
	limit(429)
	b.ghCalls = nil
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 1, "inutile d'insister")
	facts := b.githubFact(u)
	b.eq(len(facts), 1)
	b.eq(facts[0].Mark, MarkWarn)
	b.eq(facts[0].Text, "limite de requêtes atteinte (60 par heure sans jeton). 34 lectures reportées à la prochaine vérification ; les données gardées datent de 1 h au plus")
	for _, f := range u.view.Check {
		b.ok(!strings.HasPrefix(f.Who, "acme/"), "pas une ligne par dépôt : "+f.Who)
	}
	b.eq(len(u.state.Releases["acme/app03"].Items), 1, "les données lues restent")

	b.many(17)
	b.clock.days(55.0 / 1440)
	b.ghCalls = nil
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 34, "« à la prochaine vérification » : c'est bien fait")
	b.eq(len(b.githubFact(u)), 0)

	// réseau coupé : deux silences suffisent
	b.clock.days(60.0 / 1440)
	limit(0)
	b.ghCalls = nil
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 2)
	b.in("ne répond pas. 34 lectures reportées", b.githubFact(u)[0].Text)
}

// Un dépôt qui refuse l'accès n'empêche pas de lire les autres.
func TestQuota_ForbiddenRepositoriesDoNotStopTheOthers(t *testing.T) {
	b := newRel(t)
	u := b.many(6)
	for _, r := range []string{"acme/app01", "acme/app02", "acme/app03"} {
		b.gh[r] = ghReply{code: 403}
	}
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 12)
	b.ok(u.state.Advisories["acme/app05"].Ok)
	b.eq(len(b.githubFact(u)), 0)
	n := 0
	for _, f := range u.view.Check {
		if strings.Contains(f.Text, "GitHub refuse l'accès (HTTP 403) (failles de sécurité)") {
			n++
		}
	}
	b.eq(n, 3)
}

func TestQuota_ATokenLiftsTheLimit(t *testing.T) {
	b := newRel(t)
	u := b.many(40)
	u.cfg.Settings.GithubTokenFile = b.tokenFile()
	for range 2 {
		b.ghCalls = nil
		b.cycle(u, true)
		b.eq(len(b.ghCalls), 80)
		b.eq(len(b.githubFact(u)), 0, "ni conseil ni étalement")
		b.clock.days(60.0 / 1440)
	}
	if err := os.WriteFile(u.cfg.Settings.GithubTokenFile, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.ghCalls = nil
	b.cycle(u, true)
	b.ok(len(b.ghCalls) <= 50, "fichier vide : pas de jeton")
}

// Les issues d'un plugin peuvent retenir son installation : elles sont lues même quand la part de l'heure est dépensée. Sans réponse,
// l'ancienne liste ne passe jamais pour une lecture à jour.
func TestQuota_IssuesAreNeverPostponedNorTrustedAfterAFailure(t *testing.T) {
	b := newRel(t)
	u := b.many(1)
	const repo = "example/plugin"
	b.ghIssues[repo] = ghReply{200, []any{}, "i"}
	since := b.clock.now() - 86400
	u.state.Github = &state.GithubUse{Calls: []state.GithubCalls{{At: b.clock.now(), N: 50}}}
	if _, ok, _ := u.pluginIssues(repo, since); !ok {
		t.Fatal("issues reportées")
	}
	for _, code := range []int{0, 429, 500} {
		b.clock.days(60.0 / 1440)
		u.github = nil
		b.ghIssues[repo] = ghReply{code: code}
		if _, ok, _ := u.pluginIssues(repo, since); ok {
			t.Fatalf("code %d : une lecture manquée passe pour une réponse", code)
		}
	}
	// GitHub arrêté plus tôt dans la vérification : pas lues, et pas crues non plus
	b.clock.days(60.0 / 1440)
	b.ghIssues[repo] = ghReply{200, []any{}, "i"}
	u.github = nil
	if _, ok, _ := u.pluginIssues(repo, since); !ok {
		t.Fatal("relues")
	}
	b.clock.days(60.0 / 1440)
	u.github = nil
	u.quota().down = true
	if _, ok, _ := u.pluginIssues(repo, since); ok {
		t.Fatal("GitHub ne répond plus : l'ancienne liste ne suffit pas")
	}
}

// La recherche des dépôts s'étale aussi.
func TestQuota_RepoDetectionStopsAtTheShare(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	u := b.make([]M{svc(M{"mode": "notify"})})
	u.state.Github = &state.GithubUse{Calls: []state.GithubCalls{{At: b.clock.now(), N: 50}}}
	b.cycle(u, true)
	b.eq(len(b.ghCalls), 0)
	b.eq(len(b.githubFact(u)), 1)
	b.in("recherche des dépôts en cours : 1 application reste. dockbump continue à la prochaine vérification", b.githubFact(u)[0].Text)
	b.clock.days(60.0 / 1440)
	b.cycle(u, true)
	b.eq(u.state.Repos["traefik"].Repo, "traefik/traefik")
	b.eq(len(b.githubFact(u)), 0)
}
