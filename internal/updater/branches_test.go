package updater

import (
	"testing"

	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/state"
)

// cacheAdv : un avis du dépôt example/cache, avec sa plage et ses versions corrigées.
func (b *env) cacheAdv(id, rng string, patched any) M {
	a := b.adv(advGHSA(id), advCVE(""), advRange(rng))
	a["vulnerabilities"] = []any{M{"vulnerable_version_range": rng, "patched_versions": patched}}
	return a
}

// newCache : un service en 8.1.10, à jour pour son étiquette, et les avis de son dépôt.
func newCache(t *testing.T, tag string) *env {
	b := newBase(t)
	b.world.Add("cache", "/stack/cache", "cache", "example.org/cache:"+tag, 1, fakeworld.WithVersion("8.1.10"))
	b.world.Registry["example.org/cache:"+tag] = manifest(1)
	return b
}

func cacheSvc(extra M) M {
	kw := M{"mode": "notify", "stack": "cache"}
	for k, v := range extra {
		kw[k] = v
	}
	return svcN("cache", "/stack/cache", "cache", kw)
}

// Un avis corrigé dans chaque branche (« 9.0.2, 8.1.6 ») ne touche plus une 8.1.10 : ni la page ni les alertes n'en parlent.
func TestBranches_AFlawFixedInTheInstalledBranchIsNotShown(t *testing.T) {
	b := newCache(t, "8")
	b.gh["example/cache"] = ghReply{200, []any{b.cacheAdv(ghsaA, "<= 9.0.1", "9.0.2, 8.1.6, 8.0.7"), b.cacheAdv(ghsaB, "<= 9.1.3", "9.1.4, 8.1.11")}, "e"}
	u := b.mkPage([]M{cacheSvc(M{"advisories": []string{"example/cache"}})})
	vulns := u.vulnsOf([]string{"example/cache"}, "8.1.10", nil)
	b.eq(len(vulns), 1)
	b.eq(vulns[0].ID, ghsaB)
	b.eq(vulns[0].Patched, "8.1.11", "la version corrigée de la branche installée")
	b.cycle(u, true)
	b.notIn(ghsaA, b.posted())
	b.in(ghsaB, b.posted())
}

// Une limite par branche (« <= 9.0.4, <= 8.1.20 ») touche bien une 8.1.10 : lue comme un ET, elle ne l'était pas.
func TestBranches_AFlawWithOneLimitPerBranchIsReported(t *testing.T) {
	b := newCache(t, "8")
	b.gh["example/cache"] = ghReply{200, []any{b.cacheAdv(ghsaA, "<= 9.0.4, <= 8.1.20, <= 7.2.13", "9.0.5, 8.1.21, 7.2.14")}, "e"}
	b.cycle(b.make([]M{cacheSvc(M{"advisories": []string{"example/cache"}})}), true)
	b.in(ghsaA, b.posted())
	b.in("Faille de sécurité sans correctif", b.posted(), "le tag « 8 » donnera la 8.1.21 : il n'y a qu'à attendre")
}

// Le correctif existe, mais hors de l'étiquette : le message le dit au lieu d'« aucune image corrigée ».
func TestBranches_AFixOutsideTheTagIsNamed(t *testing.T) {
	const none = "Aucune image corrigée n'est encore disponible"
	for _, c := range []struct {
		name, tag string
		patched   []any
		want      string
	}{
		{"autre majeure", "8", []any{"9.0.9"}, "Correctif publié dans la version 9.0.9 (version majeure), que le tag « 8 » ne donnera pas"},
		{"autre branche", "8.1", []any{"8.2.1"}, "Correctif publié dans la version 8.2.1, que le tag « 8.1 » ne donnera pas"},
		{"étiquette complète", "8.1.10", []any{"8.1.11"}, "Correctif publié dans la version 8.1.11, que le tag « 8.1.10 » ne donnera pas"},
		{"une partie", "8", []any{"9.0.9", nil}, "Correctif publié pour 1 faille sur 2 dans la version 9.0.9"},
		{"la plus haute", "8", []any{"9.0.9", "9.1.2"}, "Correctif publié dans la version 9.1.2"},
		{"l'étiquette la donnera", "8", []any{"8.2.1"}, none},
		{"étiquette flottante", "latest", []any{"9.0.9"}, none},
		{"aucun correctif", "8", []any{nil}, none},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newCache(t, c.tag)
			var list []any
			for i, p := range c.patched {
				list = append(list, b.cacheAdv([]string{ghsaA, ghsaB}[i], "<= 8.1.10", p))
			}
			b.gh["example/cache"] = ghReply{200, list, "e"}
			u := b.make([]M{cacheSvc(M{"advisories": []string{"example/cache"}})})
			b.cycle(u, true)
			b.cycle(u, true)
			b.eq(len(b.posts), 1, "une seule alerte")
			b.in(c.want, b.posted())
			if c.want != none {
				b.notIn(none, b.posted())
				b.in("tag à changer", b.posted())
			}
		})
	}
}

// Dépôt pas sûr : les failles sont peut-être celles d'un autre projet. Rien n'est affirmé, et elles sont dans « À vérifier ».
func TestBranches_FlawsOfAnUnsureRepoAreToBeChecked(t *testing.T) {
	b := newCache(t, "8")
	b.gh["example/cache"] = ghReply{200, []any{b.cacheAdv(ghsaA, "<= 8.1.10", "9.0.9")}, "e"}
	u := b.make([]M{cacheSvc(nil)})
	u.state.Repos["cache"] = &state.Repo{At: b.clock.now(), Digest: dg(1), Level: "probable", Repo: "example/cache", Source: "étiquette de l'image", Others: []string{"example/other"}}
	b.cycle(u, true)
	b.in("Faille de sécurité à vérifier : cache 8.1.10", b.posted())
	b.in("publiées par example/cache, dépôt GitHub à confirmer", b.posted())
	b.in("`sudo dockbump edit cache`", b.posted())
	b.notIn("sans correctif", b.posted())
	b.notIn("Aucune image corrigée", b.posted())
	b.notIn("tag à changer", b.posted())
	b.in("guess|cache|8.1.10 est peut-être touchée par "+ghsaA+" (élevée), d'après example/cache, dépôt GitHub à confirmer", facts(u.View().Check))
	b.notIn(ghsaA, facts(u.View().Read), "rien n'est affirmé dans « À lire »")
}

// Le raccourci du délai lit la branche : la 3.6.3 corrige la branche 3.6, même si l'avis dit « <= 3.7.1 ». Et il ne s'ouvre pas quand
// la branche n'est corrigée que plus tard.
func TestBranches_FastTrackFollowsTheBranchFix(t *testing.T) {
	for patched, ups := range map[string]int{"3.7.2, 3.6.3": 1, "3.7.2, 3.6.4": 0, "3.7.2, 3.5.9": 0, "3.7.2": 0} {
		t.Run(patched, func(t *testing.T) {
			b := newSec(t) // 3.6.2 en cours, 3.6.3 proposée
			b.gh["traefik/traefik"] = ghReply{200, []any{b.cacheAdv(ghsaA, "<= 3.7.1", patched)}, "e"}
			u := b.mkSec(nil)
			b.cycle(u, true)
			b.eq(len(b.world.Ups), 0, "jamais instantané")
			b.clock.days(7.0 / 24)
			b.cycle(u, true)
			b.eq(len(b.world.Ups), ups)
		})
	}
}
