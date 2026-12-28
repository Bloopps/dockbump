package updater

import (
	"strings"
	"testing"
	"time"
)

// Contrôles avant mise à jour automatique d'un plugin Traefik (spec plugins auto, étape 1 : évaluation seulement).
// Monde : plugin « bouncer » en v1.8.1, releases v1.8.2 (il y a 20 j), v1.8.3 (10 j), v1.8.5 (5 j) ; plugin « geo » à
// jour. Noms neutres ; les cas d'issues reprennent ceux observés sur de vrais dépôts.

const plugRepo = "example/bouncer"

const plugYAML = `experimental:
  plugins:
    bouncer:
      moduleName: github.com/example/bouncer
      version: v1.8.1 # commentaire gardé
    geo:
      moduleName: github.com/example/geo
      version: v1.2.1
`

func relAt(tag, body string, pub int64) M {
	return M{"tag_name": tag, "name": tag, "body": body, "prerelease": false, "draft": false, "published_at": isoAt(pub)}
}

func issueAt(n int, state string, created, closed int64, reason, title string, labels ...string) M {
	var ls []any
	for _, l := range labels {
		ls = append(ls, M{"name": l})
	}
	m := M{"number": float64(n), "state": state, "created_at": isoAt(created), "title": title, "labels": ls}
	if closed > 0 {
		m["closed_at"] = isoAt(closed)
	}
	if reason != "" {
		m["state_reason"] = reason
	}
	return m
}

type plugWorld struct {
	*env
	d1, d2, d3 int64 // publication de v1.8.2, v1.8.3, v1.8.5
	cfg        string
}

func newPlug(t *testing.T) *plugWorld {
	b := newBase(t)
	b.clock.t = 1_797_000_000 // décembre 2026 : l'horloge de base (1970) rendrait les dates négatives
	b.traefik()
	now := b.clock.t
	w := &plugWorld{env: b, d1: now - 20*86400, d2: now - 10*86400, d3: now - 5*86400}
	w.cfg = b.traefikConfig("traefik.yml", plugYAML)
	w.rels("", "")
	b.releasesOf("example/geo", "g", relAt("v1.2.1", "", now-90*86400))
	b.gh[plugRepo] = ghReply{200, []any{}, "a"}
	b.gh["example/geo"] = ghReply{200, []any{}, "a"}
	b.ghIssues[plugRepo] = ghReply{200, []any{}, "i"}
	b.world.TraefikAPI = map[string]string{"http/routers": `[{"name":"web@file","status":"enabled"}]`,
		"http/middlewares": `[{"name":"bouncer@file","status":"enabled","plugin":{"bouncer":{"crowdsecLapiKey":"SECRET"}}}]`}
	return w
}

// rels : notes des releases v1.8.3 et v1.8.5.
func (w *plugWorld) rels(notes3, notes5 string) {
	w.releasesOf(plugRepo, "r"+notes3+notes5, relAt("v1.8.5", notes5, w.d3), relAt("v1.8.3", notes3, w.d2),
		relAt("v1.8.2", "", w.d1), relAt("v1.8.1", "", w.d1-30*86400))
}

// check : un passage run qui évalue les contrôles. Le service a une fenêtre horaire qui exclut l'heure du test : un
// plugin prêt n'est pas installé (l'installation a ses propres tests, plugininstall_test.go).
func (w *plugWorld) check(mode string) *PluginCheck {
	w.t.Helper()
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": mode, "advisories": []string{"example/traefik"}, "window": "22:00-23:00"})})
	w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
	w.cycle(u, true) // run : seul passage qui envoie les alertes (aucune nouvelle image : rien n'est installé)
	for _, p := range u.plugins["traefik"] {
		if p.Name == "bouncer" {
			return p.Check
		}
	}
	w.t.Fatalf("plugin bouncer absent : %+v", u.plugins)
	return nil
}

func (w *plugWorld) blocked(mode, why string) *PluginCheck {
	w.t.Helper()
	c := w.check(mode)
	if c == nil || c.State != CheckBlocked || !strings.Contains(c.Why, why) {
		w.t.Fatalf("attendu bloquée (%s), obtenu %+v\n%s", why, c, w.logtext())
	}
	return c
}

func (w *plugWorld) ready(mode string) {
	w.t.Helper()
	if c := w.check(mode); c == nil || c.State != CheckReady {
		w.t.Fatalf("attendu prête, obtenu %+v\n%s", c, w.logtext())
	}
}

func TestPluginCheck_AllChecksPassAndNothingIsInstalled(t *testing.T) {
	w := newPlug(t)
	w.ready("auto")
	for _, want := range []string{"github.com/example/bouncer/v1.8.5", "github.com/example/bouncer/v1.8.1", "github.com/example/geo/v1.2.1"} {
		w.in(pluginCatalog+want, strings.Join(w.headCalls, " "), "le catalogue doit servir la visée et toutes les versions en place")
	}
	w.eq(len(w.world.Cmds("docker", "exec")), 2, "API lue : routeurs et middlewares")
	w.eq(len(w.world.Ups)+len(w.world.Restarts), 0, "rien n'est installé hors de la fenêtre horaire")
	w.in("installation reportée (hors de la fenêtre horaire)", w.logtext())
	w.notIn("Plugin Traefik bloqué", w.posted())
	w.notIn("SECRET", w.logtext()+w.posted(), "la configuration des middlewares (secrets) n'est jamais reprise")
	// la période des issues commence à la publication de la première version sautée (v1.8.2)
	var issuesURL string
	for _, c := range w.ghCalls {
		if strings.Contains(c.url, "/issues?") {
			issuesURL = c.url
		}
	}
	w.in("since="+strings.ReplaceAll(time.Unix(w.d1, 0).UTC().Format("2006-01-02T15:04:05Z"), ":", "%3A"), issuesURL)
}

func TestPluginCheck_WaitsThreeDaysAfterTheTargetReleaseBeforeAnyNetworkCheck(t *testing.T) {
	w := newPlug(t)
	w.d3 = w.clock.t - 2*86400
	w.rels("", "")
	c := w.check("auto")
	w.eq(c.State, CheckWait)
	w.eq(c.Ready, w.d3+pluginDelay)
	w.eq(len(w.headCalls), 0, "ni catalogue")
	w.eq(len(w.world.Cmds("docker", "exec")), 0, "ni API")
	for _, call := range w.ghCalls {
		w.notIn("/issues?", call.url, "ni issues pendant le délai")
	}
	w.clock.days(1.01)
	w.ready("auto")
}

// Une version qui corrige une faille de la version en place attend delai_securite (6 h), pas 3 jours.
func TestPluginCheck_ASecurityFixWaitsTheSecurityDelay(t *testing.T) {
	w := newPlug(t)
	w.d3 = w.clock.t - 5*3600
	w.rels("", "")
	adv := w.adv(advGHSA(ghsaA), advRange("< 1.8.5"))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "< 1.8.5", "patched_versions": "1.8.5"}}
	w.gh[plugRepo] = ghReply{200, []any{adv}, "a2"}
	c := w.check("auto")
	w.eq(c.State, CheckWait)
	w.eq(c.Ready, w.d3+6*3600)
	w.clock.days(2.0 / 24)
	w.ready("auto")
}

func TestPluginCheck_AMajorVersionIsAlwaysManual(t *testing.T) {
	w := newPlug(t)
	w.releasesOf(plugRepo, "m", relAt("v2.0.0", "", w.d3), relAt("v1.8.1", "", w.d1))
	c := w.check("auto")
	w.eq(c.State, CheckManual, c.Why)
	w.eq(len(w.headCalls), 0)
}

func TestPluginCheck_ABreakingChangeInAnySkippedReleaseBlocks(t *testing.T) {
	w := newPlug(t)
	w.rels("## Breaking Changes\n- option renamed", "")
	c := w.blocked("auto", "rupture annoncée dans v1.8.3")
	w.eq(c.URL, "https://github.com/"+plugRepo+"/releases/tag/v1.8.3")
	w.in("Plugin Traefik bloqué : bouncer", w.posted())
	w.in("## Breaking Changes", w.posted())
	w.eq(len(w.headCalls), 0, "bloquée avant toute requête")
	n := len(w.posts)
	w.blocked("auto", "rupture")
	w.eq(len(w.posts), n, "signalé une seule fois")
	// une négation n'est pas une rupture
	w2 := newPlug(t)
	w2.rels("This release has no breaking changes.", "")
	w2.ready("auto")
}

func TestPluginCheck_TheTargetWithAKnownVulnerabilityIsBlocked(t *testing.T) {
	w := newPlug(t)
	adv := w.adv(advGHSA(ghsaA), advRange("<= 1.8.5"))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "<= 1.8.5", "patched_versions": nil}}
	w.gh[plugRepo] = ghReply{200, []any{adv}, "a2"}
	w.blocked("auto", "v1.8.5 a une faille connue")
}

func TestPluginCheck_AnOpenIssueSinceTheFirstSkippedReleaseBlocksUntilClosed(t *testing.T) {
	w := newPlug(t)
	w.ghIssues[plugRepo] = ghReply{200, []any{
		issueAt(444, "open", w.d1+86400, 0, "", "Send Retry-After with bans answered 429"),
		issueAt(300, "open", w.d1-86400, 0, "", "Old open issue, before the first skipped release"),
	}, "i2"}
	c := w.blocked("auto", "issue #444 ouverte")
	w.eq(c.Detail, "Send Retry-After with bans answered 429")
	w.eq(c.URL, "https://github.com/"+plugRepo+"/issues/444")
	w.in("Plugin Traefik bloqué : bouncer", w.posted())
	w.in("Send Retry-After with bans answered 429", w.posted())
	w.in("https://github.com/"+plugRepo+"/issues/444", w.posted())
	n := len(w.posts)
	w.clock.days(1)
	w.blocked("auto", "#444")
	w.eq(len(w.posts), n, "une alerte par issue")
	w.clock.days(1)
	w.ghIssues[plugRepo] = ghReply{200, []any{issueAt(444, "closed", w.d1+86400, w.clock.t-60, "completed", "Send Retry-After with bans answered 429")}, "i3"}
	w.ready("auto")
	// une autre issue : une autre alerte, même plugin et même version
	w.clock.days(1)
	w.ghIssues[plugRepo] = ghReply{200, []any{issueAt(445, "open", w.d2, 0, "", "Another problem")}, "i4"}
	w.blocked("auto", "issue #445 ouverte")
	w.eq(len(w.posts), n+1, "nouvelle raison : nouvelle alerte")
	w.in("Another problem", w.posts[len(w.posts)-1].content())
}

// La période change quand la version en place change (mise à jour à la main) : la liste est relue tout de suite,
// même dans l'heure, pour la nouvelle période.
func TestPluginCheck_ANewPeriodIsReadAgainAtOnce(t *testing.T) {
	w := newPlug(t)
	w.ready("auto")
	w.cfg = w.traefikConfig("traefik.yml", strings.Replace(plugYAML, "v1.8.1 #", "v1.8.2 #", 1))
	w.clock.t += 600
	calls := len(w.ghCalls)
	w.ready("auto")
	var since []string
	for _, c := range w.ghCalls[calls:] {
		if strings.Contains(c.url, "/issues?") {
			since = append(since, c.url)
		}
	}
	w.eq(len(since), 1, "relue pour la nouvelle période")
	w.in("since="+strings.ReplaceAll(time.Unix(w.d2, 0).UTC().Format("2006-01-02T15:04:05Z"), ":", "%3A"), since[0], "depuis v1.8.3, la nouvelle première version sautée")
}

// Une lecture qui échoue après une lecture réussie bloque (jamais l'ancienne liste) ; une réponse « inchangée » ensuite
// suffit à débloquer.
func TestPluginCheck_AFailedReadAfterASuccessBlocksAndANotModifiedReplyUnblocks(t *testing.T) {
	w := newPlug(t)
	w.ready("auto")
	w.clock.days(2.0 / 24)
	w.ghIssues[plugRepo] = ghReply{code: 500}
	w.blocked("auto", "issues GitHub illisibles")
	w.clock.days(2.0 / 24)
	w.ghIssues[plugRepo] = ghReply{200, []any{}, "i"} // même ETag qu'à la première lecture : 304
	calls := len(w.ghCalls)
	w.ready("auto")
	var etags []string
	for _, c := range w.ghCalls[calls:] {
		if strings.Contains(c.url, "/issues?") {
			etags = append(etags, c.etag)
		}
	}
	w.eq(etags, []string{"i"}, "requête conditionnelle")
}

func TestPluginCheck_IssuesMarkedAsRequestsDoNotBlockButABugLabelWins(t *testing.T) {
	w := newPlug(t)
	at := w.d2
	w.ghIssues[plugRepo] = ghReply{200, []any{
		issueAt(10, "open", at, 0, "", "[FEATURE] OCI image with build"),
		issueAt(11, "open", at, 0, "", "Support for X", "enhancement"),
		issueAt(12, "open", at, 0, "", "How to configure Y?", "question"),
		issueAt(13, "open", at, 0, "", "Typo in README", "documentation"),
		issueAt(14, "open", at, 0, "", "Feature request: Z"),
		M{"number": float64(15), "state": "open", "created_at": isoAt(at), "title": "Fix things", "pull_request": M{"url": "x"}},
	}, "i2"}
	w.ready("auto")
	w2 := newPlug(t)
	w2.ghIssues[plugRepo] = ghReply{200, []any{issueAt(16, "open", at, 0, "", "Crash when Z", "question", "bug")}, "i2"}
	w2.blocked("auto", "issue #16 ouverte")
}

// Fermées : seul un bug fermé comme « fait » APRÈS la publication de la version visée bloque (le correctif n'y est
// pas). Cas réels : bugs fermés juste avant la release suivante, « Tested OK » fermée après sans être un bug.
func TestPluginCheck_OnlyABugFixedAfterTheTargetReleaseBlocks(t *testing.T) {
	w := newPlug(t)
	w.ghIssues[plugRepo] = ghReply{200, []any{
		issueAt(462, "closed", w.d2+3600, w.d3-600, "completed", "[BUG] AppSec blocks every request"),
		issueAt(471, "closed", w.d3+3600, w.d3+7200, "completed", "[Yaegi v2] Tested OK with Traefik 3.8.1 (v1.8.5)"),
		issueAt(480, "closed", w.d3+3600, w.d3+7200, "not_planned", "Bug in exotic setup", "bug"),
		issueAt(481, "closed", w.d3+3600, w.d3+7200, "duplicate", "[BUG] same as #466"),
	}, "i2"}
	w.ready("auto")
	w2 := newPlug(t)
	w2.ghIssues[plugRepo] = ghReply{200, []any{issueAt(466, "closed", w2.d3+3600, w2.d3+86400, "completed", "[BUG] upload bodies cut short")}, "i2"}
	w2.blocked("auto", "bug #466 corrigé après v1.8.5")
}

func TestPluginCheck_UnreadableOrIncompleteIssuesBlockWithoutAlertingForAnOutage(t *testing.T) {
	w := newPlug(t)
	w.ghIssues[plugRepo] = ghReply{code: 500}
	w.blocked("auto", "issues GitHub illisibles")
	w.notIn("Plugin Traefik bloqué", w.posted(), "panne passagère : pas d'alerte")
	full := make([]any, maxIssuesPage)
	for i := range full {
		full[i] = M{"number": float64(1000 + i), "state": "open", "created_at": isoAt(w.d1 - 86400), "title": "pr", "pull_request": M{"url": "x"}}
	}
	w2 := newPlug(t)
	w2.ghIssues[plugRepo] = ghReply{200, full, "i2"}
	w2.blocked("auto", "plus de 100 issues")
}

func TestPluginCheck_TheCatalogueMustServeTheTargetAndEveryInstalledVersion(t *testing.T) {
	w := newPlug(t)
	w.heads[pluginCatalog+"github.com/example/bouncer/v1.8.5"] = 500
	w.blocked("auto", "bouncer v1.8.5 absent du catalogue Traefik (HTTP 500)")
	w.in("Plugin Traefik bloqué", w.posted())
	w2 := newPlug(t)
	w2.heads[pluginCatalog+"github.com/example/geo/v1.2.1"] = 404
	w2.blocked("auto", "geo v1.2.1 absent du catalogue")
	w3 := newPlug(t)
	w3.heads[pluginCatalog+"github.com/example/bouncer/v1.8.1"] = 0
	w3.blocked("auto", "catalogue des plugins Traefik injoignable")
	w3.notIn("Plugin Traefik bloqué", w3.posted(), "panne passagère : pas d'alerte")
}

func TestPluginCheck_TheTraefikAPIIsRequiredOnlyInAuto(t *testing.T) {
	w := newPlug(t)
	w.world.TraefikAPI = nil
	w.blocked("auto", "API de Traefik injoignable")
	w.in("127.0.0.1:8080", w.posted())
	w2 := newPlug(t)
	w2.world.TraefikAPI["http/middlewares"] = "not json"
	w2.blocked("auto", "réponse illisible")
	w4 := newPlug(t)
	w4.world.TraefikAPI["http/routers"] = "[" + strings.TrimSuffix(strings.Repeat(`{"name":"r","status":"enabled"},`, maxAPIItems), ",") + "]"
	w4.blocked("auto", "plus de 1000 éléments")
	w3 := newPlug(t)
	w3.world.TraefikAPI = nil
	w3.ready("notify")
	w3.eq(len(w3.world.Cmds("docker", "exec")), 0, "en notify, l'API n'est pas lue")
}

func TestPluginCheck_ManualModeEvaluatesNothing(t *testing.T) {
	w := newPlug(t)
	if c := w.check("manual"); c != nil {
		t.Fatalf("manual : %+v", c)
	}
	w.eq(len(w.headCalls), 0)
	for _, call := range w.ghCalls {
		w.notIn("/issues?", call.url)
	}
	// sans réglage « plugins », le mode du service s'applique (ici auto, celui des services de test)
	w2 := newPlug(t)
	w2.ready("")
}
