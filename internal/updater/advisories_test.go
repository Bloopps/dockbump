package updater

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// globalAdv : un avis de la base globale tel que `GET /advisories/<GHSA>` le renvoie.
func globalAdv(ghsa, cve, sev, summary, pkg, patched string) M {
	var c any
	if cve != "" {
		c = cve
	}
	var p any
	if patched != "" {
		p = patched
	}
	return M{"ghsa_id": ghsa, "cve_id": c, "severity": sev, "published_at": "2026-05-01T10:00:00Z", "summary": summary,
		"withdrawn_at": nil, "source_code_location": "https://evil.example/phish",
		"vulnerabilities": []any{M{"package": M{"ecosystem": "go", "name": pkg}, "vulnerable_version_range": "< 9.9.9", "first_patched_version": p}}}
}

const (
	ghsaA = "GHSA-2222-3333-4444"
	ghsaB = "GHSA-5555-6666-7777"
	ghsaC = "GHSA-cccc-2222-3333"
)

func (b *env) globalCalls() int {
	n := 0
	for _, c := range b.ghCalls {
		if strings.Contains(c.url, "/advisories/") && !strings.Contains(c.url, "/repos/") {
			n++
		}
	}
	return n
}

// ── base globale : lecture, mémoire, politique ──────────────────────────────

func TestGlobalAdvisory_ReadsKeepsAndRevalidatesWithETag(t *testing.T) {
	b := newBase(t)
	b.ghGlobal[ghsaA] = ghReply{200, globalAdv(ghsaA, "CVE-2026-1111", "HIGH", "Titre d'origine", "example.org/lib", "2.1.0"), "e1"}
	u := b.make([]M{svc(nil)})

	adv, st := u.globalAdvisory(ghsaA)
	b.eq(st, globalFound)
	b.eq(adv.ID, ghsaA)
	b.eq(adv.CVE, "CVE-2026-1111")
	b.eq(adv.Sev, "high", "gravité en minuscules")
	b.eq(adv.Summary, "Titre d'origine")
	b.eq(adv.Pkg, "example.org/lib")
	b.eq(adv.Patched, []string{"2.1.0"})
	b.eq(b.globalCalls(), 1)
	b.eq(b.ghCalls[0].url, "https://api.github.com/advisories/"+ghsaA)

	// dans la journée : aucune requête
	b.clock.days(0.9)
	_, st = u.globalAdvisory(ghsaA)
	b.eq(st, globalFound)
	b.eq(b.globalCalls(), 1, "mémorisé")

	// un jour passé : requête conditionnelle, 304, contenu gardé
	b.clock.days(0.2)
	adv, st = u.globalAdvisory(ghsaA)
	b.eq(st, globalFound)
	b.eq(adv.Pkg, "example.org/lib")
	b.eq(b.globalCalls(), 2)
	b.eq(b.ghCalls[1].etag, "e1", "ETag renvoyé")

	// l'état écrit sur le disque porte l'avis (clé facultative)
	b.eq(u.state.GlobalAdvisories[ghsaA].Ok, true)
}

func TestGlobalAdvisory_Unpublished404IsRememberedOneDay(t *testing.T) {
	b := newBase(t)
	u := b.make([]M{svc(nil)})
	_, st := u.globalAdvisory(ghsaB)
	b.eq(st, globalUnpublished)
	b.eq(b.globalCalls(), 1)
	b.clock.days(0.5)
	_, st = u.globalAdvisory(ghsaB)
	b.eq(st, globalUnpublished)
	b.eq(b.globalCalls(), 1, "404 gardé un jour : pas de nouvelle requête")
	// …puis redemandé ; l'avis est publié entre-temps
	b.clock.days(0.6)
	b.ghGlobal[ghsaB] = ghReply{200, globalAdv(ghsaB, "", "low", "Publié", "example.org/lib", ""), "e2"}
	adv, st := u.globalAdvisory(ghsaB)
	b.eq(st, globalFound)
	b.eq(adv.Summary, "Publié")
	b.eq(b.globalCalls(), 2)
}

func TestGlobalAdvisory_FailureKeepsOldContentAndRetriesLater(t *testing.T) {
	b := newBase(t)
	b.ghGlobal[ghsaA] = ghReply{200, globalAdv(ghsaA, "", "high", "Avis", "example.org/lib", "1.0.1"), "e1"}
	u := b.make([]M{svc(nil)})
	u.globalAdvisory(ghsaA)
	b.clock.days(1.1)
	b.ghGlobal[ghsaA] = ghReply{code: 500}
	adv, st := u.globalAdvisory(ghsaA)
	b.eq(st, globalFound, "une panne ne fait pas oublier l'avis")
	b.eq(adv.Summary, "Avis")
	b.eq(b.globalCalls(), 2)
	b.clock.days(1.0 / 24)
	u.globalAdvisory(ghsaA)
	b.eq(b.globalCalls(), 3, "relu dès la vérification suivante, pas un jour plus tard")

	// jamais lu et en panne : inconnu (pas « non publié »), puis la limite de débit fait attendre l'intervalle
	b.ghGlobal[ghsaB] = ghReply{code: 429}
	_, st = u.globalAdvisory(ghsaB)
	b.eq(st, globalUnknown)
	n := b.globalCalls()
	_, st = u.globalAdvisory(ghsaB)
	b.eq(st, globalUnknown)
	b.eq(b.globalCalls(), n, "limite de débit : on attend l'intervalle")
	b.clock.days(1.0 / 24)
	u.github = nil // la vérification suivante
	b.ghGlobal[ghsaB] = ghReply{200, globalAdv(ghsaB, "", "low", "Revenu", "example.org/lib", ""), ""}
	_, st = u.globalAdvisory(ghsaB)
	b.eq(st, globalFound)
}

// Seul un GHSA de forme valide entre dans l'adresse, et la réponse doit porter le même identifiant.
func TestGlobalAdvisory_OnlyValidIDsAreRequestedAndAnswerMustMatch(t *testing.T) {
	b := newBase(t)
	u := b.make([]M{svc(nil)})
	for _, bad := range []string{"", "GHSA-1", "../../repos/x/y", "GHSA-2222-3333-4444/../../x", "CVE-2026-1111", "ghsa-2222-3333-4444?x=1"} {
		if _, st := u.globalAdvisory(bad); st != globalUnknown {
			t.Errorf("%q accepté", bad)
		}
	}
	b.eq(b.globalCalls(), 0, "aucune requête pour un identifiant invalide")
	// une réponse pour un autre avis n'est pas retenue
	b.ghGlobal[ghsaA] = ghReply{200, globalAdv(ghsaB, "", "high", "Autre avis", "example.org/lib", ""), "e"}
	_, st := u.globalAdvisory(ghsaA)
	b.eq(st, globalUnknown)
	// la forme minuscule des notes est ramenée à la forme canonique
	b.ghGlobal[ghsaA] = ghReply{200, globalAdv(ghsaA, "", "high", "Bon avis", "example.org/lib", ""), "e"}
	b.clock.days(2.0 / 24)
	adv, st := u.globalAdvisory(strings.ToLower(ghsaA))
	b.eq(st, globalFound)
	b.eq(adv.ID, ghsaA)
	b.eq(b.ghCalls[len(b.ghCalls)-1].url, "https://api.github.com/advisories/"+ghsaA)
}

// Un titre d'avis piégé reste inerte : nettoyé, borné, jamais interprété.
func TestGlobalAdvisory_TrapTextStaysInert(t *testing.T) {
	b := newBase(t)
	trap := "<img src=x onerror=alert(1)> @everyone\x1b[31m\x00" + strings.Repeat("é", 500) + "```"
	adv := globalAdv(ghsaA, "", "high", trap, "<script>x</script>", "")
	b.ghGlobal[ghsaA] = ghReply{200, adv, "e"}
	u := b.make([]M{svc(nil)})
	got, st := u.globalAdvisory(ghsaA)
	b.eq(st, globalFound)
	if utf8.RuneCountInString(got.Summary) > 200 || strings.ContainsAny(got.Summary, "\x00\x1b") || !utf8.ValidString(got.Summary) {
		t.Errorf("titre non nettoyé ou non borné : %q", got.Summary)
	}
	b.eq(got.Pkg, "", "nom de paquet piégé non gardé")
}

func TestGlobalAdvisory_PruneForgetsOldEntries(t *testing.T) {
	b := newBase(t)
	u := b.make([]M{svc(nil)})
	u.state.GlobalAdvisories[ghsaA] = &state.Feed[textutil.Advisory]{Ok: true, Fetched: b.clock.t - 31*day}
	u.state.GlobalAdvisories[ghsaB] = &state.Feed[textutil.Advisory]{Ok: true, Fetched: b.clock.t - 5*day}
	u.pruneGlobal()
	b.eq(len(u.state.GlobalAdvisories), 1)
	b.ok(u.state.GlobalAdvisories[ghsaB] != nil)
}

// ── failles d'un projet ─────────────────────────────────────────────────────

func (b *env) repoAdvs(repo string, advs ...M) {
	list := make([]any, len(advs))
	for i, a := range advs {
		list[i] = a
	}
	b.gh[repo] = ghReply{200, list, "ea"}
}

func TestVulnsOf_RepoAdvisoriesTouchingTheVersionNoLookbackNoSeverityFilter(t *testing.T) {
	b := newBase(t)
	b.repoAdvs("example/app",
		b.adv(advGHSA(ghsaA), advSev("low"), advHours(24*400), advRange("< 2.11.8")),        // vieux et faible : affiché quand même
		b.adv(advGHSA(ghsaB), advRange("< 2.0.0"), advCVE("CVE-2026-2222")),                 // ne touche pas 2.5.0
		b.adv(advGHSA(ghsaC), advRange("< 3.0.0"), advWithdrawn(), advCVE("CVE-2026-3333")), // retiré
		b.adv(advGHSA("GHSA-ffff-2222-3333"), advRange("illisible"), advCVE("CVE-2026-4444")),
	)
	u := b.make([]M{svc(nil)})
	got := u.vulnsOf([]string{"example/app"}, "2.5.0", nil)
	b.eq(len(got), 1, b.logtext())
	v := got[0]
	b.eq(v.ID, ghsaA)
	b.eq(v.Sev, "low")
	b.eq(v.Source, VulnRepo)
	b.eq(v.Patched, "3.6.3", "version corrigée de la plage qui contient 2.5.0")
	b.eq(v.FixedTag, "")
	// un avis qui touche seulement une version plus ancienne n'apparaît pas
	b.eq(len(u.vulnsOf([]string{"example/app"}, "2.11.8", nil)), 0)
}

func TestVulnsOf_FixingReleaseIsTheOldestOneThatCitesTheAdvisory(t *testing.T) {
	b := newBase(t)
	b.repoAdvs("example/app", b.adv(advGHSA(ghsaA), advRange("< 2.11.8"), advCVE("CVE-2026-1111")))
	u := b.make([]M{svc(nil)})
	urlOf := func(tag string) string { return "https://github.com/example/app/releases/tag/" + tag }
	rels := []textutil.Release{
		{Tag: "v2.11.8", Hits: []textutil.Hit{{K: "GHSA", T: strings.ToLower(ghsaA)}}},
		{Tag: "v2.11.9", Hits: []textutil.Hit{{K: "GHSA", T: ghsaA}, {K: "CVE", T: "cve-2026-1111"}}},
	}
	got := u.vulnsOf([]string{"example/app"}, "2.5.0", citedIn(rels, urlOf))
	b.eq(len(got), 1)
	b.eq(got[0].FixedTag, "v2.11.8")
	b.eq(got[0].FixedURL, "https://github.com/example/app/releases/tag/v2.11.8")
	b.eq(b.globalCalls(), 0, "un avis du dépôt n'est pas cherché dans la base globale")
	// cité seulement par son CVE : même faille, trouvée aussi
	got = u.vulnsOf([]string{"example/app"}, "2.5.0", citedIn([]textutil.Release{{Tag: "v2.12.0", Hits: []textutil.Hit{{K: "CVE", T: "CVE-2026-1111"}}}}, urlOf))
	b.eq(len(got), 1, "un seul avis pour deux identifiants de la même faille")
	b.eq(got[0].FixedTag, "v2.12.0")
	// les motifs faibles ne citent rien
	got = u.vulnsOf([]string{"example/app"}, "2.5.0", citedIn([]textutil.Release{{Tag: "v2.12.0", Hits: []textutil.Hit{{K: "GHSA", T: ghsaA, W: true}}}}, urlOf))
	b.eq(got[0].FixedTag, "")
}

func TestVulnsOf_CitedIDsMissingFromTheRepoAreLookedUpGlobally(t *testing.T) {
	b := newBase(t)
	b.repoAdvs("example/app", b.adv(advGHSA(ghsaC), advRange("< 1.0.0"), advCVE("CVE-2026-3333"))) // connu du dépôt, ne touche pas 2.5.0
	b.ghGlobal[ghsaA] = ghReply{200, globalAdv(ghsaA, "CVE-2026-1111", "high", "Dépendance vulnérable", "example.org/lib/v4", "4.1.7"), "e"}
	// ghsaB : introuvable (404, avis non publié)
	u := b.make([]M{svc(nil)})
	urlOf := func(tag string) string { return "https://github.com/example/app/releases/tag/" + tag }
	rels := []textutil.Release{
		{Tag: "v2.6.0", Hits: []textutil.Hit{{K: "GHSA", T: ghsaB}, {K: "GHSA", T: ghsaC}, {K: "CVE", T: "CVE-2026-9999"}}},
		{Tag: "v2.7.0", Hits: []textutil.Hit{{K: "GHSA", T: strings.ToLower(ghsaA)}}},
	}
	got := u.vulnsOf([]string{"example/app"}, "2.5.0", citedIn(rels, urlOf))
	byID := map[string]Vuln{}
	for _, v := range got {
		byID[v.ID+v.CVE] = v
	}
	b.eq(len(got), 3, "ghsaC connu du dépôt mais ne touche pas la version : ni affiché ni cherché")
	g := byID[ghsaA+"CVE-2026-1111"]
	b.eq(g.Source, VulnGlobal)
	b.eq(g.Sev, "high")
	b.eq(g.Summary, "Dépendance vulnérable")
	b.eq(g.Pkg, "example.org/lib/v4")
	b.eq(g.Patched, "", "la version corrigée d'une dépendance n'est pas celle du projet")
	b.eq(g.FixedTag, "v2.7.0")
	n := byID[ghsaB]
	b.eq(n.Source, VulnNotes)
	b.eq(n.Unpublished, true)
	b.eq(n.FixedTag, "v2.6.0")
	c := byID["CVE-2026-9999"]
	b.eq(c.Source, VulnNotes)
	b.eq(c.Unpublished, false, "un CVE seul n'est pas cherché : il n'est pas « non publié »")
	b.eq(c.ID, "")
	b.eq(b.globalCalls(), 2, "ghsaA et ghsaB seulement")
	// aux passages suivants, la mémoire évite de redemander
	u.vulnsOf([]string{"example/app"}, "2.5.0", citedIn(rels, urlOf))
	b.eq(b.globalCalls(), 2)
}

func TestVulnsOf_WithdrawnGlobalAdvisoryAndTemporaryFailure(t *testing.T) {
	b := newBase(t)
	w := globalAdv(ghsaA, "", "high", "Retiré", "example.org/lib", "")
	w["withdrawn_at"] = "2026-01-01T00:00:00Z"
	b.ghGlobal[ghsaA] = ghReply{200, w, "e"}
	b.ghGlobal[ghsaB] = ghReply{code: 502}
	u := b.make([]M{svc(nil)})
	cited := citedIn([]textutil.Release{{Tag: "v2.6.0", Hits: []textutil.Hit{{K: "GHSA", T: ghsaA}, {K: "GHSA", T: ghsaB}}}},
		func(tag string) string { return "https://github.com/example/app/releases/tag/" + tag })
	got := u.vulnsOf(nil, "2.5.0", cited)
	b.eq(len(got), 1, "un avis retiré n'est pas une faille")
	b.eq(got[0].ID, ghsaB)
	b.eq(got[0].Source, VulnNotes)
	b.eq(got[0].Unpublished, false, "panne : on ne dit pas « non publié »")
}

func TestVulnsOf_GlobalLookupsAreBoundedPerPass(t *testing.T) {
	b := newBase(t)
	u := b.make([]M{svc(nil)})
	// identifiants tous distincts, de forme valide (alphabet des GHSA)
	const alphabet = "23456789cfghjmpqrvwx"
	var hits []textutil.Hit
	for i := 0; i < maxGlobalLookups+10; i++ {
		id := "GHSA-" + string(alphabet[i%len(alphabet)]) + string(alphabet[(i/len(alphabet))%len(alphabet)]) + "cc-2222-3333"
		hits = append(hits, textutil.Hit{K: "GHSA", T: id})
	}
	got := u.vulnsOf(nil, "2.5.0", citedIn([]textutil.Release{{Tag: "v2.6.0", Hits: hits}}, func(string) string { return "u" }))
	b.eq(len(got), maxGlobalLookups+10, "tous restent cités")
	b.eq(b.globalCalls(), maxGlobalLookups)
}

// La dernière release (pour TrimContradictions) : la plus haute version stable du cache, jamais un brouillon, une
// pré-version ou une étiquette illisible ; "" sans cache lisible.
func TestLatestCachedReleaseIsTheHighestStableVersion(t *testing.T) {
	b := newBase(t)
	u := b.make([]M{svc(M{"mode": "notify"})})
	rel := func(tag string, draft, pre bool) textutil.Release {
		return textutil.Release{Tag: tag, Draft: draft, Pre: pre}
	}
	u.state.Releases["a/b"] = &state.Feed[textutil.Release]{Ok: true, Items: []textutil.Release{
		rel("v0.21.1", false, false), rel("v0.21.2", false, false), rel("v0.22.0", true, false), rel("v0.23.0", false, true),
		rel("v0.24.0-rc1", false, false), rel("latest", false, false), rel("v0.20.0", false, false)}}
	b.eq(u.latestCachedRelease("a/b"), "0.21.2")
	u.state.Releases["a/b"].Ok = false
	b.eq(u.latestCachedRelease("a/b"), "", "cache en échec")
	b.eq(u.latestCachedRelease("x/y"), "", "jamais lu")
	u.state.Releases["a/b"] = &state.Feed[textutil.Release]{Ok: true, Items: []textutil.Release{rel("nightly", false, false)}}
	b.eq(u.latestCachedRelease("a/b"), "", "aucune étiquette lisible")
}
