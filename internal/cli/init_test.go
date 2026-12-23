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
	r.must("tout est en ordre")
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
		{"docker", []string{"✗ Docker", "démarrer le démon"}, func() func() {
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
		{"webhook absent", []string{"⚠ Webhook", "set-webhook"}, rename(hook)},
		{"webhook lisible", []string{"⚠ Webhook", "chmod 600"}, func() func() {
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
	r.must("init s'arrête")
	r.mustNot("Ce que je vais faire")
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
	r.must("✗ Dossier de configuration")
	r.must("install -d -m 755 -o root -g root")
	if len(r.detected) != 0 {
		t.Fatal("pas de détection")
	}
}

const initHeader = "# Configuration de dockbump, écrite par « dockbump init » le "

// initMid : du délai à la première pile, commentaires compris.
const initMid = "delai = \"3d\"\n\n# Une section par pile suivie ; une pile absente d'ici n'est jamais touchée.\n" +
	"# mode : \"notify\" prévient sans rien installer · \"auto\" installe seul · \"manual\" ne fait rien.\n" +
	"# ignorer : services de la pile à laisser de côté. [pile.service] : réglage d'un seul service.\n\n"

// --yes : toutes les piles qui ont quelque chose à suivre, en notify ; jamais auto sans le demander.
func TestInitNonInteractiveFollowsEveryStackInNotify(t *testing.T) {
	r := newInitRig(t)
	only := stackSvc("dbonly", "db", "postgres:17")
	only.Excluded = "base de données : écartée d'office"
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
		"Piles Compose trouvées", "  1  app      1 service    db écarté (base de données)",
		"dbonly   —            rien à suivre (base de données)", "broken   —            ✗ web : fichier compose illisible",
		"✓ vos choix sont enregistrés, aucun conteneur n'a été touché",
		" │  📦 3 piles     app · edge · other\n", " │  🔔 prévenir    partout : dès qu'une version sort ; c'est vous qui l'installez\n",
		" │  ⏳ 3 jours     avant d'installer, seulement si vous passez une pile en auto\n",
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
	r.must("⚡ auto        partout")
	r = newInitRig(t)
	if code := r.run("init", "--yes", "--exclude", "app,edge,other"); code != 1 {
		t.Fatalf("tout exclu : code %d", code)
	}
	r.must("aucune pile retenue")
	r = newInitRig(t)
	r.world = nil
	if code := r.run("init", "--yes"); code != 1 {
		t.Fatalf("aucune pile : code %d", code)
	}
	r.must("aucune pile Docker Compose")
}

func TestInitRefusesAnExistingFileUnlessForced(t *testing.T) {
	r := newInitRig(t)
	r.writeCfg("[edge]\n")
	if code := r.run("init", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must(" existe déjà   rien n'est changé\n │\n │  Pour suivre une pile de plus :\n │       sudo dockbump add PILE\n")
	r.must(" │  Pour tout refaire (l'ancien fichier est gardé en copie) :\n │       sudo dockbump init --force\n ╰─\n")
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
	r.must(" ◆ Vos choix   à enregistrer dans " + r.cfg)
	r.must(" ╰─ l'ancien fichier est gardé en copie (config.toml.bak-<date>)\n")
	r.mustNot("-[edge]") // un aperçu en clair, pas un diff de tout le fichier
	if b := r.backups(); len(b) == 1 {
		r.must("copie de l'ancien fichier : " + b[0])
	}
}

func TestInitInteractiveSession(t *testing.T) {
	r := newInitRig(t)
	// numéros (une réponse incomprise d'abord), modes en une question (idem ; 2 n'est pas choisie), écriture
	r.env.Stdin = lines("9", "3, 1", "rapide", "2=auto", "3=auto", "o")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.HasSuffix(got, initMid+"[app]\nmode = \"notify\"\n\n[other]\nmode = \"auto\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	r.must("réponse non comprise : des numéros entre 1 et 3")
	r.must("réponse non comprise : Entrée, un mode")
	r.must(" ◆ Vos choix   à enregistrer dans " + r.cfg + "\n │\n │  📦 2 piles     app · other\n")
	r.must(" │  🔔 prévenir    dès qu'une version sort ; c'est vous qui l'installez : app\n")
	r.must(" │  ⚡ auto        installe seul les nouvelles versions, et vous le dit : other\n")
	r.must(" │  ⏳ 3 jours     avant d'installer une nouvelle version, en auto\n")
	r.mustNot("de côté")
	r.must("✓ vos choix sont enregistrés")
	if len(r.docker.mutated) != 0 {
		t.Fatalf("sans réponse, le minuteur n'est pas activé : %v", r.docker.mutated)
	}
	for answers, want := range map[string]string{"": "[app]\nmode = \"notify\"\n\n[edge]\nmode = \"notify\"\n\n[other]\nmode = \"notify\"\n",
		"auto": "[app]\nmode = \"auto\"\n\n[edge]\nmode = \"auto\"\n\n[other]\nmode = \"auto\"\n"} {
		r = newInitRig(t)
		r.env.Stdin = lines("tout", answers, "o")
		if code := r.run("init"); code != 0 {
			t.Fatalf("code %d\n%s", code, r.out)
		}
		if got := r.read(); !strings.HasSuffix(got, want) {
			t.Fatalf("mode %q : fichier :\n%s", answers, got)
		}
	}
}

func TestInitInteractiveStopsOrDeclinesWithoutWriting(t *testing.T) {
	for name, answers := range map[string]*strings.Reader{
		"réponses épuisées": lines("1"),
		"aucune pile":       lines("", "q"),
		"Entrée seule":      lines("", ""),
		"refus d'écrire":    lines("1", "", "n"),
	} {
		r := newInitRig(t)
		r.env.Stdin = answers
		if code := r.run("init"); code != 1 {
			t.Fatalf("%s : code %d\n%s", name, code, r.out)
		}
		if _, there := exists(r.cfg); there {
			t.Fatalf("%s : rien n'est écrit", name)
		}
	}
	r := newInitRig(t)
	if code := r.run("--dry-run", "init", "--yes"); code != 0 {
		t.Fatalf("simulation : code %d", code)
	}
	r.must("[simulation] rien n'est écrit")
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
	r.must("• installer l'unité systemd " + pageUnit + " (page de suivi, facultative ; jamais activée sans votre accord)\n")
	if _, there := exists(r.cfg); !there {
		t.Fatal("la configuration doit être écrite ensuite")
	}
	r.must("Ce que je vais faire")
	r.must("• installer le binaire dans " + filepath.Dir(r.env.InstallBin) + "\n")
	r.must("• installer l'unité systemd dockbump.service")
	r.must("• créer " + r.cfgDir + ", " + r.stateDir + ", ")
	r.must("✓ installé")
	r.mustNot("Dossier du verrou") // le plan le crée : pas un problème à afficher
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
	r.env.Stdin = strings.NewReader("n\n" + strings.Repeat("\n", 40))
	r.run("init")
	r.must("installation ignorée")
	if _, there := exists(r.env.InstallBin); there || len(r.docker.mutated) != 0 {
		t.Fatal("refus : rien n'est installé")
	}
}

func TestInitInstallDryRunNoInstallAndExistingUnitsAreKept(t *testing.T) {
	r := newBareRig(t)
	if code := r.run("--dry-run", "init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("[simulation] rien n'est installé")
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
	r.must("• mettre à jour l'unité systemd dockbump.service")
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
	r.must("⚠ Unités systemd — dockbump.service d'une version plus ancienne")
	r.must("sudo dockbump migrate")
	r.fresh()
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("• mettre à jour l'unité systemd dockbump.service")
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

// Ce qui va bien tient en une ligne par groupe ; ce qui reste à faire vient à la fin, numéroté.
func TestInitSummaryAndWhatIsLeftToDo(t *testing.T) {
	r := newInitRig(t)
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must(" │  ✓ Docker 27.0.1 · Compose 2.29.0 · buildx\n")
	r.must(" │  ✓ GitHub et Docker Hub joignables\n")
	r.mustNot("Webhook de notification") // pas un problème d'installation : dans « Reste à faire »
	r.must(" ◆ Reste à faire   dans l'ordre\n │\n │  1. Brancher les notifications")
	r.must("\n │       sudo dockbump set-webhook\n │\n │  2. Faire un premier passage")
	r.must("\n │       sudo dockbump check\n │\n │  3. Seulement si ce passage dit « privée sans identifiants lisibles »")
	r.must("\n │       sudo env DOCKER_CONFIG=" + r.stateDir + "/docker docker login <registre> -u <compte> --password-stdin\n")
	r.must(" ╰─ Ensuite, pour un passage automatique toutes les heures (observation seulement, ni message ni installation) :\n        sudo systemctl enable --now dockbump.timer")
	installEverything(r)
	r = newInitRig(t)
	installEverything(r)
	r.run("init", "--yes")
	r.must(" ◆ C'est prêt   plus rien à faire\n")
	r.must("\n │       sudo dockbump check\n")
	r.mustNot("Reste à faire")
	r.mustNot("systemctl enable")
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
	if got := shortProblem(`docker compose config a échoué : compose file "/srv/w/compose.base.yml" is invalid: open /srv/w/compose.base.yml: no such file or directory`); got != "compose.base.yml introuvable" {
		t.Errorf("problème : %q", got)
	}
	for in, want := range map[string]string{
		"base de données : une montée de version…": "base de données", "image épinglée par digest dans le compose : gérée à la main": "épinglée par digest",
		"image construite localement (build dans le compose) : aucun registre": "construite ici", "proxy du socket Docker : on n'y touche pas": "proxy du socket",
	} {
		if got := shortReason(in); got != want {
			t.Errorf("%q : %q", in, got)
		}
	}
	if p := (palette{on: true}); p.ok("✓") != "\x1b[32m✓\x1b[0m" || (palette{}).ok("✓") != "✓" {
		t.Error("couleurs")
	}
	// le bleu de Docker, nulle part le cyan ni le violet du terminal
	p := palette{on: true}
	for _, got := range []string{p.title("Serveur", ""), p.bar("x"), p.end(""), p.delay("1 jour"), p.modeName("notify"), p.accent("x"), p.strong("x")} {
		if !strings.Contains(got, "38;5;27m") {
			t.Errorf("bleu attendu : %q", got)
		}
	}
}

// Une Entrée pressée pendant une attente n'est pas une réponse : sur un terminal, ce qui a été tapé avant la question est
// oublié ; une réponse vide fait reposer la question.
func TestTypeAheadIsDroppedAndAnEmptyAnswerAsksAgain(t *testing.T) {
	r := newInitRig(t)
	p := &prompter{r: bufio.NewReader(strings.NewReader("tapé trop tôt\nvraie réponse\n")), out: io.Discard}
	if a, _ := p.ask("? "); a != "tapé trop tôt" { // sans terminal : rien n'est oublié
		t.Fatalf("réponse %q", a)
	}
	p.drop = func() bool { return true }
	if _, err := p.ask("? "); err == nil {
		t.Fatal("ce qui était déjà tapé doit être oublié")
	}
	r.env.Stdin = lines("", "1", "", "o")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("tapez les numéros des piles à suivre")
	if got := r.read(); !strings.HasSuffix(got, initMid+"[app]\nmode = \"notify\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
}
