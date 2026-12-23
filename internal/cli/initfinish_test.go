package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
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
	r.env.Stdin = lines("tout", "", "o", "", url, "")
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
	r.must("✓ passage automatique activé, toutes les heures")
	r.must("◆ C'est prêt   plus rien à faire")
	r.mustNot("set-webhook\n │")
	r.mustNot(timerOnCmd)
	r.mustNot("SECRET-TOKEN")
}

// Les deux peuvent attendre : la fin d'init donne alors les commandes, et code 0.
func TestInitAlertsAndTimerCanWait(t *testing.T) {
	r := newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "", "", "peut-être", "n")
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
	r.env.Stdin = lines("tout", "", "o", "", "pas une adresse SECRET-TOKEN", "http://127.0.0.1:1/hook/SECRET-TOKEN", url, "n")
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
	r.env.Stdin = lines("tout", "", "o", "", "http://127.0.0.1:1/hook/x", "", "n")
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
	r.env.Stdin = lines("tout", "", "o", "", "o")
	r.env.IsTerminal = func(io.Reader) bool { return true }
	asked := 0
	r.env.ReadHidden = func(string) (string, error) { asked++; return url, nil }
	r.run("init")
	if asked != 1 || r.webhook() != url+"\n" {
		t.Fatalf("%d saisies masquées, adresse %q\n%s", asked, r.webhook(), r.out)
	}
	r = newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "", "o")
	r.env.IsTerminal = func(io.Reader) bool { return true }
	r.env.ReadHidden = func(string) (string, error) { return "", errors.New("saisie masquée impossible") }
	if r.run("init"); r.webhook() != "" || !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("saisie impossible : les alertes attendent, la question suivante est posée")
	}
}

func TestInitOnlyAsksWhatIsMissing(t *testing.T) {
	r := newInitRig(t)
	installEverything(r) // webhook et minuteur déjà réglés
	r.env.Stdin = lines("tout", "", "o", "", "o", "o")
	r.run("init")
	r.mustNot("◆ Alertes")
	r.mustNot("toutes les heures, dès maintenant")
	r = newInitRig(t)
	r.env.Stdin = lines("tout", "", "o", "2", "o") // observation : aucun message ne part, l'adresse n'est pas demandée
	r.run("init")
	r.mustNot("◆ Alertes")
	r.wantPass(passCheck, "observation")
	if !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("la question du minuteur est posée")
	}
	r = newInitRig(t)
	r.docker.reply[enableTimer] = dockerx.Result{RC: 1, Err: "Failed to enable unit"}
	r.env.Stdin = lines("tout", "", "o", "", "", "o")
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
	r.env.Stdin = lines("o", "", url, "o")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != url+"\n" || !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatalf("%q %v\n%s", r.webhook(), r.docker.mutated, r.out)
	}
	r.must("◆ C'est prêt")
}
