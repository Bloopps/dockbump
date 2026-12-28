package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/dockerx"
)

func (r *rig) unit() string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.env.UnitDir, serviceUnit))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *rig) wantPass(want, when string) {
	r.t.Helper()
	if got, _ := schedule(r.env); got != want {
		r.t.Fatalf("%s : passage automatique %q, attendu %q\n%s", when, got, want, r.out)
	}
}

func (r *rig) dropIn(text string) {
	r.t.Helper()
	d := filepath.Join(r.env.UnitDir, serviceUnit+".d")
	if err := os.MkdirAll(d, 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "override.conf"), []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func TestModeOf(t *testing.T) {
	for text, want := range map[string]string{
		"ExecStart=/usr/local/sbin/dockbump check\n":                           passCheck,
		"ExecStart=/usr/local/sbin/dockbump run\n":                             passRun,
		"ExecStart=/usr/local/sbin/dockbump --config /etc/x.toml check\n":      passCheck,
		"ExecStart=/usr/local/sbin/dockbump --dry-run run\n":                   "",
		"ExecStart=/usr/local/sbin/dockbump page\n":                            "",
		"ExecStart=/usr/bin/autre run\n":                                       "",
		"# ExecStart=/usr/local/sbin/dockbump run\n":                           "",
		"ExecStart=\nExecStart=/usr/local/sbin/dockbump run\n":                 passRun,
		"ExecStart=/x/dockbump run\nExecStart=\nExecStart=/x/dockbump check\n": passCheck,
	} {
		if got, _ := modeOf(text); got != want {
			t.Errorf("%q : %q, attendu %q", text, got, want)
		}
	}
}

// L'accord final fait suivre les choix à l'unité et démarre le minuteur ; sans lui, une unité déjà là reste en observation.
func TestInitSetsTheAutomaticPass(t *testing.T) {
	for answer, want := range map[string]string{"": passRun, "o": passRun, "n": passCheck} {
		r := newInitRig(t)
		r.env.Stdin = lines("", "", "", "", answer)
		r.run("init")
		r.must("Vérification         toutes les heures\n")
		r.wantPass(want, "réponse "+answer)
		r.mustNot(runModeCmd)
		if on := slices.Contains(r.docker.mutated, enableTimer); on != (want == passRun) {
			t.Fatalf("réponse %q : minuteur activé = %v", answer, on)
		}
	}
	seen := newInitRig(t) // il tourne déjà en observation
	installEverything(seen)
	seen.writeCfg("[edge]\n")
	os.Remove(filepath.Join(seen.cfgDir, "webhook"))
	seen.env.Stdin = lines("", "o")
	seen.run("init")
	seen.must("◆ 1/2  Notifications")
	seen.must("◆ 2/2  Appliquer vos choix ?")
	seen.must("observe seulement")
	seen.wantPass(passRun, "suivre les choix")
	late := newInitRig(t) // relancé : le minuteur laissé pour plus tard est proposé, et peut attendre encore
	late.writeCfg("[edge]\nmode = \"auto\"\n")
	late.env.Stdin = lines("", "n", "")
	late.run("init")
	late.must("Après le\n   délai, il installe celles que vous avez choisi")
	late.wantPass(passCheck, "refusé")
	if slices.Contains(late.docker.mutated, enableTimer) {
		t.Fatal("refusé : le minuteur reste arrêté")
	}
	r := newInitRig(t)
	r.run("init", "--yes")
	r.wantPass(passCheck, "--yes sur une unité déjà là")
	r.must(runModeCmd)
	r = newInitRig(t)
	r.run("init", "--yes", "--passage", "run")
	r.wantPass(passRun, "--passage run")
	r.must("vous prévient, sans rien installer")
	r = newBareRig(t)
	r.run("init", "--yes", "--passage", "check")
	r.wantPass(passCheck, "installation neuve en observation")
	r = newInitRig(t)
	if r.run("--dry-run", "init", "--yes", "--passage", "run"); strings.Contains(r.unit(), " run\n") {
		t.Fatal("simulation : l'unité ne change pas")
	}
	if code := r.run("init", "--passage", "auto"); code != 2 {
		t.Fatalf("valeur inconnue : code %d", code)
	}
}

// Avec un fichier déjà là, init --passage change l'unité et rien d'autre.
func TestInitPassageOnAnInstalledTool(t *testing.T) {
	r := newInitRig(t)
	r.writeCfg("[edge]\nmode = \"auto\"\n")
	if code := r.run("init", "--passage", "run"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.wantPass(passRun, "run")
	r.must("vous prévient, puis installe après le délai ce que vous avez choisi")
	if r.read() != "[edge]\nmode = \"auto\"\n" || len(r.detected) != 0 {
		t.Fatal("le fichier de choix ne change pas")
	}
	r.run("init", "--passage", "check")
	r.wantPass(passCheck, "check")
	r.env.Stdin = lines("", "o")
	r.run("init")
	r.wantPass(passCheck, "arrêté à la question suivante : aucune réponse n'est appliquée")
	r.env.Stdin = lines("", "o", "")
	r.run("init")
	r.wantPass(passRun, "question posée quand l'outil observe seulement")
}

// Une surcharge systemd appartient au propriétaire : lue, jamais modifiée.
func TestScheduleOverrideIsReadAndNeverChanged(t *testing.T) {
	r := newInitRig(t)
	r.dropIn("[Service]\nExecStart=\nExecStart=/usr/local/sbin/dockbump run\n")
	r.wantPass(passRun, "surcharge")
	r.env.Stdin = lines("", "", "", "", "")
	r.run("init")
	if strings.Contains(r.unit(), " run\n") || !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatal("l'unité ne change pas : la surcharge décide")
	}
	before := r.unit()
	if code := r.run("init", "--passage", "check"); code != 1 || r.unit() != before {
		t.Fatalf("code %d", code)
	}
	r.must("déjà réglée par votre surcharge systemd")
	r.wantPass(passRun, "toujours la surcharge")
	r = newInitRig(t) // surcharge en observation : l'accord démarre le minuteur, sans toucher à l'unité ni promettre de message
	r.dropIn("[Service]\nExecStart=\nExecStart=/usr/local/sbin/dockbump check\n")
	before = r.unit()
	r.env.Stdin = lines("", "", "", "")
	r.run("init")
	r.must("sans message ni installation")
	if r.unit() != before || !slices.Contains(r.docker.mutated, enableTimer) {
		t.Fatalf("unité changée, ou minuteur non activé : %v", r.docker.mutated)
	}
	r = newInitRig(t)
	r.dropIn("[Service]\nEnvironment=X=1\n") // une surcharge d'autre chose ne décide de rien
	r.run("init", "--yes", "--passage", "run")
	r.wantPass(passRun, "surcharge sans ExecStart")
}

// Après un changement de choix, on sait si le passage automatique les suivra.
func TestAChangeSaysWhenTheAutomaticPassIgnoresIt(t *testing.T) {
	r := newInitRig(t)
	r.writeCfg("[edge]\n")
	if code := r.run("add", "app", "--mode", "auto", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("observe seulement")
	r.must(runModeCmd)
	r.must(timerOnCmd)
	r.fresh()
	r.docker.reply["systemctl is-active dockbump.timer"] = dockerx.Result{Out: "active\n"}
	r.run("init", "--passage", "run")
	r.run("add", "other", "--yes")
	r.mustNot("observe seulement")
	r.mustNot(timerOnCmd)
	r = newRig(t, "[edge]\n") // sans unité installée : rien à dire
	r.run("add", "app", "--yes")
	r.mustNot("érification automatique")
}
