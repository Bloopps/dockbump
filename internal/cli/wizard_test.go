package cli

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Bloopps/dockbump/internal/dockerx"
)

const enableTimer = "systemctl enable --now dockbump.timer"

func (r *rig) webhook() string {
	b, _ := os.ReadFile(filepath.Join(r.cfgDir, "webhook"))
	return string(b)
}

// Le cas courant : tout accepter, donner une adresse, et plus rien à taper ensuite.
func TestInitAsksForTheAlertsAndStartsTheTimer(t *testing.T) {
	r := newInitRig(t)
	url, hits := hookServer(t)
	r.env.Stdin = lines("", "", "", url, "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != url+"\n" || len(*hits) != 1 {
		t.Fatalf("adresse %q, messages de test %v", r.webhook(), *hits)
	}
	if fi, _ := os.Stat(filepath.Join(r.cfgDir, "webhook")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("droits %v", fi.Mode())
	}
	r.must("✓ message de test envoyé (webhook)")
	r.must("Notifications        webhook\n")
	if !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatalf("minuteur : %v", r.docker.mutated)
	}
	r.must("✓ Vérification automatique activée")
	r.must("Première vérification en cours (environ une minute).")
	for _, no := range []string{"set-webhook", timerOnCmd, "SECRET-TOKEN", "Sans notifications ni page web", "dockbump check"} {
		r.mustNot(no)
	}
	r = newInitRig(t) // --yes ne pose pas de question et n'active rien
	r.env.Stdin = lines(url, "o")
	r.run("init", "--yes", "--passage", "run")
	if r.webhook() != "" || slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("--yes : rien n'est demandé ni activé")
	}
	r = newInitRig(t) // simulation : ni message, ni fichier
	before := len(*hits)
	r.env.Stdin = lines("", "", "", url)
	if code := r.run("--dry-run", "init"); code != 0 || len(*hits) != before || r.webhook() != "" || len(r.docker.mutated) != 0 {
		t.Fatalf("simulation : code %d, messages %v, %v", code, *hits, r.docker.mutated)
	}
}

func TestInitAWrongAddressAsksAgain(t *testing.T) {
	r := newInitRig(t)
	url, _ := hookServer(t)
	r.env.Stdin = lines("", "", "", "pas une adresse SECRET-TOKEN", "http://127.0.0.1:1/hook/SECRET-TOKEN", url, "")
	r.run("init")
	r.must("Adresse (Entrée : configurer plus tard) : ")
	r.must("⚠ Le message de test n'a pas pu être envoyé : la connexion au serveur a échoué.\n")
	r.must("Autre adresse (Entrée : conserver celle-ci) : ")
	if r.webhook() != url+"\n" {
		t.Fatalf("la dernière adresse doit être gardée : %q", r.webhook())
	}
	r.mustNot("SECRET-TOKEN")
	r = newInitRig(t)
	r.env.Stdin = lines("", "", "", "http://127.0.0.1:1/hook/x", "", "")
	r.run("init")
	if r.webhook() != "http://127.0.0.1:1/hook/x\n" {
		t.Fatalf("Entrée garde l'adresse : %q", r.webhook())
	}
	r.must("⚠ adresse conservée, message de test non envoyé")
	r.mustNot("Activer les notifications")
	r = newInitRig(t)
	r.env.Stdin = lines("", "", "", "", "")
	r.run("init")
	if r.webhook() != "" {
		t.Fatal("Entrée : configurer plus tard")
	}
	r.must("Activer les notifications   sudo dockbump set-webhook")
}

// Au terminal, l'adresse est lue sans écho, jamais par l'invite ordinaire.
func TestInitReadsTheAddressHiddenOnATerminal(t *testing.T) {
	r := newInitRig(t)
	url, _ := hookServer(t)
	r.env.Stdin = lines("", "", "", "")
	r.env.IsTerminal = func(io.Reader) bool { return true }
	asked := 0
	r.env.ReadHidden = func(string) (string, error) { asked++; return url, nil }
	r.run("init")
	if asked != 1 || r.webhook() != url+"\n" {
		t.Fatalf("%d saisies masquées, adresse %q\n%s", asked, r.webhook(), r.out)
	}
	r = newInitRig(t)
	r.env.Stdin = lines("", "", "", "")
	r.env.IsTerminal = func(io.Reader) bool { return true }
	r.env.ReadHidden = func(string) (string, error) { return "", errors.New("saisie masquée impossible") }
	if r.run("init"); r.webhook() != "" || !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("saisie impossible : les alertes attendent, la suite continue")
	}
}

// Une question dont la réponse est connue n'est ni posée ni comptée.
func TestInitOnlyAsksWhatIsMissing(t *testing.T) {
	r := newInitRig(t)
	installEverything(r) // webhook, minuteur et page déjà réglés
	if err := setSchedule(r.env, r.docker, passRun); err != nil {
		t.Fatal(err)
	}
	r.docker.mutated = nil
	r.env.Stdin = lines("", "", "")
	if code := r.run("init"); code != 0 || len(r.docker.mutated) != 0 {
		t.Fatalf("code %d, %v\n%s", code, r.docker.mutated, r.out)
	}
	r.must("◆ 2/2  Quand une nouvelle version sort")
	r.must("Notifications        déjà configurées\n   Page web             activée\n")
	r.mustNot("Adresse du webhook")
	r.mustNot("page web ?")
	r = newInitRig(t)
	r.env.Stdin = lines("", "", "", "") // observation : aucun message ne part, l'adresse n'est pas demandée
	r.run("init", "--passage", "check")
	r.mustNot("Adresse du webhook")
	r.must("toutes les heures, sans message ni installation")
	r.wantPass(passCheck, "observation")
	if !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("le minuteur est lancé, en observation")
	}
	r = newInitRig(t)
	r.docker.reply[enableTimer] = dockerx.Result{RC: 1, Err: "Failed to enable unit"}
	r.env.Stdin = lines("", "", "", "", "")
	r.run("init")
	r.must("⚠ La vérification automatique n'a pas pu être activée : Failed to enable unit")
}

// Réinstallation sur des réglages gardés : l'accord d'abord, puis ce qui manque ; les choix ne changent pas.
func TestInitOnKeptSettingsAsksToo(t *testing.T) {
	r := newBareRig(t)
	os.MkdirAll(r.cfgDir, 0o755)
	r.writeCfg("[edge]\n")
	url, _ := hookServer(t)
	r.env.Stdin = lines("", "", "", url)
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != url+"\n" || !slices.Contains(r.docker.mutated, enableTimer) || r.read() != "[edge]\n" {
		t.Fatalf("%q %v\n%s", r.webhook(), r.docker.mutated, r.out)
	}
	r.must("Installer ? [O/n]")
	r.must("◆ 1/3  Activer la vérification automatique ?")
	r.must("◆ 2/3  Comment vous prévenir ?")
	r.must("◆ 3/3  Notifications")
	r.must("Installation terminée")
	r = newBareRig(t) // quitter en route : installé, mais aucune réponse n'est appliquée
	os.MkdirAll(r.cfgDir, 0o755)
	r.writeCfg("[edge]\n")
	r.env.Stdin = lines("", "", "3")
	if r.run("init"); r.webhook() != "" || slices.Contains(r.docker.mutated, enableTimer) || slices.Contains(r.docker.mutated, enablePage) {
		t.Fatalf("%q %v", r.webhook(), r.docker.mutated)
	}
	r = newBareRig(t)
	os.MkdirAll(r.cfgDir, 0o755)
	r.writeCfg("[edge]\n")
	r.env.Stdin = lines("n")
	if code := r.run("init"); code != 1 || len(r.docker.mutated) != 0 {
		t.Fatalf("refus : code %d, %v", code, r.docker.mutated)
	}
	r = newBareRig(t)
	os.MkdirAll(r.cfgDir, 0o755)
	r.writeCfg("[edge]\n")
	if code := r.run("--dry-run", "init"); code != 0 || len(r.docker.mutated) != 0 {
		t.Fatalf("simulation : code %d, %v", code, r.docker.mutated)
	}
	if _, there := exists(r.env.InstallBin); there {
		t.Fatal("simulation : rien n'est installé")
	}
}

const enablePage = "systemctl enable --now dockbump-page.service"

// La page n'a pas de mot de passe : seul un choix explicite l'active, puis son adresse est donnée.
func TestInitActivatesThePageOnlyWhenChosen(t *testing.T) {
	for _, c := range []struct {
		alerts  bool // des notifications sont déjà réglées : la question ne porte que sur la page
		answers []string
		want    bool
	}{
		{false, []string{"2"}, true}, {false, []string{"3", ""}, true}, {false, []string{"", ""}, false}, {false, []string{"1", ""}, false},
		{false, []string{"4"}, false}, {false, []string{"oui", "4"}, false},
		{true, []string{"o"}, true}, {true, []string{"1"}, true}, {true, []string{""}, false}, {true, []string{"n"}, false}, {true, []string{"peut-être", ""}, false},
	} {
		r := newInitRig(t)
		if c.alerts {
			os.WriteFile(filepath.Join(r.cfgDir, "webhook"), []byte("https://discord.com/api/webhooks/1/x\n"), 0o600)
		}
		r.env.Stdin = lines(append(append([]string{"", ""}, c.answers...), "")...)
		var mu sync.Mutex // les contrôles essaient deux adresses à la fois
		var dialed []string
		r.env.Dial = func(a string) error {
			mu.Lock()
			defer mu.Unlock()
			dialed = append(dialed, a)
			return nil
		}
		if code := r.run("init"); code != 0 {
			t.Fatalf("code %d\n%s", code, r.out)
		}
		if c.alerts {
			r.must("◆ 3/3  Activer la page web ?")
			r.must("ne permet aucune action")
			r.mustNot("Comment vous prévenir")
		} else {
			r.must("  Comment vous prévenir ?\n")
			r.mustNot("Activer la page web ?")
		}
		if flat := flat(r.out.String()); !strings.Contains(flat, "pas de mot de passe : tout appareil de votre réseau local peut la consulter.") {
			t.Fatalf("la page se consulte sans mot de passe : la question le dit\n%s", r.out)
		}
		if got := slices.Contains(r.docker.mutated, enablePage); got != c.want {
			t.Fatalf("réponse %q : page activée = %v", c.answers, got)
		}
		if c.want {
			r.must("Consulter la page web       https://192.0.2.7:8095/\n")
			r.mustNot("Sans notifications ni page web")
			if !slices.Contains(dialed, "192.0.2.7:8095") {
				t.Errorf("la page doit être essayée avant d'être annoncée : %q", dialed)
			}
		} else {
			r.mustNot("https://192")
		}
	}
	r := newInitRig(t)
	r.env.Stdin = lines("o", "o", "o")
	if r.run("init", "--yes"); slices.Contains(r.docker.mutated, enablePage) {
		t.Fatal("--yes n'active rien")
	}
}

func TestInitPageProblems(t *testing.T) {
	answers := func(r *rig) { r.env.Stdin = lines("", "", "2", "") }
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
	r.must("mais ne répond pas")
	r.must("sudo journalctl -u dockbump-page")
	r.mustNot("https://192")
	r = newInitRig(t)
	r.docker.reply[enablePage] = dockerx.Result{RC: 1, Err: "Failed to enable unit"}
	answers(r)
	r.run("init")
	r.must("⚠ La page web n'a pas pu être activée : Failed to enable unit")
	r.mustNot("https://192")
	r = newInitRig(t)
	r.env.PageIP = func() (net.IP, error) { return nil, errors.New("adresse publique") }
	r.env.Stdin = lines("", "", "", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("◆ 3/3  Notifications") // la page ne peut pas être ouverte : il ne reste que l'adresse à demander
	r.mustNot("Comment vous prévenir")
	r.mustNot("page web ?")
}

// Relancer init repose seulement ce qui avait été laissé pour plus tard ; les choix ne changent pas.
func TestInitAgainOffersWhatWasLeft(t *testing.T) {
	r := newInitRig(t)
	r.writeCfg("[edge]\n")
	r.run("init", "--passage", "run")
	r.fresh()
	url, _ := hookServer(t)
	r.env.Stdin = lines("o", "3", url)
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if r.webhook() != url+"\n" || !slices.Contains(r.docker.mutated, enableTimer) || !slices.Contains(r.docker.mutated, enablePage) || r.read() != "[edge]\n" {
		t.Fatalf("%q %v", r.webhook(), r.docker.mutated)
	}
	r.must("Installation terminée")
	r.mustNot("déjà installé")
	r.docker.reply["systemctl is-active "+pageUnit] = dockerx.Result{Out: "active\n"}
	r.fresh()
	before := len(r.docker.mutated)
	if code := r.run("init"); code != 1 || len(r.docker.mutated) != before {
		t.Fatalf("tout est réglé : code %d, %v", code, r.docker.mutated)
	}
	r.must("dockbump est déjà installé et configuré. Rien n'a été modifié.")
	r.mustNot("◆")
	r = newInitRig(t)
	r.writeCfg("[edge]\n")
	r.env.Stdin = lines("n", "4") // toujours plus tard
	if code := r.run("init"); code != 1 || len(r.docker.mutated) != 0 || r.webhook() != "" {
		t.Fatalf("refus : code %d, %v", code, r.docker.mutated)
	}
	r = newInitRig(t)
	r.writeCfg("[edge]\n")
	r.env.Stdin = lines("o", "3", url)
	if r.run("--dry-run", "init"); r.webhook() != "" || len(r.docker.mutated) != 0 {
		t.Fatal("simulation : rien n'est demandé ni changé")
	}
}

// Le premier passage part tout de suite sur une installation neuve ; avec un historique, une version déjà prête pourrait
// s'installer : il attend l'heure du minuteur.
func TestInitStartsTheFirstPassOnlyWithoutHistory(t *testing.T) {
	const start = "systemctl start --no-block dockbump.service"
	for name, history := range map[string]bool{"neuve": false, "historique": true} {
		r := newInitRig(t)
		if history {
			os.WriteFile(filepath.Join(r.stateDir, "state.json"), []byte("{}"), 0o600)
		}
		r.env.Stdin = lines("", "2", "", "", "", "", "")
		r.run("init")
		if got := slices.Contains(r.docker.mutated, start); got == history || got != strings.Contains(r.out.String(), "Première vérification en cours") {
			t.Errorf("%s : premier passage lancé = %v\n%s", name, got, r.out)
		}
	}
}

func TestInitSaysThatWatchtowerIsRunning(t *testing.T) {
	r := newInitRig(t)
	installEverything(r)
	r.docker.reply["docker ps -q --no-trunc"] = dockerx.Result{Out: "a1\nb2\n"}
	r.docker.reply["docker inspect --format {{.Name}} {{.Config.Image}} a1 b2"] = dockerx.Result{Out: "/tower ghcr.io/nicholas-fedor/watchtower:latest\n/web nginx:1\n"}
	if code := r.run("init", "--yes", "--mode", "auto"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("⚠ Watchtower est actif sur ce serveur : il peut installer une version avant la fin du délai.")
	r.must("\n     sudo docker update --restart=no tower\n     sudo docker stop tower\n") // « stop » seul : il redémarre avec le serveur
}

// « Me prévenir » vaut pour tout : un service réglé en auto par une version 0.1 ne le reste pas.
func TestInitNotifyLeavesNoServiceInAuto(t *testing.T) {
	for reply, want := range map[int]string{0: "auto", 1: "notify", 2: "auto"} { // garder, me prévenir, tout automatique
		r := newInitRig(t)
		cands := groupedCands()
		b := cands[1]
		b.preset, b.chosen, b.mode, b.subs[1].mode = true, true, "notify", "auto"
		s := &setup{env: r.env, pr: newPrompter(r.env), log: func(string) {}, cands: cands, usual: "3d", delayGiven: true, start: func() {}}
		r.env.Choose = func(p palette, c *choice) error {
			if c.cur = 0; c.title == qMode {
				c.cur = reply
			}
			return nil
		}
		if err := errors.Join(s.settle(), s.walk(s.askMode(), s.askDelay(), s.askHours())); err != nil {
			t.Fatal(err)
		}
		if got := effective(b, b.subs[1]); got != want {
			t.Errorf("service en %q, attendu %q", got, want)
		}
	}
}

// Les heures d'installation : demandées après le délai, dès qu'une application s'installe automatiquement. Une plage reprise de la
// version 0.1 est proposée d'avance ; quitter n'écrit rien.
func TestInitAsksWhenToInstall(t *testing.T) {
	for _, c := range []struct {
		name, old string // plage déjà réglée
		pick      int    // -1 : Entrée ; -2 : q
		want      string
		opts      int
	}{
		{"à toute heure", "", -1, "", 3}, {"la nuit", "", 1, "02:00-05:00", 3}, {"nuit déjà réglée", "02:00-05:00", -1, "02:00-05:00", 3},
		{"autre plage gardée", "22:30-01:00", -1, "22:30-01:00", 4}, {"autre plage abandonnée", "22:30-01:00", 0, "", 4}, {"q", "", -2, "", 3},
	} {
		r := newInitRig(t)
		cands := groupedCands()
		for _, x := range cands {
			x.chosen = true
		}
		s := &setup{env: r.env, pr: newPrompter(r.env), log: func(string) {}, cands: cands, usual: "3d", oldWindow: c.old, start: func() {}}
		var seen *choice
		r.env.Choose = func(_ palette, q *choice) error {
			if q.title != "À quel moment installer ?" {
				q.cur = 1 // tout automatique, puis 3 jours
				return nil
			}
			seen = q
			switch c.pick {
			case -1:
			case -2:
				return errQuit
			default:
				q.cur = c.pick
			}
			return nil
		}
		err := errors.Join(s.settle(), s.walk(s.askMode(), s.askDelay(), s.askHours()))
		if delay := s.delay; (err != nil) != (c.pick == -2) || delay != "3d" || seen == nil || s.window != c.want || len(seen.opts) != c.opts {
			t.Errorf("%s : délai %q, plage %q, question %+v, erreur %v", c.name, s.delay, s.window, seen, err)
		}
	}
	// application par application, mais tout reste en « Prévenir » : ni délai, ni heures
	r := newInitRig(t)
	asked := r.screens(func(*pickList) {}, func(*pickList) {}, 2, 1)
	r.env.Stdin = lines("", "")
	if code := r.run("init"); code != 0 || len(*asked) != 2 || strings.Contains(r.read(), "fenetre") {
		t.Errorf("code %d, questions %q", code, *asked)
	}
	if got := between("22:30-01:00"); got != "entre 22:30 et 01:00" {
		t.Errorf("plage : %q", got)
	}
}
