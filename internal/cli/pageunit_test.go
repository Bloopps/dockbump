package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/deploy"
)

// La page de suivi : l'unité est proposée (aperçu, confirmation), jamais activée ni démarrée par l'outil.
func TestMigratePageUnit(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.env.InstallBin = "/usr/local/sbin/dockbump"
	os.MkdirAll(r.env.UnitDir, 0o755)
	for _, f := range []struct{ name, body string }{{"dockbump.service", deploy.Service}, {"dockbump.timer", deploy.Timer}} {
		os.WriteFile(filepath.Join(r.env.UnitDir, f.name), []byte(renderUnit(r.env, f.body)), 0o644)
	}
	unit := filepath.Join(r.env.UnitDir, pageUnit)
	pageDir := filepath.Join(r.stateDir, "page")

	// refus : rien n'est écrit, ni l'unité ni le dossier
	r.env.Stdin = strings.NewReader("n\n")
	r.fresh()
	if code := r.run("migrate"); code != 0 {
		t.Fatalf("code %d : %s", code, r.out)
	}
	r.must("dockbump-page.service n'est pas installée")
	r.must("+ExecStart=/usr/local/sbin/dockbump page")
	r.must("La page web n'a pas été installée")
	if _, there := exists(unit); there {
		t.Fatal("unité écrite malgré le refus")
	}
	if _, there := exists(pageDir); there {
		t.Fatal("dossier page/ créé malgré le refus")
	}

	// simulation : rien non plus
	r.fresh()
	r.run("--dry-run", "migrate", "--yes")
	if _, there := exists(unit); there || len(r.docker.mutated) != 0 {
		t.Fatalf("--dry-run a écrit : %v", r.docker.mutated)
	}

	// acceptation : unité en 644, dossier page/ en 755, rechargement de systemd, jamais enable ni start
	r.fresh()
	if code := r.run("migrate", "--yes"); code != 0 {
		t.Fatalf("code %d : %s", code, r.out)
	}
	b, err := os.ReadFile(unit)
	if err != nil || !strings.Contains(string(b), "ExecStart=/usr/local/sbin/dockbump page\n") || !strings.Contains(string(b), "DynamicUser=yes") {
		t.Fatalf("unité : %v\n%s", err, b)
	}
	if fi, _ := os.Stat(unit); fi == nil || fi.Mode().Perm() != 0o644 {
		t.Fatal("unité non écrite en 644")
	}
	if fi, err := os.Stat(pageDir); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("dossier page/ : %v %v", err, fi)
	}
	if join(r.docker.mutated) != "systemctl daemon-reload" {
		t.Fatalf("commandes : %v (ni enable ni start)", r.docker.mutated)
	}
	r.must("Pour activer la page web :\n    sudo systemctl enable --now dockbump-page.service")

	// installée : plus rien à proposer
	r.fresh()
	r.run("migrate", "--yes")
	r.must("unités systemd sont à jour")
}

func TestMigratePageUnitOlderVersionKeepsTheChosenPort(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.env.InstallBin = "/usr/local/sbin/dockbump"
	os.MkdirAll(r.env.UnitDir, 0o755)
	for _, f := range []struct{ name, body string }{{"dockbump.service", deploy.Service}, {"dockbump.timer", deploy.Timer}} {
		os.WriteFile(filepath.Join(r.env.UnitDir, f.name), []byte(renderUnit(r.env, f.body)), 0o644)
	}
	unit := filepath.Join(r.env.UnitDir, pageUnit)
	old := "# dockbump-unit-version: 1\n[Service]\nExecStart=/usr/local/sbin/dockbump page --port 9123\nNice=5\n"
	os.WriteFile(unit, []byte(old), 0o644)
	if code := r.run("migrate", "--yes"); code != 0 {
		t.Fatalf("code %d : %s", code, r.out)
	}
	b, _ := os.ReadFile(unit)
	if !strings.Contains(string(b), "ExecStart=/usr/local/sbin/dockbump page --port 9123\n") || !strings.Contains(string(b), "DynamicUser=yes") ||
		!strings.Contains(string(b), "dockbump-unit-version: 4") || strings.Contains(string(b), "Nice=5") {
		t.Fatalf("unité remplacée sans garder le port :\n%s", b)
	}
	if baks, _ := filepath.Glob(unit + ".bak-*"); len(baks) != 1 {
		t.Fatalf("sauvegardes : %v", baks)
	}
	// un ExecStart qui n'est pas celui de cet outil n'est pas recopié
	os.WriteFile(unit, []byte("# dockbump-unit-version: 1\nExecStart=/opt/autre page --port 9123\n"), 0o644)
	r.fresh()
	r.run("migrate", "--yes")
	if b, _ := os.ReadFile(unit); strings.Contains(string(b), "9123") || !strings.Contains(string(b), "ExecStart=/usr/local/sbin/dockbump page\n") {
		t.Fatalf("ExecStart étranger recopié :\n%s", b)
	}
	// une unité d'une version plus ancienne mais identique, hors marqueur, est à jour ; la version courante est laissée même adaptée
	os.WriteFile(unit, []byte(strings.Replace(renderUnit(r.env, deploy.PageService), "RestartSec=10s", "RestartSec=30s", 1)), 0o644)
	r.fresh()
	r.run("migrate", "--yes")
	r.must("unités systemd sont à jour")
	if b, _ := os.ReadFile(unit); !strings.Contains(string(b), "RestartSec=30s") {
		t.Fatal("unité adaptée de la version courante écrasée")
	}
}

func TestKeepPagePortOnlyForANumericPortOfThisBinary(t *testing.T) {
	env := &Env{InstallBin: "/usr/local/sbin/dockbump"}
	want := renderUnit(env, deploy.PageService)
	for _, installed := range []string{
		"ExecStart=/usr/local/sbin/dockbump page --port abc\n",
		"ExecStart=/usr/local/sbin/dockbump page --port 123456\n",
		"ExecStart=/usr/local/sbin/dockbump page --port 80 --evil\n",
		"ExecStart=/usr/local/sbin/dockbump page\n",
		"ExecStart=/usr/local/sbin/dockbump check\n",
	} {
		if got := keepPagePort(env, installed, want); got != want {
			t.Errorf("%q : l'unité aurait dû rester celle fournie", installed)
		}
	}
	if got := keepPagePort(env, "ExecStart=/usr/local/sbin/dockbump page --port 9000\n", want); !strings.Contains(got, "page --port 9000\n") {
		t.Error("port 9000 non gardé")
	}
}
