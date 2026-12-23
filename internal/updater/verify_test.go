package updater

import (
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/smoke"
)

var (
	open200 = smoke.PortResult{Open: true, Code: 200}
	openTCP = smoke.PortResult{Open: true}
	open502 = smoke.PortResult{Open: true, Code: 502}
	closed  = smoke.PortResult{}
)

// verifyBase : traefik en auto, délai nul, nouvelle image prête ; le conteneur expose les ports donnés.
func verifyBase(t *testing.T, ports ...string) (*env, *fakeworld.Container) {
	b := newBase(t)
	b.traefik()
	b.newRemote(2)
	c := b.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}]
	c.Ports, c.IP = ports, "172.18.0.5"
	return b, c
}

func (b *env) applyOnce() int {
	return b.cycle(b.make([]M{svc(nil)}, mk{Settings: M{"default_cooldown": "0"}}), true)
}

func (b *env) succeeded() bool { return strings.Contains(b.logtext(), "mise à jour réussie") }

// Démarrage lent (point 6 des notes du 14/11) : le conteneur redémarre d'abord, puis tourne ; seul l'état à la fin
// compte, la mise à jour est réussie.
func TestVerify_SlowStartIsNotAFailure(t *testing.T) {
	b, _ := verifyBase(t)
	b.world.SeqOnUp["traefik"] = []string{"restarting/", "restarting/", "running/"}
	b.eq(b.applyOnce(), 0)
	b.ok(b.succeeded(), "réussie")
	b.in("pas encore prêt (état après démarrage = restarting/-)", b.logtext())
	b.in("prêt après 2 essai(s) supplémentaire(s)", b.logtext())
}

// Jamais prêt : échec à la fin d'attente_sante (180 s, essais toutes les 5 s), pas avant.
func TestVerify_NeverReadyFailsAtTheEnd(t *testing.T) {
	b, _ := verifyBase(t)
	b.world.SeqOnUp["traefik"] = []string{"restarting/"}
	b.eq(b.applyOnce(), 1)
	b.ok(!b.succeeded(), "échec")
	b.in("état après démarrage = restarting/- ; toujours ainsi après 180 s", b.logtext())
}

// Sonde de santé de l'image : elle fait foi (« starting » attendu jusqu'à « healthy ») ; aucun port n'est sondé.
func TestVerify_HealthcheckDecidesAndPortsAreNotProbed(t *testing.T) {
	b, c := verifyBase(t, "80/tcp")
	c.Health = "healthy"
	b.world.SeqOnUp["traefik"] = []string{"running/starting", "running/healthy"}
	b.eq(b.applyOnce(), 0)
	b.in("vérifié (santé Docker, prêt après 1 essai(s) supplémentaire(s))", b.logtext())
	b.eq(len(b.portCalls), 0, "aucune sonde de port")
}

// Sans sonde : les ports TCP qui répondaient avant doivent répondre après ; UDP et ports muets avant sont laissés.
func TestVerify_PortsThatAnsweredBeforeMustAnswerAfter(t *testing.T) {
	b, _ := verifyBase(t, "80/tcp", "443/tcp", "9000/tcp", "51820/udp")
	b.ports["172.18.0.5:80"] = []smoke.PortResult{open200}
	b.ports["172.18.0.5:443"] = []smoke.PortResult{openTCP}
	b.eq(b.applyOnce(), 0)
	b.in("vérifié (ports 80, 443)", b.logtext())
	b.eq(strings.Count(strings.Join(b.portCalls, " "), ":9000"), 1, "9000 muet avant : sondé une fois (relevé), pas exigé")
	b.notIn("51820", strings.Join(b.portCalls, " "), "UDP jamais sondé")
}

// Un port qui ne répond plus après : échec à la fin, pas au premier essai ; un port qui revient : réussite.
func TestVerify_PortClosedAfterwardsFailsButATransientCloseDoesNot(t *testing.T) {
	b, _ := verifyBase(t, "8080/tcp")
	b.ports["172.18.0.5:8080"] = []smoke.PortResult{open200, closed}
	b.eq(b.applyOnce(), 1)
	b.in("le port 8080 ne répond plus (il répondait avant la mise à jour) ; toujours ainsi après 180 s", b.logtext())

	b, _ = verifyBase(t, "8080/tcp")
	b.ports["172.18.0.5:8080"] = []smoke.PortResult{open200, closed, closed, open200}
	b.eq(b.applyOnce(), 0)
	b.in("vérifié (ports 8080, prêt après 2 essai(s) supplémentaire(s))", b.logtext())
}

// Erreur serveur : 5xx après un port qui répondait sans erreur est un échec ; un port déjà en 5xx avant ne compte pas.
func TestVerify_ServerErrorOnlyCountsIfItIsNew(t *testing.T) {
	b, _ := verifyBase(t, "80/tcp")
	b.ports["172.18.0.5:80"] = []smoke.PortResult{open200, open502}
	b.eq(b.applyOnce(), 1)
	b.in("le port 80 répond HTTP 502 (avant : HTTP 200)", b.logtext())

	b, _ = verifyBase(t, "80/tcp")
	b.ports["172.18.0.5:80"] = []smoke.PortResult{open502}
	b.eq(b.applyOnce(), 0)
	b.in("vérifié (ports 80)", b.logtext())

	b, _ = verifyBase(t, "80/tcp") // pas du HTTP avant (TLS…) : une réponse 5xx après est une nouveauté
	b.ports["172.18.0.5:80"] = []smoke.PortResult{openTCP, open502}
	b.eq(b.applyOnce(), 1)
	b.in("répond HTTP 502 (avant : pas du HTTP)", b.logtext())
}

// Réseau de l'hôte : sondé sur 127.0.0.1 ; réseau d'un autre conteneur : rien à sonder, dit dans le journal.
func TestVerify_HostAndSharedNetworks(t *testing.T) {
	b, c := verifyBase(t, "3000/tcp")
	c.IP, c.NetMode = "", "host"
	b.ports["127.0.0.1:3000"] = []smoke.PortResult{open200}
	b.eq(b.applyOnce(), 0)
	b.in("vérifié (ports 3000)", b.logtext())

	b, c = verifyBase(t, "3000/tcp")
	c.IP, c.NetMode = "", "container:abc"
	b.eq(b.applyOnce(), 0)
	b.in("vérifié (en marche (réseau partagé avec un autre conteneur))", b.logtext())
	b.eq(len(b.portCalls), 0)
}

// Conteneur renommé par up : échec immédiat, sans attendre attente_sante.
func TestVerify_RenamedContainerFailsAtOnce(t *testing.T) {
	b, _ := verifyBase(t)
	b.world.RenameOnUp["traefik"] = "autre-traefik"
	b.eq(b.applyOnce(), 1)
	for _, s := range b.sleeps {
		b.ok(s != 5*time.Second, "aucun nouvel essai")
	}
	b.in("s'appelle maintenant autre-traefik", b.logtext())
}

// verifier_url : passagèrement en erreur, puis bon : réussite ; en plus des ports.
func TestVerify_URLIsCheckedInAdditionAndRetried(t *testing.T) {
	b, _ := verifyBase(t, "80/tcp")
	b.ports["172.18.0.5:80"] = []smoke.PortResult{open200}
	url := "https://exemple.test/"
	u := b.make([]M{svc(M{"smoke_url": url, "smoke_expect": []int{200}})}, mk{Settings: M{"default_cooldown": "0"}})
	calls := 0
	u.http = func(string) int {
		calls++
		if calls < 3 {
			return 502
		}
		return 200
	}
	b.eq(b.cycle(u, true), 0)
	b.in("vérifié (ports 80, verifier_url, prêt après 2 essai(s) supplémentaire(s))", b.logtext())
}
