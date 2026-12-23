package cli

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/dockerx"
)

const enableTimer = "systemctl enable --now dockbump.timer"

func (r *rig) webhook() string {
	b, _ := os.ReadFile(filepath.Join(r.cfgDir, "webhook"))
	return string(b)
}

// Avec les deux réponses, plus rien à taper après init.
func TestInitAsksForTheAlertsAndStartsTheTimer(t *testing.T) {
	r := newInitRig(t)
	url, hits := hookServer(t)
	r.env.Stdin = lines("tout", "", "o", url, "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != url+"\n" || len(*hits) != 1 {
		t.Fatalf("adresse %q, messages de test %v", r.webhook(), *hits)
	}
	r.must("✓ adresse enregistrée, message de test envoyé")
	if !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatalf("minuteur : %v", r.docker.mutated)
	}
	r.must("✓ passage automatique activé")
	r.must("◆ C'est prêt   plus rien à faire")
	r.mustNot("set-webhook\n │")
	r.mustNot(timerOnCmd)
	r.mustNot("SECRET-TOKEN")
}

// Les deux peuvent attendre : la fin d'init donne alors les commandes, et code 0.
func TestInitAlertsAndTimerCanWait(t *testing.T) {
	r := newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "", "peut-être", "n")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != "" || slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatalf("rien ne devait être réglé : %q %v", r.webhook(), r.docker.mutated)
	}
	r.must("Entrée : plus tard, avec sudo dockbump set-webhook")
	r.must("réponse non comprise : o ou n")
	r.must("◆ Reste à faire")
	r.must("\n │       sudo dockbump set-webhook\n")
	r.must(timerOnCmd)
	r = newInitRig(t) // --yes ne pose pas de question et n'active rien
	r.env.Stdin = lines("https://example.test/hook/SECRET-TOKEN", "o")
	r.run("init", "--yes", "--passage", "run")
	if r.webhook() != "" || slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("--yes : rien n'est demandé ni activé")
	}
}

func TestInitAWrongAddressAsksAgain(t *testing.T) {
	r := newInitRig(t)
	url, _ := hookServer(t)
	r.env.Stdin = lines("tout", "", "o", "pas une adresse SECRET-TOKEN", "http://127.0.0.1:1/hook/SECRET-TOKEN", url, "n")
	r.run("init")
	r.must("Adresse (Entrée : plus tard) : ")
	r.must("le message de test n'est pas parti")
	r.must("Une autre adresse (Entrée : garder celle-ci) : ")
	if r.webhook() != url+"\n" {
		t.Fatalf("la dernière adresse doit être gardée : %q", r.webhook())
	}
	r.mustNot("SECRET-TOKEN")
	r.mustNot("1. Brancher")
	r.mustNot("C'est prêt") // le minuteur est resté arrêté
	r.must(timerOnCmd)
	r = newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "http://127.0.0.1:1/hook/x", "", "n")
	r.run("init")
	if r.webhook() != "http://127.0.0.1:1/hook/x\n" {
		t.Fatalf("Entrée garde l'adresse : %q", r.webhook())
	}
	r.mustNot("alertes : plus tard")
	r.mustNot("Brancher les notifications")
}

// Au terminal, l'adresse est lue sans écho, jamais par l'invite ordinaire.
func TestInitReadsTheAddressHiddenOnATerminal(t *testing.T) {
	r := newInitRig(t)
	url, _ := hookServer(t)
	r.env.Stdin = lines("tout", "", "o", "o")
	r.env.IsTerminal = func(io.Reader) bool { return true }
	asked := 0
	r.env.ReadHidden = func(string) (string, error) { asked++; return url, nil }
	r.run("init")
	if asked != 1 || r.webhook() != url+"\n" {
		t.Fatalf("%d saisies masquées, adresse %q\n%s", asked, r.webhook(), r.out)
	}
	r = newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "o")
	r.env.IsTerminal = func(io.Reader) bool { return true }
	r.env.ReadHidden = func(string) (string, error) { return "", errors.New("saisie masquée impossible") }
	if r.run("init"); r.webhook() != "" || !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("saisie impossible : les alertes attendent, la question suivante est posée")
	}
}

func TestInitOnlyAsksWhatIsMissing(t *testing.T) {
	r := newInitRig(t)
	installEverything(r) // webhook et minuteur déjà réglés
	if err := setSchedule(r.env, r.docker, passRun); err != nil {
		t.Fatal(err)
	}
	r.env.Stdin = lines("tout", "", "o", "o", "o")
	r.run("init")
	r.mustNot("◆ Alertes")
	r.mustNot("◆ Passage automatique")
	r = newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "o") // observation : aucun message ne part, l'adresse n'est pas demandée
	r.run("init", "--passage", "check")
	r.mustNot("◆ Alertes")
	r.wantPass(passCheck, "observation")
	if !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("la question du minuteur est posée")
	}
	r = newInitRig(t)
	r.docker.reply[enableTimer] = dockerx.Result{RC: 1, Err: "Failed to enable unit"}
	r.env.Stdin = lines("tout", "", "o", "", "o")
	r.run("init")
	r.must("⚠ passage automatique non activé : Failed to enable unit")
	r.must(timerOnCmd)
}

// Réinstallation sur des réglages gardés : mêmes questions qu'une première fois.
func TestInitOnKeptSettingsAsksToo(t *testing.T) {
	r := newBareRig(t)
	os.MkdirAll(r.cfgDir, 0o755)
	r.writeCfg("[edge]\n")
	url, _ := hookServer(t)
	r.env.Stdin = lines("o", url, "o")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != url+"\n" || !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatalf("%q %v\n%s", r.webhook(), r.docker.mutated, r.out)
	}
	r.must("◆ C'est prêt")
}

const enablePage = "systemctl enable --now dockbump-page.service"

// La page n'a pas de mot de passe : seul un « oui » l'active, puis son adresse est donnée.
func TestInitActivatesThePageOnlyOnAYes(t *testing.T) {
	for answer, want := range map[string]bool{"o": true, "": false, "n": false, "peut-être": false} {
		r := newInitRig(t)
		r.env.Stdin = lines("tout", "", "o", "", "o", answer)
		var dialed []string
		r.env.Dial = func(a string) error { dialed = append(dialed, a); return nil }
		if code := r.run("init"); code != 0 {
			t.Fatalf("code %d\n%s", code, r.out)
		}
		r.must("sans mot de passe : tout votre réseau local pourra la voir")
		if got := slices.Contains(r.docker.mutated, enablePage); got != want {
			t.Fatalf("réponse %q : page activée = %v", answer, got)
		}
		if want {
			r.must("✓ page de suivi activée, à ouvrir : https://192.0.2.7:8095/\n")
			if !slices.Contains(dialed, "192.0.2.7:8095") {
				t.Errorf("la page doit être essayée avant d'être annoncée : %q", dialed)
			}
		} else {
			r.must("page de suivi : plus tard, en relançant sudo dockbump init")
		}
	}
	r := newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "", "o") // plus de réponse
	if r.run("init"); slices.Contains(r.docker.mutated, enablePage) {
		t.Fatal("sans réponse, rien n'est activé")
	}
	r = newInitRig(t)
	r.env.Stdin = lines("o", "o", "o")
	if r.run("init", "--yes"); slices.Contains(r.docker.mutated, enablePage) {
		t.Fatal("--yes n'active rien")
	}
}

func TestInitPageProblems(t *testing.T) {
	answers := func(r *rig) { r.env.Stdin = lines("tout", "", "o", "", "o", "o") }
	r := newInitRig(t) // la page démarre après quelques essais, sur le port choisi dans l'unité
	unit := filepath.Join(r.env.UnitDir, pageUnit)
	b, _ := os.ReadFile(unit)
	os.WriteFile(unit, []byte(strings.Replace(string(b), " page\n", " page --port 9000\n", 1)), 0o644)
	tries := 0
	r.env.Dial = func(a string) error {
		if a == "192.0.2.7:9000" {
			if tries++; tries < 3 {
				return errors.New("refusé")
			}
		}
		return nil
	}
	answers(r)
	r.run("init")
	r.must("https://192.0.2.7:9000/")
	r = newInitRig(t)
	r.env.Dial = func(a string) error {
		if strings.HasSuffix(a, ":8095") {
			return errors.New("refusé")
		}
		return nil
	}
	answers(r)
	r.run("init")
	r.must("mais elle ne répond pas")
	r.must("sudo journalctl -u dockbump-page")
	r.mustNot("https://192")
	r = newInitRig(t)
	r.docker.reply[enablePage] = dockerx.Result{RC: 1, Err: "Failed to enable unit"}
	answers(r)
	r.run("init")
	r.must("⚠ page de suivi non activée : Failed to enable unit")
	r.mustNot("https://192")
	r = newInitRig(t)
	r.env.PageIP = func() (net.IP, error) { return nil, errors.New("adresse publique") }
	answers(r)
	r.run("init")
	r.mustNot("◆ Page de suivi")
}

// Relancer init repose seulement ce qui avait été laissé pour plus tard ; les choix ne changent pas.
func TestInitAgainOffersWhatWasLeft(t *testing.T) {
	r := newInitRig(t)
	r.writeCfg("[edge]\n")
	r.run("init", "--passage", "run")
	r.fresh()
	url, _ := hookServer(t)
	r.env.Stdin = lines(url, "o", "o")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != url+"\n" || !slices.Contains(r.docker.mutated, enableTimer) || !slices.Contains(r.docker.mutated, enablePage) || r.read() != "[edge]\n" {
		t.Fatalf("%q %v", r.webhook(), r.docker.mutated)
	}
	r.must("◆ C'est prêt")
	r.mustNot("existe déjà")
	r.docker.reply["systemctl is-active "+pageUnit] = dockerx.Result{Out: "active\n"}
	r.fresh()
	before := len(r.docker.mutated)
	if code := r.run("init"); code != 1 || len(r.docker.mutated) != before { // tout est réglé : comme avant
		t.Fatalf("code %d, %v", code, r.docker.mutated)
	}
	r.must("existe déjà   rien n'est changé")
	r.mustNot("◆ Alertes")
	r = newInitRig(t)
	r.writeCfg("[edge]\n")
	r.env.Stdin = lines(url, "o", "o")
	if r.run("--dry-run", "init"); r.webhook() != "" || len(r.docker.mutated) != 0 {
		t.Fatal("simulation : rien n'est demandé ni changé")
	}
}

// Le premier passage part tout de suite sur une installation neuve ; avec un historique, une version déjà prête pourrait
// s'installer : il attend l'heure du minuteur.
func TestInitStartsTheFirstPassOnlyWithoutHistory(t *testing.T) {
	const start = "systemctl start --no-block dockbump.service"
	for name, c := range map[string]struct {
		history bool
		timer   string
		want    bool
	}{"neuve": {false, "o", true}, "historique": {true, "o", false}, "minuteur refusé": {false, "n", false}} {
		r := newInitRig(t)
		if c.history {
			os.WriteFile(filepath.Join(r.stateDir, "state.json"), []byte("{}"), 0o600)
		}
		r.env.Stdin = lines("tout", "auto", "o", "", c.timer, "o")
		r.run("init")
		if got := slices.Contains(r.docker.mutated, start); got != c.want {
			t.Errorf("%s : premier passage lancé = %v", name, got)
		}
	}
}

func TestInitSaysThatWatchtowerIsRunning(t *testing.T) {
	r := newInitRig(t)
	installEverything(r)
	r.docker.reply["docker ps -q --no-trunc"] = dockerx.Result{Out: "a1\nb2\n"}
	r.docker.reply["docker inspect --format {{.Name}} {{.Config.Image}} a1 b2"] = dockerx.Result{Out: "/tower ghcr.io/nicholas-fedor/watchtower:latest\n/web nginx:1\n"}
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("1. Choisir entre Watchtower et dockbump")
	r.must("\n │       sudo docker stop tower\n")
	r.mustNot("Faire un premier passage") // le minuteur tourne : il s'en charge
	r.mustNot("C'est prêt")
}
