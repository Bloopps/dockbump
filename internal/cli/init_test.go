package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/deploy"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/stacks"
)

// newInitRig : installation déjà en place (dossiers, unités, binaire), sans fichier de choix ni webhook.
func newInitRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, "")
	for _, d := range []string{r.env.UnitDir, filepath.Join(r.stateDir, "docker"), filepath.Join(r.stateDir, "page")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for f, body := range map[string]string{"dockbump.service": renderUnit(r.env, deploy.Service), "dockbump.timer": renderUnit(r.env, deploy.Timer),
		"dockbump-page.service": renderUnit(r.env, deploy.PageService)} {
		if err := os.WriteFile(filepath.Join(r.env.UnitDir, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// installEverything : en plus, webhook, identifiants et minuteur actif : init --check n'a rien à redire.
func installEverything(r *rig) {
	r.t.Helper()
	os.WriteFile(filepath.Join(r.cfgDir, "webhook"), []byte("https://discord.com/api/webhooks/1/x\n"), 0o600)
	os.WriteFile(filepath.Join(r.stateDir, "docker", "config.json"), []byte("{}"), 0o600)
	r.docker.reply["systemctl is-enabled dockbump.timer"] = dockerx.Result{Out: "enabled\n"}
	r.docker.reply["systemctl is-active dockbump.timer"] = dockerx.Result{Out: "active\n"}
	r.docker.reply["systemctl is-active "+pageUnit] = dockerx.Result{Out: "active\n"}
}

func lines(l ...string) *strings.Reader { return strings.NewReader(strings.Join(l, "\n") + "\n") }

func TestInitCheckAllGreenAndEachFailure(t *testing.T) {
	r := newInitRig(t)
	installEverything(r)
	if code := r.run("init", "--check"); code != 0 {
		t.Fatalf("installation complète : code %d\n%s", code, r.out)
	}
	r.must("Aucun problème détecté")
	if len(r.detected) != 0 {
		t.Fatal("init --check ne regarde pas les piles")
	}
	if _, there := exists(r.cfg); there {
		t.Fatal("init --check n'écrit rien")
	}
	reply := func(k string, v dockerx.Result) func() {
		old, had := r.docker.reply[k]
		r.docker.reply[k] = v
		return func() {
			if had {
				r.docker.reply[k] = old
			} else {
				delete(r.docker.reply, k)
			}
		}
	}
	rename := func(from string) func() func() {
		return func() func() {
			os.Rename(from, from+".x")
			return func() { os.Rename(from+".x", from) }
		}
	}
	hook := filepath.Join(r.cfgDir, "webhook")
	for _, tc := range []struct {
		label  string
		want   []string
		break_ func() func()
	}{
		{"docker", []string{"✗ Docker", "systemctl start docker"}, func() func() {
			return reply("docker version --format {{.Server.Version}}", dockerx.Result{RC: 1, Err: "Cannot connect"})
		}},
		{"compose", []string{"✗ Docker Compose", "docker-compose-plugin"}, func() func() { return reply("docker compose version --short", dockerx.Result{RC: 1}) }},
		{"buildx", []string{"✗ Lecture des registres", "docker-buildx-plugin"}, func() func() { return reply("docker buildx version", dockerx.Result{RC: 1}) }},
		{"minuteur", []string{"⚠ Minuteur", "systemctl enable --now dockbump.timer"}, func() func() {
			return reply("systemctl is-active dockbump.timer", dockerx.Result{RC: 3})
		}},
		{"non root", []string{"⚠ Compte"}, func() func() {
			r.env.Euid = func() int { return 1000 }
			return func() { r.env.Euid = func() int { return 0 } }
		}},
		{"réseau", []string{"⚠ Réseau api.github.com:443", "injoignable"}, func() func() {
			r.env.Dial = func(string) error { return os.ErrDeadlineExceeded }
			return func() { r.env.Dial = func(string) error { return nil } }
		}},
		{"binaire absent", []string{"⚠ Binaire", "introuvable"}, func() func() {
			old := r.env.InstallBin
			r.env.InstallBin = filepath.Join(r.dir, "nope")
			return func() { r.env.InstallBin = old }
		}},
		{"webhook absent", []string{"⚠ Adresse de notification", "set-webhook"}, rename(hook)},
		{"webhook lisible", []string{"⚠ Adresse de notification", "chmod 600"}, func() func() {
			os.Chmod(hook, 0o644)
			return func() { os.Chmod(hook, 0o600) }
		}},
		{"unités", []string{"⚠ Unités systemd", "daemon-reload"}, rename(filepath.Join(r.env.UnitDir, "dockbump.timer"))},
		{"identifiants lisibles", []string{"⚠ Identifiants du registre", "chmod 600"}, func() func() {
			f := filepath.Join(r.stateDir, "docker", "config.json")
			os.Chmod(f, 0o644)
			return func() { os.Chmod(f, 0o600) }
		}},
		{"DOCKER_CONFIG donné", []string{"⚠ Identifiants du registre", filepath.Join(r.dir, "ailleurs", "config.json") + " absent"}, func() func() {
			r.vars["DOCKER_CONFIG"] = filepath.Join(r.dir, "ailleurs")
			return func() { delete(r.vars, "DOCKER_CONFIG") }
		}},
	} {
		undo := tc.break_()
		r.fresh()
		if code := r.run("init", "--check"); code != 1 {
			t.Fatalf("%s : code %d\n%s", tc.label, code, r.out)
		}
		for _, w := range tc.want {
			r.must(w)
		}
		undo()
	}
	r.fresh()
	if code := r.run("init", "--check"); code != 0 {
		t.Fatalf("après restauration : code %d\n%s", code, r.out)
	}
}

func TestInitStopsOnABlockingFailureBeforeLookingAtStacks(t *testing.T) {
	r := newInitRig(t)
	r.docker.reply["docker version --format {{.Server.Version}}"] = dockerx.Result{RC: 1, Err: "Cannot connect to the Docker daemon"}
	if code := r.run("init", "--yes"); code != 1 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("✗ Docker")
	r.must("Installation arrêtée")
	r.mustNot("Récapitulatif")
	if len(r.detected) != 0 {
		t.Fatal("aucune détection tant qu'un point bloquant échoue")
	}
	if _, there := exists(r.cfg); there {
		t.Fatal("rien n'est écrit")
	}
}

func TestInitBlocksWhenTheConfigurationFolderCannotBeUsed(t *testing.T) {
	r := newInitRig(t)
	notADir := filepath.Join(r.dir, "afile")
	os.WriteFile(notADir, []byte("x"), 0o644)
	r.vars["CONFIGURATION_DIRECTORY"] = filepath.Join(notADir, "etc")
	if code := r.run("init", "--yes", "--skip-checks"); code != 1 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("✗ Dossier des réglages")
	r.must("install -d -m 755 -o root -g root")
	if len(r.detected) != 0 {
		t.Fatal("pas de détection")
	}
}

const initHeader = "# Réglages de dockbump, créés par « dockbump init » le "

// initMid : du délai à la première pile, commentaires compris.
const initMid = "delai = \"3d\"\n\n# Une section [application] par application suivie. Une application absente de ce fichier n'est jamais modifiée.\n" +
	"# mode : \"notify\" (prévenir), \"auto\" (installer automatiquement) ou \"manual\" (ignorer).\n" +
	"# ignorer : les services à ne pas suivre. [application.service] : les réglages d'un seul service.\n\n"

// --yes : toutes les piles qui ont quelque chose à suivre, en notify ; jamais auto sans le demander.
func TestInitNonInteractiveFollowsEveryStackInNotify(t *testing.T) {
	r := newInitRig(t)
	only := stackSvc("dbonly", "db", "postgres")
	only.Excluded = "base de données sans version précise : avec le tag « latest »"
	broken := stackSvc("broken", "web", "nginx")
	broken.Problem = "fichier compose illisible"
	r.world = append(r.world, &stacks.Stack{Name: "dbonly", Services: []*stacks.Service{only}}, &stacks.Stack{Name: "broken", Services: []*stacks.Service{broken}})
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	got := r.read()
	if !strings.HasPrefix(got, initHeader) || !strings.Contains(got, "le 2026-10-19") ||
		!strings.HasSuffix(got, initMid+"[app]\nmode = \"notify\"\n\n[edge]\nmode = \"notify\"\n\n[other]\nmode = \"notify\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	if fi, _ := os.Stat(r.cfg); fi.Mode().Perm() != 0o644 {
		t.Fatalf("droits %v", fi.Mode())
	}
	for _, want := range []string{
		" ◆ Applications détectées\n\n   1. app      non suivi : db (base sans version précise)\n", "4. dbonly   non suivie : base sans version précise\n",
		"5. broken   ✗ web : fichier compose illisible\n", "✓ Réglages enregistrés",
		"   Applications         app, edge, other\n", "   Nouvelles versions   annoncées, jamais installées automatiquement\n",
		"L'installation ne modifie pas vos conteneurs.",
	} {
		r.must(want)
	}
	if r.detected[0] != nil {
		t.Fatal("init détecte toutes les piles")
	}
	if strings.Contains(got, "mode = \"auto\"") {
		t.Fatal("jamais auto sans le demander")
	}
}

func TestInitIncludeExcludeAndModeFlags(t *testing.T) {
	r := newInitRig(t)
	if code := r.run("init", "--yes", "--include", "app,other", "--exclude=other", "--mode", "auto"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.HasSuffix(got, initMid+"[app]\nmode = \"auto\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	r.must("Nouvelles versions   installées automatiquement après 3 jours\n")
	r = newInitRig(t)
	if code := r.run("init", "--yes", "--exclude", "app,edge,other"); code != 1 {
		t.Fatalf("tout exclu : code %d", code)
	}
	r.must("Aucune application n'est sélectionnée. Rien n'a été installé.")
	r = newInitRig(t)
	r.world = nil
	if code := r.run("init", "--yes"); code != 1 {
		t.Fatalf("aucune pile : code %d", code)
	}
	r.must("Aucune application Docker Compose n'a été trouvée")
}

func TestInitRefusesAnExistingFileUnlessForced(t *testing.T) {
	r := newInitRig(t)
	r.writeCfg("[edge]\n")
	if code := r.run("init", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must(" dockbump est déjà installé et configuré. Rien n'a été modifié.\n")
	r.must("Suivre une application      sudo dockbump add NOM\n")
	r.must("Refaire la configuration    sudo dockbump init --force\n")
	if r.read() != "[edge]\n" || len(r.detected) != 0 {
		t.Fatal("fichier existant : rien n'est détecté ni écrit")
	}
	r.fresh()
	if code := r.run("init", "--yes", "--force", "--include", "app"); code != 0 {
		t.Fatalf("--force : code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.HasSuffix(got, "\n[app]\nmode = \"notify\"\n") || strings.Contains(got, "[edge]") {
		t.Fatalf("fichier :\n%s", got)
	}
	if len(r.backups()) != 1 {
		t.Fatalf("sauvegardes : %v", r.backups())
	}
	r.must("Vos réglages actuels seront remplacés ; une copie en est conservée.")
	r.mustNot("-[edge]") // un aperçu en clair, pas un diff de tout le fichier
	if b := r.backups(); len(b) == 1 {
		r.must("Copie de l'ancien fichier : " + b[0])
	}
}

func TestInitInteractiveSession(t *testing.T) {
	r := newInitRig(t)
	// numéros (une réponse incomprise d'abord), application par application (idem ; 2 n'est pas choisie), délai, heures, comment être prévenu,
	// adresse, accord
	r.env.Stdin = lines("9", "3, 1", "7", "3", "rapide", "2=auto", "3=auto", "3", "2", "", "", "peut-être", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.HasSuffix(got, strings.Replace(initMid, "delai = \"3d\"\n", "delai = \"7d\"\n\n# Plage horaire des installations automatiques.\nfenetre = \"02:00-05:00\"\n", 1)+"[app]\nmode = \"notify\"\n\n[other]\nmode = \"auto\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	for _, want := range []string{
		"◆ 1/4  Applications à suivre", "Réponse non valide : des numéros entre 1 et 3.", "✓ app, other\n",
		"◆ 2/4  Quand une nouvelle version sort", "1. Me prévenir (recommandé)", "Réponse non valide : un numéro entre 1 et 3.",
		"◆ 3/5  Réglages par application", "Réponse non valide. Exemple : 2=auto, 5=auto", "◆ 4/7  Délai avant l'installation automatique", "2. 3 jours (recommandé)",
		"Un correctif pour une faille grave ou critique attend seulement 6 heures.",
		"◆ 6/7  Comment vous prévenir ?", "1. Par un message (Discord, ntfy ou autre)\n", "2. Sur une page web\n", "3. Les deux\n", "4. Plus tard\n", "◆ 7/7  Notifications",
		"   Prévenir             app\n",
		"   Installer            après 7 jours : other\n   Sécurité             faille grave ou critique corrigée après 6 heures\n" +
			"   Plage horaire        entre 02:00 et 05:00, sauf faille critique\n",
		"◆ 5/7  À quel moment installer ?", "1. À toute heure\n", "2. La nuit (entre 02:00 et 05:00)", "celles du serveur, où il est 15:04.",
		"   Vérification         toutes les heures\n   Notifications        à configurer plus tard\n   Page web             non activée\n",
		"Réponse non valide : répondez par o ou n.", "✓ Réglages enregistrés", " ✓ Installation terminée\n",
	} {
		r.must(want)
	}
	r.mustNot("Services non suivis")
	r.mustNot("   Applications   ") // chaque application est nommée une seule fois
	for mode, want := range map[string]string{"": "[app]\nmode = \"notify\"\n\n[edge]\nmode = \"notify\"\n\n[other]\nmode = \"notify\"\n",
		"2": "[app]\nmode = \"auto\"\n\n[edge]\nmode = \"auto\"\n\n[other]\nmode = \"auto\"\n"} {
		r = newInitRig(t)
		r.env.Stdin = lines("", mode, "", "", "", "", "")
		if code := r.run("init"); code != 0 {
			t.Fatalf("code %d\n%s", code, r.out)
		}
		if got := r.read(); !strings.HasSuffix(got, initMid+want) {
			t.Fatalf("mode %q : fichier :\n%s", mode, got)
		}
		if asked := strings.Contains(r.out.String(), "Délai avant l'installation automatique"); asked != (mode == "2") {
			t.Fatalf("mode %q : délai demandé = %v", mode, asked)
		}
		if told := strings.Contains(r.out.String(), "faille grave ou critique corrigée"); told != (mode == "2") { // rien ne s'installe tout seul en « Prévenir »
			t.Fatalf("mode %q : correctifs annoncés = %v", mode, told)
		}
		if asked := strings.Contains(r.out.String(), "À quel moment installer ?"); asked != (mode == "2") {
			t.Fatalf("mode %q : heures demandées = %v", mode, asked)
		}
	}
}

// Rien n'est écrit, activé ni installé avant l'accord final, où que l'on s'arrête.
func TestInitInteractiveStopsOrDeclinesWithoutWriting(t *testing.T) {
	url, hits := hookServer(t)
	for name, answers := range map[string][]string{
		"aucune réponse": {}, "quitter": {"q"}, "au mode": {""}, "au délai": {"", "2"}, "au moyen": {"", ""}, "à l'adresse": {"", "", "3"},
		"à l'accord, pour un message": {"", "", "", url}, "à l'accord, pour les deux": {"", "", "3", url}, "refus": {"", "", "3", url, "n"},
	} {
		r := newBareRig(t)
		r.env.Stdin = strings.NewReader(strings.Join(append(answers, ""), "\n"))
		if code := r.run("init"); code != 1 {
			t.Fatalf("%s : code %d\n%s", name, code, r.out)
		}
		r.must("Installation annulée. Rien n'a été modifié.")
		for _, f := range []string{r.cfgDir, r.stateDir, r.env.InstallBin, filepath.Join(r.env.UnitDir, serviceUnit)} {
			if _, there := exists(f); there {
				t.Fatalf("%s : %s est écrit", name, f)
			}
		}
		if len(r.docker.mutated) != 0 {
			t.Fatalf("%s : %v", name, r.docker.mutated)
		}
		r.mustNot("SECRET-TOKEN")
	}
	if len(*hits) != 3 { // l'adresse, elle, est essayée tout de suite
		t.Fatalf("messages de test : %v", *hits)
	}
	r := newInitRig(t)
	if code := r.run("--dry-run", "init", "--yes"); code != 0 {
		t.Fatalf("simulation : code %d", code)
	}
	r.must("Simulation : rien n'a été modifié.")
	if _, there := exists(r.cfg); there {
		t.Fatal("simulation : rien n'est écrit")
	}
}

// ── installation par init ──

// newBareRig : machine neuve (ni dossiers, ni unités, ni binaire installé) ; le binaire en cours est « src ».
func newBareRig(t *testing.T) *rig {
	r := newRig(t, "")
	for _, d := range []string{r.cfgDir, r.stateDir} {
		os.RemoveAll(d)
	}
	r.env.Binary = filepath.Join(r.dir, "src")
	os.WriteFile(r.env.Binary, []byte("#!/bin/sh\necho nouveau\n"), 0o755)
	r.env.InstallBin = filepath.Join(r.dir, "sbin", "dockbump")
	return r
}

func TestInitInstallsEverythingItself(t *testing.T) {
	r := newBareRig(t)
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	for d, mode := range map[string]os.FileMode{r.cfgDir: 0o755, r.stateDir: 0o700, filepath.Join(r.stateDir, "docker"): 0o700} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() || fi.Mode().Perm() != mode {
			t.Fatalf("dossier %s : %v %v", d, err, fi)
		}
	}
	fi, err := os.Stat(r.env.InstallBin)
	if err != nil || fi.Mode().Perm() != 0o755 || !sameContent(r.env.Binary, r.env.InstallBin) {
		t.Fatalf("binaire installé : %v %v", err, fi)
	}
	svc, err := os.ReadFile(filepath.Join(r.env.UnitDir, "dockbump.service"))
	if err != nil || !strings.Contains(string(svc), "ExecStart="+r.env.InstallBin+" run\n") || strings.Contains(string(svc), "--config") {
		t.Fatalf("unité de service : %v\n%s", err, svc)
	}
	if fi, _ := os.Stat(filepath.Join(r.env.UnitDir, "dockbump.timer")); fi == nil || fi.Mode().Perm() != 0o644 {
		t.Fatal("minuteur non écrit en 644")
	}
	if join(r.docker.mutated) != "systemctl daemon-reload,systemctl daemon-reload" {
		t.Fatalf("commandes systemctl (jamais le minuteur) : %v", r.docker.mutated)
	}
	// la page de suivi : unité posée en 644 avec le chemin du binaire, dossier page/ en 755 (l'état reste en 700), rien d'activé
	pu, err := os.ReadFile(filepath.Join(r.env.UnitDir, pageUnit))
	if err != nil || !strings.Contains(string(pu), "ExecStart="+r.env.InstallBin+" page\n") {
		t.Fatalf("unité de la page : %v\n%s", err, pu)
	}
	if fi, _ := os.Stat(filepath.Join(r.env.UnitDir, pageUnit)); fi == nil || fi.Mode().Perm() != 0o644 {
		t.Fatal("unité de la page non écrite en 644")
	}
	if fi, err := os.Stat(filepath.Join(r.stateDir, "page")); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o755 {
		t.Fatalf("dossier page/ : %v %v", err, fi)
	}
	if _, there := exists(r.cfg); !there {
		t.Fatal("la configuration doit être écrite ensuite")
	}
	r.must("Fichiers installés : ")
	flat := strings.Join(strings.Fields(r.out.String()), " ")
	for _, want := range []string{r.env.InstallBin, r.cfgDir, r.stateDir, "services systemd dockbump. Désinstallation complète : sudo dockbump uninstall."} {
		if !strings.Contains(flat, want) {
			t.Fatalf("%q absent de :\n%s", want, r.out)
		}
	}
	r.must("✓ Programme installé")
	r.mustNot("Points à corriger") // le plan le crée : pas un problème à afficher
	r.must("sudo systemctl enable --now dockbump.timer")
}

func TestInitInstallNeedsRootAndAsksFirst(t *testing.T) {
	r := newBareRig(t)
	r.env.Euid = func() int { return 1000 }
	if code := r.run("init", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("sudo " + r.env.Binary + " init\n")
	r.mustNot("install -d") // pas de dossier à créer à la main
	if _, there := exists(r.env.InstallBin); there || len(r.docker.mutated) != 0 {
		t.Fatal("rien n'est installé sans root")
	}
	r.fresh()
	r.env.Euid = func() int { return 0 }
	r.env.Stdin = lines("", "", "", "", "n")
	r.run("init")
	r.must("Installer ? [O/n]")
	r.must("Installation annulée")
	if _, there := exists(r.env.InstallBin); there || len(r.docker.mutated) != 0 {
		t.Fatal("refus : rien n'est installé")
	}
}

func TestInitInstallDryRunNoInstallAndExistingUnitsAreKept(t *testing.T) {
	r := newBareRig(t)
	if code := r.run("--dry-run", "init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("Simulation : rien n'a été modifié.")
	if _, there := exists(r.env.InstallBin); there || len(r.docker.mutated) != 0 {
		t.Fatal("simulation : rien n'est installé")
	}
	r.fresh()
	if code := r.run("init", "--yes", "--no-install"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if _, there := exists(r.env.InstallBin); there {
		t.Fatal("--no-install : pas de binaire installé")
	}
	r = newBareRig(t)
	os.MkdirAll(r.env.UnitDir, 0o755)
	mine := filepath.Join(r.env.UnitDir, "dockbump.service")
	os.WriteFile(mine, []byte("[Service]\n# adaptée\n"), 0o644)
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	// sans marqueur de version, c'est une unité ancienne : remplacée, l'ancienne gardée en sauvegarde
	r.must("Fichiers mis à jour, avec sauvegarde de l'ancienne version : dockbump.service")
	if baks, _ := filepath.Glob(mine + ".bak-*"); len(baks) != 1 {
		t.Fatalf("sauvegardes : %v", baks)
	} else if b, _ := os.ReadFile(baks[0]); string(b) != "[Service]\n# adaptée\n" {
		t.Fatalf("sauvegarde : %s", b)
	}
}

func TestInitReplacesAnOutdatedInstalledBinary(t *testing.T) {
	r := newBareRig(t)
	os.MkdirAll(filepath.Dir(r.env.InstallBin), 0o755)
	os.WriteFile(r.env.InstallBin, []byte("ancienne version"), 0o755)
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if !sameContent(r.env.Binary, r.env.InstallBin) {
		t.Fatal("l'ancien binaire doit être remplacé")
	}
}

// Une unité d'une version plus ancienne (ancien format, --config) est mise à jour par init, après sauvegarde ; une
// unité déjà à la version courante (même adaptée) n'est pas touchée.
func TestInitUpdatesAnOutdatedUnitAfterABackup(t *testing.T) {
	r := newInitRig(t)
	installEverything(r)
	unit := filepath.Join(r.env.UnitDir, "dockbump.service")
	old := "[Service]\nExecStart=/usr/local/sbin/dockbump --config /etc/dockbump/updates.toml check\n"
	os.WriteFile(unit, []byte(old), 0o644)
	r.fresh()
	if code := r.run("init", "--check"); code != 1 {
		t.Fatalf("--check : code %d", code)
	}
	r.must("⚠ Unités systemd : dockbump.service à mettre à jour")
	r.must("sudo dockbump migrate")
	r.fresh()
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("Fichiers mis à jour, avec sauvegarde de l'ancienne version : dockbump.service")
	if b, _ := os.ReadFile(unit); string(b) != renderUnit(r.env, deploy.Service) {
		t.Fatalf("unité non mise à jour :\n%s", b)
	}
	baks, _ := filepath.Glob(unit + ".bak-*")
	if len(baks) != 1 {
		t.Fatalf("sauvegardes : %v", baks)
	}
	if b, _ := os.ReadFile(baks[0]); string(b) != old {
		t.Fatal("sauvegarde différente de l'ancienne unité")
	}
	if join(r.docker.mutated) != "systemctl daemon-reload" {
		t.Fatalf("commandes : %v", r.docker.mutated)
	}
	adapted := renderUnit(r.env, deploy.Service) + "# adaptée\n"
	os.WriteFile(unit, []byte(adapted), 0o644)
	r = newInitRig(t)
	os.WriteFile(filepath.Join(r.env.UnitDir, "dockbump.service"), []byte(adapted), 0o644)
	r.run("init", "--yes")
	if b, _ := os.ReadFile(filepath.Join(r.env.UnitDir, "dockbump.service")); string(b) != adapted {
		t.Fatal("unité à la version courante écrasée")
	}
}

// Ce qui va bien tient en une ligne ; la fin ne donne que les commandes qui servent encore, jamais une vérification déjà en route.
func TestInitSummaryAndTheLastScreen(t *testing.T) {
	r := newInitRig(t)
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("   ✓ Docker 27.0.1 · Compose 2.29.0 · Internet\n")
	r.mustNot("Adresse de notification") // pas un problème d'installation
	r.must(" ✓ Installation terminée\n\n   Activer les notifications   sudo dockbump set-webhook\n   Activer la vérification     sudo systemctl enable --now dockbump.timer\n" +
		"   Modifier les réglages       sudo dockbump edit\n")
	r.must("Sans notifications ni page web")
	r.mustNot("Première vérification")
	r = newInitRig(t)
	installEverything(r)
	r.run("init", "--yes")
	r.must(" ✓ Installation terminée\n\n   Consulter la page web       https://192.0.2.7:8095/\n   Modifier les réglages       sudo dockbump edit\n")
	for _, no := range []string{"set-webhook", "systemctl enable", "Sans notifications ni page web", "dockbump check", "⚠ Watchtower"} {
		r.mustNot(no)
	}
	r = newInitRig(t) // présents mais lisibles par d'autres : la protection est rappelée
	installEverything(r)
	os.Chmod(filepath.Join(r.cfgDir, "webhook"), 0o644)
	os.Chmod(filepath.Join(r.stateDir, "docker", "config.json"), 0o644)
	r.run("init", "--yes")
	r.must("adresse de notification est lisible")
	r.must("identifiants de registre sont lisibles")
	r.must("chmod 600")
}

func TestParseModes(t *testing.T) {
	chosen := []int{0, 2}
	for in, want := range map[string]string{"": "map[] ", "auto": "map[] auto", "3=auto": "map[2:auto] ", " 1=manual , 3=auto": "map[0:manual 2:auto] "} {
		m, all, ok := parseModes(in, chosen)
		if got := fmt.Sprint(m) + " " + all; !ok || got != want {
			t.Errorf("%q : %q %v ; attendu %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"2=auto", "3=rapide", "rapide", "3", "x=auto"} {
		if _, _, ok := parseModes(bad, chosen); ok {
			t.Errorf("%q accepté", bad)
		}
	}
}

func TestShortTexts(t *testing.T) {
	if got := shortProblem(`docker compose config a échoué : compose file "/srv/w/compose.base.yml" is invalid: open /srv/w/compose.base.yml: no such file or directory`); got != "compose.base.yml introuvable dans /srv/w" {
		t.Errorf("problème : %q", got)
	}
	for in, want := range map[string]string{
		"base de données sans version précise : avec le tag « construite »": "base sans version précise", "image épinglée : sa version est figée dans le fichier compose": "version figée",
		"image construite sur ce serveur : aucune nouvelle version à rechercher": "image locale", "Watchtower : cet outil met déjà à jour des conteneurs": "outil de mise à jour",
	} {
		if got := shortReason(in); got != want {
			t.Errorf("%q : %q", in, got)
		}
	}
	if p := (palette{on: true}); p.ok("✓") != "\x1b[38;5;114m✓\x1b[0m" || p.ok("") != "" || (palette{}).ok("✓") != "✓" {
		t.Error("couleurs")
	}
	if p := (palette{on: true, light: true}); p.ok("✓") == (palette{on: true}).ok("✓") || p.accent("x") == (palette{on: true}).accent("x") {
		t.Error("un fond clair a des couleurs plus soutenues")
	}
}

// Une Entrée pressée pendant une attente n'est pas une réponse : sur un terminal, ce qui a été tapé avant la question est
// oublié.
func TestTypeAheadIsDropped(t *testing.T) {
	p := &prompter{r: bufio.NewReader(strings.NewReader("tapé trop tôt\nvraie réponse\n")), out: io.Discard}
	if a, _ := p.ask("? "); a != "tapé trop tôt" { // sans terminal : rien n'est oublié
		t.Fatalf("réponse %q", a)
	}
	p.drop = func() bool { return true }
	if _, err := p.ask("? "); err == nil {
		t.Fatal("ce qui était déjà tapé doit être oublié")
	}
}

// Une lecture de GitHub par heure suffit presque toujours. Au-delà, init règle l'intervalle qui convient et le dit : il n'y a rien à demander.
func TestInitSetsAGithubIntervalOnlyWhenNeeded(t *testing.T) {
	big := func(t *testing.T, n int) *rig {
		r := newInitRig(t)
		r.world = nil
		for i := range n {
			name := fmt.Sprintf("app%02d", i)
			db := stackSvc(name, "db", "postgres:18.1")
			db.Database = true
			r.world = append(r.world, &stacks.Stack{Name: name, Services: []*stacks.Service{stackSvc(name, "web", "ghcr.io/acme/"+name+":1"), stackSvc(name, "cache", "valkey/valkey:8"), db}})
		}
		return r
	}
	const title, why = "Lecture de GitHub", "   Lecture de GitHub    toutes les 3 h, car GitHub limite le nombre de requêtes\n"
	r := big(t, 24) // 25 images : 50 listes
	if code := r.run("init", "--yes"); code != 0 || strings.Contains(r.read(), "lecture_github") || strings.Contains(r.out.String(), title) {
		t.Fatalf("code %d\n%s\n%s", code, r.out, r.read())
	}
	r = big(t, 60) // 61 images : 122 listes
	if code := r.run("init", "--yes"); code != 0 || !strings.Contains(r.read(), "\nlecture_github = \"3h\"\n") {
		t.Fatalf("code %d\n%s\n%s", code, r.out, r.read())
	}
	r.must(why)
	r = big(t, 60) // au terminal aussi : aucune question de plus
	r.env.Stdin = lines("", "", "4", "")
	if code := r.run("init"); code != 0 || !strings.Contains(r.read(), "\nlecture_github = \"3h\"\n") {
		t.Fatalf("code %d\n%s\n%s", code, r.out, r.read())
	}
	r.must(why)
	if strings.Count(r.out.String(), title) != 1 {
		t.Fatalf("dit une fois, dans le récapitulatif :\n%s", r.out)
	}
	r = big(t, 60) // seulement pour ce qui est suivi
	r.env.Stdin = lines("1, 2", "", "4", "")
	if code := r.run("init"); code != 0 || strings.Contains(r.read(), "lecture_github") || strings.Contains(r.out.String(), title) {
		t.Fatalf("code %d\n%s\n%s", code, r.out, r.read())
	}
	s := &setup{env: r.env, run: r.docker, yes: true, github: "24h"}
	mustHave(t, strings.Join(s.recap(nil, "3d", "", false), "\n"), "toutes les 24 h, car") // jamais « toutes les 1 jour »
	// un jeton lève la limite
	r = big(t, 60)
	if err := os.WriteFile(toolPaths(r.env, globals{config: r.cfg}).GithubToken, []byte("jeton\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := r.run("init", "--yes"); code != 0 || strings.Contains(r.read(), "lecture_github") {
		t.Fatalf("code %d\n%s", code, r.read())
	}
}
