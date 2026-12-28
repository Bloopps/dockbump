package updater

import (
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/state"
)

// facts : les lignes d'une rubrique, « marque|qui|texte|suite… », pour comparer d'un coup.
func facts(list []Fact) string {
	var out []string
	for _, f := range list {
		out = append(out, strings.Join(append([]string{f.Mark, f.Who, f.Text}, f.More...), "|"))
	}
	return strings.Join(out, "\n")
}

// Un service à jour donne sa version ; une nouvelle image en attente dit d'où à où et dans combien de temps ; prête,
// elle dit quand elle sera prise ; appliquée, elle passe dans « Faites » avec la vérification et le nettoyage.
func TestView_FromUpToDateToDone(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.world.Labels["id-traefik-old"] = map[string]any{"org.opencontainers.image.version": "v3.6.2"}
	b.vers = map[string]string{"traefik:v3.6@" + dg(2): "v3.6.3"}
	u := b.make([]M{svc(M{"cooldown": "3d"})})
	b.cycle(u, false)
	v := u.View()
	b.eq(facts(v.UpToDate), "|traefik|3.6.2")
	b.eq(len(v.New)+len(v.Done), 0)
	b.ok(!v.Apply)

	b.newRemote(2)
	b.cycle(u, false)
	b.eq(facts(u.View().New), "wait|traefik|3.6.2 → 3.6.3 · installation dans 3 j (délai 3 j)")
	b.eq(len(u.View().UpToDate), 0)

	b.clock.days(3.1)
	b.cycle(u, false)
	b.eq(facts(u.View().New), "ready|traefik|3.6.2 → 3.6.3 · prête, sera installée à la prochaine vérification automatique")

	b.cycle(u, true)
	v = u.View()
	b.eq(len(v.New), 0, "appliquée : dans « Faites », plus dans « Nouvelles versions »")
	b.eq(len(v.Done), 1)
	b.eq(v.Done[0].Mark, MarkOK)
	b.eq(v.Done[0].Who, "traefik")
	b.in("3.6.2 → ", v.Done[0].Text)
	b.in("vérifié", strings.Join(v.Done[0].More, "\n"), "la vérification")
	b.in("image précédente supprimée", strings.Join(v.Done[0].More, "\n"), "le nettoyage")
	b.notIn("traefik : ", strings.Join(v.Done[0].More, "\n"), "le nom n'est pas répété")
}

// En notify, ni décompte ni « prête » : la version est disponible, avec la commande à lancer.
func TestView_InNotifyANewVersionIsSimplyAvailable(t *testing.T) {
	b, u := pendingSetup(t, nil)
	b.cycle(u, false)
	b.eq(facts(u.View().New), "ready|traefik|3.6.2 → 3.6.3 · disponible|sudo dockbump now traefik --yes")
	b.clock.days(2)
	b.cycle(u, false)
	b.eq(facts(u.View().New), "ready|traefik|3.6.2 → 3.6.3 · disponible depuis 2 j|sudo dockbump now traefik --yes")
}

// Un redémarrage raté : « Faites » en échec, avec la raison et la façon de revenir en arrière.
func TestView_FailedUpdateIsDoneWithItsReason(t *testing.T) {
	b := newBase(t)
	u := b.goFailure(nil)
	b.world.FailUp[id(2)] = true
	b.cycle(u, true)
	v := u.View()
	b.eq(len(v.Done), 1)
	b.eq(v.Done[0].Mark, MarkFail)
	b.in("ne démarre pas avec la nouvelle image", v.Done[0].Text)
	more := strings.Join(v.Done[0].More, "\n")
	b.in("Image précédente conservée", more)
	b.in("Pour revenir", more)
	b.eq(len(v.New), 0)
}

// Ce qui empêche de surveiller : image inconnue du registre (avec le registre, pour la commande docker login), service
// arrêté, en pause ; et ce qui est écarté d'office.
func TestView_UnwatchedServices(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.world.FailRegistry["traefik:v3.6"] = true
	b.absent = map[string]bool{"traefik:v3.6": true}
	u := b.make([]M{svc(nil)}, mk{Tool: "regctl"})
	u.skipped = []Skipped{{"traefik/db", "base de données : une montée de version peut exiger une migration"}}
	b.cycle(u, false)
	v := u.View()
	b.eq(len(v.Check), 1)
	b.eq(v.Check[0].Mark, MarkErr)
	b.eq(v.Check[0].Login, "docker.io")
	b.in("image introuvable sur docker.io", v.Check[0].Text)
	b.eq(facts(v.Excluded), "|traefik/db|base de données")

	b = newStopped(t)
	b.stop("exited")
	u = b.mkStopped(nil)
	b.cycle(u, false)
	b.eq(facts(u.View().Check), "info|traefik|conteneur arrêté (exited), non vérifié")

	b = newBase(t)
	b.traefik()
	u = b.make([]M{svc(nil)})
	u.state.Holds = []string{"traefik"}
	b.cycle(u, false)
	b.eq(facts(u.View().Check), "info|traefik|en pause|sudo dockbump unhold traefik")
}

// Dépôt GitHub deviné ou absent, version introuvable : « À vérifier », avec le réglage qui le corrige.
func TestView_WatchLimits(t *testing.T) {
	for level, want := range map[string]string{
		"probable": "guess|traefik|dépôt GitHub à confirmer : acme/proxy (trouvé par : description Docker Hub)|Pour le confirmer, ouvrez « Réglages avancés », puis « Dépôt GitHub » :|sudo dockbump edit traefik",
		"none":     "warn|traefik|dépôt GitHub introuvable : les failles de sécurité et les notes de version ne sont pas vérifiées|Pour l'indiquer, ouvrez « Réglages avancés », puis « Dépôt GitHub » :|sudo dockbump edit traefik",
	} {
		b := newBase(t)
		b.traefik()
		u := b.make([]M{svc(nil)})
		repo := "acme/proxy"
		if level == "none" {
			repo = ""
		}
		u.state.Repos["traefik"] = &state.Repo{At: b.clock.now(), Digest: dg(1), Level: level, Repo: repo, Source: "description Docker Hub"}
		b.cycle(u, false)
		got := facts(u.View().Check)
		b.in(want, got, level)
		if level == "none" { // une base de données : rien à corriger, rien à dire
			u.cfg.Services[0].Database = true
			b.cycle(u, false)
			if got := facts(u.View().Check); strings.Contains(got, "dépôt GitHub") {
				t.Errorf("base de données : %s", got)
			}
		}
		if level == "probable" {
			b.in("warn|traefik|version installée inconnue : les failles de sécurité ne sont pas vérifiées", got)
		}
	}
}

// Notes de release : une ligne par service pour toutes les releases qui annoncent des failles corrigées, avec les
// identifiants et les liens ; le La sécurité est mentionnée seul est un signal faible, à part.
func TestView_ReleaseNotesOneLinePerService(t *testing.T) {
	b := newRel(t)
	b.releases("e1", release(b.clock, "v3.7.14", "Fixes CVE-2026-1111"), release(b.clock, "v3.7.15", "Fixes GHSA-qxcr-4rv3-v23r"),
		release(b.clock, "v3.7.16", "Improved security"))
	u := b.mkRel(rel{})
	b.cycle(u, false)
	got := facts(u.View().Read)
	b.in("sec|traefik|3.7.14 et 3.7.15 corrigent des failles de sécurité (version installée : 3.7.13)|CVE-2026-1111 · GHSA-qxcr-4rv3-v23r|"+
		"https://github.com/traefik/traefik/releases/tag/v3.7.14|https://github.com/traefik/traefik/releases/tag/v3.7.15", got)
	b.in("weak|traefik|3.7.16 mentionne la sécurité, sans faille identifiée|https://github.com/traefik/traefik/releases/tag/v3.7.16", got)
	b.eq(strings.Count(got, "\n"), 1, "deux lignes : les failles, le signal faible")
}

// Un correctif de sécurité confirmé : « À lire » le dit, « Nouvelles versions » montre le délai raccourci.
func TestView_SecurityFix(t *testing.T) {
	b := newDigestSec(t)
	b.vers["traefik:v3.6@"+dg(1)] = "v3.6.2"
	b.vers["traefik:v3.6@"+dg(2)] = "v3.6.3"
	u := b.mkSec(nil)
	b.cycle(u, true)
	read := facts(u.View().Read)
	b.in("sec|traefik|", read)
	b.in("corrigé dans 3.6.3 (version installée : 3.6.2). Délai réduit à", read)
	b.in("https://github.com/advisories/GHSA-", read)
	b.in("(délai réduit) · correctif de sécurité GHSA-", facts(u.View().New))
}

// Hors check / run, rien n'est rangé (NowCmd, Hold n'ont pas de vue).
func TestView_OnlyForCycles(t *testing.T) {
	b := newBase(t)
	b.traefik()
	u := b.make([]M{svc(nil)})
	b.ok(u.View() == nil)
	u.add(secCheck, Fact{Text: "x"}) // sans vue : sans effet, sans panique
	b.ok(u.View() == nil)
}
