package updater

import (
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/state"
)

// Les commandes compose reprennent le projet et les fichiers d'environnement détectés (étiquettes du conteneur).
func TestDetected_ComposeCommandsCarryProjectAndEnvFiles(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.newRemote(2)
	u := b.make([]M{svc(M{"cooldown": "0s"})})
	s := u.cfg.Services[0]
	s.Project, s.EnvFiles = "traefik", []string{"/srv/env/.env.local"}
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 1)
	ups := b.cmds("docker", "compose")
	b.ok(len(ups) > 0, "commandes compose")
	for _, c := range ups {
		j := strings.Join(c, " ")
		b.in("docker compose -p traefik --project-directory /stack/traefik --env-file /srv/env/.env.local ", j)
	}
}

// Un service que la détection n'a pas pu établir est une ERREUR, signalée une fois, sans aucune commande docker.
func TestDetected_ProblemIsAnErrorReportedOnce(t *testing.T) {
	b := newBase(t)
	b.traefik()
	u := b.make([]M{svc(nil)})
	u.cfg.Services[0].Problem = "présent dans le fichier compose, mais aucun conteneur n'existe"
	calls := len(b.world.Calls)
	b.eq(b.cycle(u, true), 1)
	b.eq(len(b.world.Calls), calls, "aucune commande pour un service en problème")
	b.in("aucun conteneur n'existe", b.posted())
	b.cycle(u, true)
	b.eq(strings.Count(b.posted(), "aucun conteneur n'existe"), 1, "une seule fois")
}

// Image que le registre ne connaît pas (construite sur l'hôte, ou privée sans identifiants) : ignorée avec sa
// raison, dite une fois ; une panne du registre reste une erreur.
func TestDetected_ImageUnknownToRegistryIsSkippedNotAnError(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.world.FailRegistry["traefik:v3.6"] = true
	b.absent = map[string]bool{"traefik:v3.6": true}
	u := b.make([]M{svc(nil)}, mk{Tool: "regctl"})
	b.eq(b.cycle(u, true), 0, "pas une erreur")
	b.in("Service non vérifié : traefik", b.posted())
	b.in("introuvable sur son registre", b.posted())
	b.cycle(u, true)
	b.eq(strings.Count(b.posted(), "Service non vérifié"), 1)
	b.absent = map[string]bool{}
	b.eq(b.cycle(b.make([]M{svc(nil)}, mk{Tool: "regctl"}), true), 1, "le registre connaît l'image : la panne reste une erreur")
}

// Une commande qui reçoit le nom d'une pile vise tous ses services suivis.
func TestDetected_SelectionByStackName(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.world.Add("web", "/stack/app", "web", "nginx:1", 1)
	b.world.Add("worker", "/stack/app", "worker", "x/w:1", 1)
	u := b.make([]M{svc(nil), svcN("web", "/stack/app", "web", nil), svcN("worker", "/stack/app", "worker", nil)})
	u.cfg.Services[1].Stack, u.cfg.Services[2].Stack = "app", "app"
	u.cfg.Services[1].Name, u.cfg.Services[2].Name = "app/web", "app/worker"
	got, err := u.selectServices([]string{"app"})
	b.ok(err == nil, "pile connue")
	b.eq(len(got), 2)
	_, err = u.selectServices([]string{"absente"})
	b.ok(err != nil, "pile inconnue refusée")
}

// Nouveau service dans une pile suivie : annoncé une fois ; rien à la première observation ; pile introuvable à un
// passage : ses services connus sont gardés (pas de fausse annonce au retour).
func TestDetected_NewServiceAnnouncedOnce(t *testing.T) {
	b := newBase(t)
	b.traefik()
	pass := func(services ...string) {
		u := b.make([]M{svc(nil)})
		u.stacks = map[string]*state.Stack{"app": {Services: services, WorkDir: "/stack/app"}}
		b.cycle(u, true)
	}
	pass("web")
	b.notIn("Nouveau service", b.posted(), "première observation")
	pass("web", "worker")
	b.in("Nouveau service suivi : app/worker", b.posted())
	b.in(`ignorer = ["worker"] dans [app]`, b.posted())
	pass("web", "worker")
	b.eq(strings.Count(b.posted(), "Nouveau service"), 1)
	pass() // pile introuvable pendant cette vérification
	st, _ := state.Load(b.statePath)
	b.eq(st.Stacks["app"].Services, []string{"web", "worker"}, "mémoire gardée")
	pass("web", "worker")
	b.eq(strings.Count(b.posted(), "Nouveau service"), 1, "pas de fausse annonce au retour")
}

func TestDetected_CheckLogsSkippedServices(t *testing.T) {
	b := newBase(t)
	b.traefik()
	u := b.make([]M{svc(nil)})
	u.skipped = []Skipped{{"app/db", "base de données : …"}}
	b.cycle(u, false)
	b.in("app/db : non suivi (base de données : …)", b.logtext())
}

// En observation (check), l'emplacement de la pile est retenu mais pas ses services : un service apparu pendant la
// phase d'observation est annoncé au premier passage qui notifie, jamais avalé en silence.
func TestDetected_CheckKeepsTheLocationButNotTheAnnouncement(t *testing.T) {
	b := newBase(t)
	b.traefik()
	pass := func(apply bool, dir string, services ...string) {
		u := b.make([]M{svc(nil)})
		u.stacks = map[string]*state.Stack{"app": {Services: services, WorkDir: dir}}
		b.cycle(u, apply)
	}
	pass(false, "/stack/app", "web") // première observation, en check : retenue
	st, _ := state.Load(b.statePath)
	b.eq(st.Stacks["app"].Services, []string{"web"}, "première observation")
	pass(false, "/stack/moved", "web", "worker")
	st, _ = state.Load(b.statePath)
	b.eq(st.Stacks["app"].WorkDir, "/stack/moved", "emplacement retenu en check")
	b.eq(st.Stacks["app"].Services, []string{"web"}, "services pas retenus en check")
	b.notIn("Nouveau service", b.posted(), "check n'envoie rien")
	pass(true, "/stack/moved", "web", "worker")
	b.in("Nouveau service suivi : app/worker", b.posted())
}

// Une pause posée sur la pile vaut pour chacun de ses services : rien n'est appliqué, même en auto avec délai écoulé.
func TestDetected_HoldOnTheStackHoldsItsServices(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.newRemote(2)
	u := b.make([]M{svc(nil)}, mk{Settings: M{"default_cooldown": "0"}})
	u.cfg.Services[0].Stack, u.cfg.Services[0].Name = "edge", "edge/traefik"
	b.hold(u, true, "edge")
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 0, "pile en pause")
	b.in("en pause", b.logtext())
	if _, err := u.NowCmd([]string{"edge/traefik"}, true); err == nil {
		t.Fatal("now refuse un service dont la pile est en pause")
	}
	b.hold(u, false, "edge")
	b.cycle(u, true)
	b.eq(len(b.world.Ups), 1, "reprise")
}
