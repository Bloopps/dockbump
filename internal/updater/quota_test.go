package updater

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/fakeworld"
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

// crowd : n applications dont le dépôt est à chercher. La description de chaque image cite d'abord un dépôt absent et un dépôt sans release,
// puis le bon, dont la version en cours est plus ancienne que sa liste : cinq requêtes par recherche, et deux listes ensuite.
func (b *env) crowd(n int) []M {
	b.hubDesc = map[string]string{}
	var services []M
	for i := range n {
		repo := fmt.Sprintf("acme/app%02d", i)
		services = append(services, b.app(fmt.Sprintf("app%02d", i), repo+":latest", 1, ""))
		b.hubDesc[repo+":latest"] = fmt.Sprintf("https://github.com/acme/none%02d https://github.com/acme/docker%02d https://github.com/%s", i, i, repo)
		b.ghRel[fmt.Sprintf("acme/docker%02d", i)] = ghReply{200, []any{}, ""}
		b.versions(repo, 30, "v1.4.0")
	}
	return services
}

// La recherche des dépôts compte chaque requête, même au milieu d'une application : jamais plus de 50, et tout finit par être trouvé et lu.
// L'outil attend son tour comme les autres.
func TestQuota_TheRepoSearchNeverGoesAboveTheShare(t *testing.T) {
	b := newTool(t, "notify", "v0.2.1").env
	u := b.make(b.crowd(18))
	u.state.Github = &state.GithubUse{Calls: []state.GithubCalls{{At: b.clock.now(), N: 3}}} // la limite tombe au milieu d'une application
	var found, asked []int
	for range 5 {
		b.ghCalls = nil
		b.cycle(u, true)
		asked, found = append(asked, len(b.ghCalls)), append(found, len(u.state.Repos))
		for _, f := range b.githubFact(u) {
			b.eq(f.Mark, MarkInfo, "ni refus ni panne : "+f.Text)
		}
		b.clock.days(60.0 / 1440)
	}
	b.eq(found, []int{9, 18, 18, 18, 18})
	b.eq(asked, []int{47, 50, 37, 36, 36}, "90 pour la recherche, puis les listes ; les notes lues par la recherche ne sont pas redemandées")
	for name, r := range u.state.Repos {
		b.eq(r.Level, "certain", name)
		b.ok(u.state.Advisories[r.Repo].Ok && u.state.Releases[r.Repo].Ok, name)
	}
	b.in("dockbump 0.2.0 → 0.2.1", b.allPosts())
}

// Trop d'applications : la demande de l'outil pour lui-même ne dépasse pas la limite, et passe quand même à son tour.
func TestQuota_TheToolWaitsForItsTurn(t *testing.T) {
	b := newRel(t)
	r := newTool(t, "notify", "v0.2.1")
	b.tool, b.toolRel = r.tool, r.toolRel
	u := b.many(40)
	var at []int
	for i := range 24 {
		b.ghCalls = nil
		b.cycle(u, true)
		b.ok(len(b.ghCalls) <= 50, fmt.Sprint(len(b.ghCalls)))
		for _, c := range b.ghCalls {
			if strings.HasSuffix(c.url, "/releases/latest") {
				at = append(at, i)
			}
		}
		b.ok(i < 2 || strings.Contains(facts(u.View().New), "dockbump"), "une lecture reportée n'efface pas ce qu'on sait")
		b.clock.days(60.0 / 1440)
	}
	b.ok(len(at) >= 3 && at[0] <= 2, fmt.Sprint(at))
	for i := 1; i < len(at); i++ {
		b.ok(at[i]-at[i-1] <= 8, fmt.Sprint(at))
	}
}

// Les services d'une même image partagent la réponse, même quand la part de l'heure est dépensée entre les deux.
func TestQuota_TheSameImageNeedsNoOtherRequest(t *testing.T) {
	b := newBase(t)
	services := []M{b.app("web", "acme/web:latest", 1, "acme/web"), b.app("other", "acme/other:latest", 2, "acme/other"), b.app("worker", "acme/web:latest", 1, "acme/web")}
	b.versions("acme/web", 1, "v1.4.0")
	b.versions("acme/other", 1, "v1.4.0")
	u := b.make(services)
	u.state.Github = &state.GithubUse{Calls: []state.GithubCalls{{At: b.clock.now(), N: 49}}}
	b.cycle(u, true)
	b.eq(b.asked(), []string{"acme/web/releases?per_page=30"})
	b.ok(u.state.Repos["web"] != nil && u.state.Repos["worker"] != nil && u.state.Repos["other"] == nil)
	b.eq(u.quota().hunted, []string{"other"})
}

// Une liste qui attendait et que la recherche vient de lire laisse sa place à la suivante.
func TestQuota_AListReadByTheSearchLeavesTheQueue(t *testing.T) {
	b := newBase(t)
	kw := M{"mode": "notify", "release_notes": true, "advisories": []string{"acme/fixed"}}
	b.world.Add("fixed", "/stack/fixed", "fixed", "acme/fixed:latest", 1, fakeworld.WithVersion("1.4.0"))
	services := []M{svcN("fixed", "/stack/fixed", "", kw), b.app("web", "acme/web:latest", 2, "acme/web")}
	b.versions("acme/web", 1, "v1.4.0")
	b.versions("acme/fixed", 1, "v1.4.0")
	u := b.make(services)
	u.state.Github = &state.GithubUse{Calls: []state.GithubCalls{{At: b.clock.now(), N: 48}}, Late: []string{"acme/web/releases", "acme/fixed/releases"}}
	b.cycle(u, true)
	b.eq(b.asked(), []string{"acme/web/releases?per_page=30", "acme/fixed/releases?per_page=30"})
	b.eq(u.state.Github.Late, []string{"acme/fixed/security-advisories", "acme/web/security-advisories"})
}

// Une installation entière trouvée le même jour : la revérification de ses dépôts ne retarde la lecture d'aucune faille, à aucune heure de la
// semaine suivante.
func TestQuota_TheRecheckNeverDelaysTheFlaws(t *testing.T) {
	b := newBase(t)
	u := b.make(b.crowd(18))
	start, checks := b.clock.now(), map[string]int{}
	for i := range 8*24 + 1 {
		b.ghCalls = nil
		b.cycle(u, true)
		again := 0
		for name, r := range u.state.Repos {
			if i > 2 && r.At == b.clock.now() {
				again++
				checks[name]++
			}
		}
		b.ok(again <= 2, fmt.Sprintf("heure %d : %d revérifications à la fois", i, again))
		b.ok(len(b.ghCalls) <= 50, fmt.Sprint(len(b.ghCalls)))
		for name, f := range u.state.Advisories {
			if i > 2 && f.Fetched != b.clock.now() {
				t.Fatalf("heure %d : les failles de %s n'ont pas été relues", i, name)
			}
		}
		b.clock.days(60.0 / 1440)
	}
	b.eq(len(checks), 18, "toutes revérifiées dans la semaine")
	b.ok(b.clock.now()-start > 8*day)
}

// hourly lance des vérifications une fois par heure, décalées de quelques secondes ou minutes comme le fait systemd, devant un GitHub qui
// compte comme le vrai. Renvoie le nombre de requêtes de chacune.
func (b *env) hourly(u *Updater, shifts ...int64) (asked []int) {
	b.ghLimit = true
	start := b.clock.t
	for i, shift := range shifts {
		b.clock.t = max(b.clock.t, start+int64(i)*3600+shift)
		b.ghCalls = nil
		b.cycle(u, true)
		asked = append(asked, len(b.ghCalls))
		b.ok(u.state.GithubEnds(b.clock.t) >= b.ghStart+3600 || len(b.ghCalls) == 0, "l'heure comptée ne finit jamais avant la vraie")
		for _, f := range b.githubFact(u) {
			b.notIn("atteinte", f.Text, fmt.Sprintf("vérification %d : GitHub n'a rien refusé", i))
		}
	}
	return asked
}

// La vérification automatique part parfois un peu avant la fin de l'heure entamée par la précédente. Elle attend cette fin, et lit tout.
func TestQuota_TheAutomaticCheckWaitsForTheEndOfTheHour(t *testing.T) {
	b := newRel(t)
	b.patient = true
	u := b.many(20)
	b.eq(b.hourly(u, 0, -30, 20, -60, 60, 0, -45, -90, 30, -200, -10, 0), []int{40, 40, 40, 40, 40, 40, 40, 40, 40, 40, 40, 40})
	b.ok(len(b.sleeps) > 0, "au moins une attente")
	for _, d := range b.sleeps {
		b.ok(d > 0 && d <= 5*time.Minute, d.String())
	}
	for repo, f := range u.state.Advisories {
		b.ok(b.clock.t-f.Fetched < 600, repo+" vient d'être relu")
	}

	// bien plus d'applications : une attente par vérification, puis la part entière de l'heure
	b = newRel(t)
	b.patient = true
	u = b.many(60)
	b.eq(b.hourly(u, 0, -30, -60, -20), []int{50, 50, 50, 50})
	b.eq(b.sleeps, []time.Duration{32 * time.Second, 64 * time.Second, 26 * time.Second}, "jusqu'à la fin de l'heure, pas une seconde de plus")
}

// À la main, personne n'attend ; et la vérification automatique n'attend ni pour rien, ni trop longtemps.
func TestQuota_NobodyWaitsForNothing(t *testing.T) {
	b := newRel(t)
	u := b.many(20)
	b.eq(b.hourly(u, 0, -30), []int{40, 10}, "à la main : ce qui reste de l'heure, la suite plus tard")
	b.eq(len(b.sleeps), 0)
	b.eq(len(u.state.Github.Late), 30)

	b = newRel(t)
	b.patient = true
	u = b.many(20)
	b.eq(b.hourly(u, 0, -3500), []int{40, 0}, "tout vient d'être lu")
	b.eq(len(b.sleeps), 0)

	b = newRel(t)
	b.patient = true
	u = b.many(20)
	b.eq(b.hourly(u, 0, -400), []int{40, 10}, "plus de cinq minutes : à la prochaine vérification")
	b.eq(len(b.sleeps), 0)

	// cinquante listes passent avant : même une heure neuve ne suffirait pas
	b = newRel(t)
	b.patient = true
	u = b.many(1)
	u.state.Github = &state.GithubUse{Calls: []state.GithubCalls{{At: b.clock.t - 3500, N: 50}}}
	for i := range 50 {
		u.state.Github.Late = append(u.state.Github.Late, fmt.Sprintf("acme/before%02d/releases", i))
	}
	b.cycle(u, true)
	b.eq(len(b.ghCalls)+len(b.sleeps), 0)
}
