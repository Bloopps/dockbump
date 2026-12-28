package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/fakeworld"
)

func (b *env) traefikConfig(name, content string) string {
	b.t.Helper()
	p := filepath.Join(b.tmp, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		b.t.Fatal(err)
	}
	return p
}

const crowdsecPluginYAML = `experimental:
  plugins:
    crowdsec:
      moduleName: github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin
      version: v1.7.1
`

func TestTraefikPlugins_ReportsNewerReleaseAndDedupes(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML+`    geoblock:
      moduleName: github.com/PascalAndY/geo-block
      version: v1.2.1
`)
	repo := "maxlerebourg/crowdsec-bouncer-traefik-plugin"
	b.releasesOf(repo, "e1", release(b.clock, "v1.8.1", ""), release(b.clock, "v1.7.1", ""))
	b.releasesOf("PascalAndY/geo-block", "e1", release(b.clock, "v1.1.4", "")) // plus ancienne : rien
	u := b.make([]M{svc(M{"traefik_config": cfg, "plugins": "notify"})})
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.posts), 1, b.logtext())
	c := b.posted()
	for _, want := range []string{"Plugins Traefik", "Nouvelle version d'un plugin Traefik : crowdsec", "v1.7.1 → v1.8.1",
		"https://github.com/" + repo + "/releases/tag/v1.8.1", "À installer manuellement"} {
		b.in(want, c)
	}
	b.notIn("geoblock", c)
	b.eq(len(b.world.Ups), 0, "la veille des plugins ne touche à aucun conteneur")
	// Une deuxième passe ne répète rien (état disque compris).
	b.cycle(u, true)
	b.eq(len(b.posts), 1)
	b.clock.days(1)
	b.cycle(b.make([]M{svc(M{"traefik_config": cfg, "plugins": "notify"})}), true)
	b.eq(len(b.posts), 1)
	// Une release encore plus récente crée une nouvelle alerte.
	b.releasesOf(repo, "e2", release(b.clock, "v1.9.0", ""), release(b.clock, "v1.8.1", ""), release(b.clock, "v1.7.1", ""))
	b.clock.days(1)
	b.cycle(b.make([]M{svc(M{"traefik_config": cfg, "plugins": "notify"})}), true)
	b.eq(len(b.posts), 2)
	b.in("v1.7.1 → v1.9.0", b.posted())
}

func TestTraefikPlugins_IgnoresDraftsPrereleasesOlderAndUnreadableTags(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML)
	b.releasesOf("maxlerebourg/crowdsec-bouncer-traefik-plugin", "e1",
		release(b.clock, "v2.0.0", "", relPre()),
		release(b.clock, "v1.9.0", "", relDraft()),
		release(b.clock, "v1.8.0-rc1", ""),
		release(b.clock, "nightly", ""),
		release(b.clock, "v1.7.1", ""),
		release(b.clock, "v1.6.0", ""))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.posts), 0)
}

func TestTraefikPlugins_MentionsSecurityFromReleaseNotes(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", `experimental:
  plugins:
    oidc-auth:
      moduleName: github.com/hslatman/oidc-auth
      version: v0.21.0
`)
	b.releasesOf("hslatman/oidc-auth", "e1", release(b.clock, "v0.24.0", "Fixes GHSA-qxcr-4rv3-v23r and CVE-2026-4242"))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.posts), 1, b.logtext())
	c := b.posted()
	b.in("oidc-auth", c)
	b.in("v0.21.0 → v0.24.0", c)
	b.in("GHSA-qxcr-4rv3-v23r", c)
	b.in("CVE-2026-4242", c)
}

// Cas réel du 17/12 : oidc-auth v0.24.0 en place, GHSA annoncé dans v0.25.0, rien dans v0.25.1 (la dernière).
// L'alerte doit citer l'avis des releases sautées, mais pas ceux d'une release déjà en place, plus ancienne ou
// pré-version.
func TestTraefikPlugins_CitesSecurityFromEverySkippedRelease(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", `experimental:
  plugins:
    oidc-auth:
      moduleName: github.com/sevensolutions/traefik-oidc-auth
      version: v0.24.0
`)
	b.releasesOf("sevensolutions/traefik-oidc-auth", "e1",
		release(b.clock, "v0.26.0-rc1", "Fixes GHSA-2222-3333-4444", relPre()),
		release(b.clock, "v0.25.1", "fix: callback uri"),
		release(b.clock, "v0.25.0", "fix for GHSA-963c-6qjj-qqrp"),
		release(b.clock, "v0.24.0", "fix GHSA-h448-jxrw-w73v"),
		release(b.clock, "v0.23.0", "Fixes CVE-2026-1111"))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.posts), 1, b.logtext())
	c := b.posted()
	b.in("v0.24.0 → v0.25.1", c)
	b.in("GHSA-963c-6qjj-qqrp", c)
	b.notIn("GHSA-h448-jxrw-w73v", c)
	b.notIn("CVE-2026-1111", c)
	b.notIn("GHSA-2222-3333-4444", c)
}

// Le simple La sécurité est mentionnée (signal faible) ne suffit pas à annoncer un correctif de sécurité.
func TestTraefikPlugins_WeakSecurityWordIsNotCited(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML)
	b.releasesOf("maxlerebourg/crowdsec-bouncer-traefik-plugin", "e1",
		release(b.clock, "v1.8.4", "mark the ban responses no-store (security hardening)"))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.posts), 1, b.logtext())
	b.in("v1.7.1 → v1.8.4", b.posted())
	b.notIn("Sécurité mentionnée", b.posted())
}

func TestTraefikPlugins_UnreadableConfigAlertsOnce(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(b *env) string
		want string
	}{
		{"fichier absent", func(b *env) string { return filepath.Join(b.tmp, "absent.yml") }, "introuvable"},
		{"format inconnu", func(b *env) string { return b.traefikConfig("traefik.conf", "experimental: {}") }, "format inconnu"},
		{"indentation tabulation", func(b *env) string {
			return b.traefikConfig("bad.yml", "experimental:\n\tplugins:\n")
		}, "tabulation"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBase(t)
			b.traefik()
			cfg := c.make(b)
			u := b.make([]M{svc(M{"traefik_config": cfg})})
			b.eq(b.cycle(u, true), 0)
			b.eq(len(b.posts), 1, b.logtext())
			b.in("Plugins Traefik illisibles : traefik", b.posted())
			b.in(c.want, b.posted())
			b.cycle(u, true)
			b.eq(len(b.posts), 1, "alerte unique")
		})
	}
}

func TestTraefikPlugins_MissingOrUnreadableVersionAlertsOnce(t *testing.T) {
	for _, version := range []string{"", "latest", "main"} {
		name := version
		if name == "" {
			name = "absente"
		}
		t.Run(name, func(t *testing.T) {
			b := newBase(t)
			b.traefik()
			content := "experimental:\n  plugins:\n    p:\n      moduleName: github.com/a/b\n"
			if version != "" {
				content += "      version: " + version + "\n"
			}
			cfg := b.traefikConfig("traefik.yml", content)
			u := b.make([]M{svc(M{"traefik_config": cfg})})
			b.eq(b.cycle(u, true), 0)
			b.cycle(u, true)
			b.eq(len(b.posts), 1)
			b.in("Plugin Traefik non vérifié : p", b.posted())
			b.in("ne peuvent pas être recherchées", b.posted())
			b.eq(len(b.ghCalls), 0, "aucune requête GitHub quand la version est illisible")
		})
	}
}

func TestTraefikPlugins_NonGitHubModuleIsNotAlerted(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", "experimental:\n  plugins:\n    local:\n      moduleName: gitlab.com/a/b\n      version: v1.0.0\n    local2:\n      moduleName: gitlab.com/c/d\n")
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.posts), 0)
	b.in("hors GitHub", b.logtext())
	b.eq(len(b.ghCalls), 0)
}

func TestTraefikPlugins_CheckLogsWithoutSendingOrPersisting(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML)
	b.releasesOf("maxlerebourg/crowdsec-bouncer-traefik-plugin", "e1", release(b.clock, "v1.8.1", ""))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, false), 0)
	b.eq(len(b.posts), 0)
	b.in("Plugins Traefik : ", b.logtext())
	b.eq(len(u.state.Alerts), 0, "check ne mémorise rien")
	// Le passage run envoie ensuite l'alerte.
	b.cycle(u, true)
	b.eq(len(b.posts), 1)
}

func TestTraefikPlugins_NeverAcceleratesOrAppliesImageUpdate(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.newRemote(2)
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML)
	b.releasesOf("maxlerebourg/crowdsec-bouncer-traefik-plugin", "e1", release(b.clock, "v1.8.1", ""))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.world.Ups), 0, "le délai de l'image reste intact")
	b.in("différée", b.logtext())
	b.eq(len(b.posts), 1)
	b.in("Plugins Traefik", b.posted())
	b.clock.days(3.1)
	b.eq(b.cycle(u, true), 0)
	b.eq(len(b.world.Ups), 1, "seul le délai normal déclenche la mise à jour")
}

func TestTraefikPlugins_HeldOrStoppedServiceIsNotChecked(t *testing.T) {
	for _, mode := range []string{"hold", "stopped"} {
		t.Run(mode, func(t *testing.T) {
			b := newBase(t)
			b.traefik()
			cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML)
			if mode == "stopped" {
				b.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}].Status = "exited"
			}
			u := b.make([]M{svc(M{"traefik_config": cfg})})
			if mode == "hold" {
				b.hold(u, true, "traefik")
			}
			b.eq(b.cycle(u, true), 0)
			b.eq(len(b.ghCalls), 0)
			b.eq(len(b.posts), 0)
		})
	}
}

func TestTraefikPlugins_TOMLConfig(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.toml", `[experimental.plugins.crowdsec]
  moduleName = "github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin"
  version = "v1.7.1"
`)
	b.releasesOf("maxlerebourg/crowdsec-bouncer-traefik-plugin", "e1", release(b.clock, "v1.8.1", ""))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, true), 0)
	b.in("v1.7.1 → v1.8.1", b.posted())
}

func TestTraefikPlugins_TitlesAndLevels(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML)
	b.releasesOf("maxlerebourg/crowdsec-bouncer-traefik-plugin", "e1", release(b.clock, "v1.8.1", ""))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.cycle(u, true)
	c := b.posted()
	b.ok(strings.HasPrefix(c, "⚠️"), "niveau avertissement : "+c)
	b.in("🔌 **Plugins Traefik**", c)
	b.notIn("alertes seulement", c)
}

// ── failles des plugins (lues par la page, jamais envoyées) ─────────────────

const examplePluginYAML = `experimental:
  plugins:
    auth:
      moduleName: github.com/example/traefik-auth
      version: v0.24.0
    geo:
      moduleName: github.com/example/geo-block
      version: v1.2.1
    local:
      moduleName: example.org/not-on-github
      version: v1.0.0
`

func TestTraefikPlugins_AdvisoriesOfTheDeclaredVersionAreKept(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", examplePluginYAML)
	// avis du dépôt du plugin : l'un touche v0.24.0, l'autre non, un troisième est vieux (aucun filtre de date)
	b.repoAdvs("example/traefik-auth",
		b.adv(advGHSA(ghsaA), advSev("medium"), advHours(24*400), advRange("< 0.25.0"), advCVE(""), advSummary("Contournement du filtre")),
		b.adv(advGHSA(ghsaC), advRange("< 0.20.0"), advCVE("CVE-2026-3333")))
	b.releasesOf("example/traefik-auth", "e1",
		release(b.clock, "v0.25.1", "rien ici"),
		release(b.clock, "v0.25.0", "Corrige "+ghsaA+" et "+ghsaB),
		release(b.clock, "v0.24.0", ""))
	// ghsaB : cité par la release, absent du dépôt, publié dans la base globale
	b.ghGlobal[ghsaB] = ghReply{200, globalAdv(ghsaB, "CVE-2026-2222", "high", "Faille d'une dépendance", "example.org/dep", ""), "g"}
	b.releasesOf("example/geo-block", "e2", release(b.clock, "v1.2.1", ""))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, false), 0, b.logtext())

	infos := u.plugins["traefik"]
	b.eq(len(infos), 3, "un enregistrement par plugin déclaré")
	auth := infos[0]
	b.eq(auth.Name, "auth")
	b.eq(auth.Module, "github.com/example/traefik-auth")
	b.eq(auth.Version, "v0.24.0")
	b.eq(auth.Repo, "example/traefik-auth")
	b.eq(auth.Latest, "v0.25.1")
	b.eq(auth.URL, "https://github.com/example/traefik-auth/releases/tag/v0.25.1")
	b.eq(len(auth.Vulns), 2, b.logtext())
	a, g := auth.Vulns[0], auth.Vulns[1]
	b.eq(a.ID, ghsaA)
	b.eq(a.Source, VulnRepo)
	b.eq(a.Sev, "medium")
	b.eq(a.Summary, "Contournement du filtre")
	b.eq(a.Patched, "3.6.3", "version corrigée de l'avis du dépôt")
	b.eq(a.FixedTag, "v0.25.0", "release la plus ancienne qui cite l'avis")
	b.eq(a.FixedURL, "https://github.com/example/traefik-auth/releases/tag/v0.25.0")
	b.eq(g.ID, ghsaB)
	b.eq(g.Source, VulnGlobal)
	b.eq(g.Pkg, "example.org/dep")
	b.eq(g.FixedTag, "v0.25.0")
	// plugin sans avis, à jour : enregistré, sans faille
	geo := infos[1]
	b.eq(geo.Repo, "example/geo-block")
	b.eq(geo.Latest, "")
	b.eq(len(geo.Vulns), 0)
	// module hors GitHub : enregistré tel quel, sans dépôt
	b.eq(infos[2].Repo, "")
	b.eq(infos[2].Module, "example.org/not-on-github")
}

func TestTraefikPlugins_VulnerableWithNoNewerReleaseStillListsTheAdvisory(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", examplePluginYAML)
	b.repoAdvs("example/geo-block", b.adv(advGHSA(ghsaA), advRange("<= 1.2.1"), advHours(24*90)))
	b.releasesOf("example/geo-block", "e", release(b.clock, "v1.2.1", ""))
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.cycle(u, false)
	geo := u.plugins["traefik"][1]
	b.eq(geo.Latest, "")
	b.eq(len(geo.Vulns), 1, "faille sans correctif publié")
	b.eq(geo.Vulns[0].FixedTag, "")
}

// Les notifications ne changent pas : les avis des plugins ne partent pas en message.
func TestTraefikPlugins_AdvisoriesDoNotChangeTheNotification(t *testing.T) {
	post := func(withAdvisories bool) string {
		b := newBase(t)
		b.traefik()
		cfg := b.traefikConfig("traefik.yml", examplePluginYAML)
		if withAdvisories {
			b.repoAdvs("example/traefik-auth", b.adv(advGHSA(ghsaA), advRange("< 0.25.0")))
		}
		b.releasesOf("example/traefik-auth", "e1", release(b.clock, "v0.25.0", "Corrige "+ghsaA), release(b.clock, "v0.24.0", ""))
		u := b.make([]M{svc(M{"traefik_config": cfg})})
		b.eq(b.cycle(u, true), 0)
		return b.posted()
	}
	with, without := post(true), post(false)
	if with != without {
		t.Errorf("messages différents :\n--- avec avis\n%s\n--- sans avis\n%s", with, without)
	}
	if !strings.Contains(with, "Nouvelle version d'un plugin Traefik : auth") {
		t.Errorf("l'alerte habituelle manque :\n%s", with)
	}
}

// ── plugins à jour (lus par la page) ────────────────────────────────────────

func TestTraefikPlugins_UpToDateOnesAreExposedWithTheirVersion(t *testing.T) {
	b := newBase(t)
	b.traefik()
	cfg := b.traefikConfig("traefik.yml", examplePluginYAML+`    late:
      moduleName: github.com/example/late
      version: v2.0.0
    odd:
      moduleName: github.com/example/odd
      version: latest
    down:
      moduleName: github.com/example/down
      version: v1.0.0
`)
	b.releasesOf("example/traefik-auth", "e1", release(b.clock, "v0.24.0", ""), release(b.clock, "v0.23.0", "")) // à jour
	b.releasesOf("example/geo-block", "e2", release(b.clock, "v1.2.1", ""), release(b.clock, "v1.2.0-rc1", ""))  // à jour
	b.releasesOf("example/late", "e3", release(b.clock, "v2.1.0", ""))                                           // en retard
	b.ghRel["example/down"] = ghReply{code: 500}                                                                 // flux illisible
	u := b.make([]M{svc(M{"traefik_config": cfg})})
	b.eq(b.cycle(u, false), 0, b.logtext())
	by := map[string]PluginInfo{}
	for _, p := range u.plugins["traefik"] {
		by[p.Name] = p
	}
	b.eq(len(by), 6)
	b.eq(by["auth"].UpToDate, true)
	b.eq(by["auth"].Version, "v0.24.0")
	b.eq(by["auth"].Module, "github.com/example/traefik-auth")
	b.eq(by["geo"].UpToDate, true)
	b.eq(by["late"].UpToDate, false, "en retard")
	b.eq(by["late"].Latest, "v2.1.0")
	b.eq(by["odd"].UpToDate, false, "version illisible : on ne sait pas")
	b.eq(by["down"].UpToDate, false, "releases illisibles : on ne sait pas")
	b.eq(by["local"].UpToDate, false, "module hors GitHub : on ne sait pas")
}
