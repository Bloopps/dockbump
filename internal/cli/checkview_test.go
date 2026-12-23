package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/updater"
)

func sampleView() *updater.View {
	absent := func(svc string) updater.Fact {
		return updater.Fact{Mark: updater.MarkErr, Who: "boutique/" + svc, Text: "image introuvable sur ghcr.io : privée sans identifiants lisibles, ou construite sur l'hôte", Login: "ghcr.io"}
	}
	return &updater.View{Services: 6,
		New:  []updater.Fact{{Mark: updater.MarkWait, Who: "cuisine_kasm/https", Text: "2.11.7 → 2.11.9 · dans 11 h (délai 1 j)"}},
		Read: []updater.Fact{{Mark: updater.MarkWeak, Who: "immich/server", Text: "4.0.0 cite « security », sans faille nommée"}, {Mark: updater.MarkSec, Who: "traefik/crowdsec", Text: "1.8.3 annonce : « Security Fixes » (en cours : 1.8.1)", More: []string{"https://github.com/crowdsecurity/crowdsec/releases/tag/v1.8.3"}}},
		Check: []updater.Fact{{Mark: updater.MarkInfo, Who: "essaiweb/server", Text: "conteneur arrêté (exited), non touché"},
			absent("egress"), absent("web"), {Mark: updater.MarkWarn, Who: "goaccess/goaccess", Text: "version introuvable"}},
		UpToDate: []updater.Fact{{Who: "beszel/beszel", Text: "0.21.2"}, {Who: "traefik/crowdsec", Text: "1.8.1"}, {Who: "goaccess/goaccess"}},
		Excluded: []updater.Fact{{Who: "immich/database", Text: "base de données"}, {Who: "portabase/db", Text: "base de données"}, {Who: "boutique/db", Text: "image épinglée par digest dans le compose"}},
	}
}

func renderLines(on bool, width int) []string {
	var out []string
	renderView(palette{on: on}, sampleView(), "check", time.Date(2026, 12, 19, 10, 42, 0, 0, time.UTC), "/var/lib/dockbump/docker", width, func(s string) {
		out = append(out, ansi.ReplaceAllString(s, ""))
	})
	return out
}

// Journal (hors terminal) : une ligne par fait, chaque ligne commençant par sa rubrique ; même pile, même ligne :
// fusionnées ; la commande docker login vient avec le registre.
func TestRenderViewPlain(t *testing.T) {
	got := strings.Join(renderLines(false, 0), "\n")
	want := `check : 6 services · 1 nouvelle version · 2 à lire · 3 à vérifier · 3 à jour (observation : rien n'est installé)
nouvelle version : cuisine_kasm/https 2.11.7 → 2.11.9 · dans 11 h (délai 1 j)
à lire : traefik/crowdsec 1.8.3 annonce : « Security Fixes » (en cours : 1.8.1) · https://github.com/crowdsecurity/crowdsec/releases/tag/v1.8.3
à lire : immich/server 4.0.0 cite « security », sans faille nommée
à vérifier : boutique (2 services) image introuvable sur ghcr.io : privée sans identifiants lisibles, ou construite sur l'hôte · egress · web · sudo env DOCKER_CONFIG=/var/lib/dockbump/docker docker login ghcr.io -u <compte> --password-stdin
à vérifier : goaccess/goaccess version introuvable
à vérifier : essaiweb/server conteneur arrêté (exited), non touché
à jour : beszel 0.21.2, traefik/crowdsec 1.8.1, goaccess
écartés d'office : base de données : immich/database, portabase/db ; image épinglée par digest dans le compose : boutique/db`
	if got != want {
		t.Fatalf("obtenu :\n%s\nattendu :\n%s", got, want)
	}
}

// Terminal : en bandeau, les marques graves d'abord ; une commande ou un lien n'est jamais replié, le texte l'est.
func TestRenderViewTerminal(t *testing.T) {
	lines := renderLines(true, 80)
	got := strings.Join(lines, "\n")
	for _, want := range []string{
		" dockbump · check   6 services · 19 déc. 10:42\n                    observation : rien n'est installé",
		" ◆ Nouvelles versions\n │  ⏳ cuisine_kasm/https  2.11.7 → 2.11.9 · dans 11 h (délai 1 j)\n ╰─",
		" ◆ À lire\n │  🔒 traefik/crowdsec  1.8.3 annonce",
		" │  ✗  boutique (2 services)  image introuvable sur ghcr.io : privée sans\n │                            identifiants lisibles, ou construite sur l'hôte\n",
		"\n │                            egress · web\n │                            sudo env DOCKER_CONFIG=/var/lib/dockbump/docker docker login ghcr.io -u <compte> --password-stdin\n",
		" ✓  À jour (3)            beszel 0.21.2 · traefik/crowdsec 1.8.1 · goaccess",
		" ·  Écartés d'office (3)  base de données : immich/database, portabase/db\n                          image épinglée",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%q absent de :\n%s", want, got)
		}
	}
	for _, l := range lines {
		if visible(l) > 80 && !strings.Contains(l, "sudo ") && !strings.Contains(l, "https://") {
			t.Errorf("ligne plus large que le terminal : %q", l)
		}
	}
	if strings.Index(got, "✗  boutique") > strings.Index(got, "·  essaiweb") || strings.Index(got, "🔒") > strings.Index(got, "·  immich") {
		t.Errorf("les marques graves d'abord :\n%s", got)
	}
}

func TestFrenchTime(t *testing.T) {
	if got := frenchTime(time.Date(2026, 8, 3, 7, 5, 0, 0, time.UTC)); got != "3 août 07:05" {
		t.Fatal(got)
	}
}

// check et run se lisent dans leur vue : le journal détaillé du cœur n'est pas affiché ; les autres commandes le gardent.
func TestCycleCommandsHideTheEngineLog(t *testing.T) {
	for cmd, shown := range map[string]bool{"check": false, "run": false, "now": true} {
		r := newRig(t, "[app]\n")
		_, deps := r.record()
		r.run(cmd, "app")
		if deps.Log == nil {
			t.Fatalf("%s : le cœur n'a pas été construit\n%s%s", cmd, r.out, r.errOut)
		}
		deps.Log("ligne du cœur")
		if strings.Contains(r.out.String(), "ligne du cœur") != shown {
			t.Errorf("%s : journal du cœur affiché = %v, attendu %v", cmd, !shown, shown)
		}
	}
}
