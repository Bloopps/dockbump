package cli

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/deploy"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/selfupdate"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// updateRig : dockbump v0.2.0 installé, v0.2.1 téléchargeable.
func updateRig(t *testing.T, cfg string) *rig {
	r := newRig(t, cfg)
	r.env.InstallBin = filepath.Join(r.dir, "sbin", "dockbump")
	write(t, r.env.InstallBin)
	write(t, filepath.Join(r.env.UnitDir, pageUnit))
	bin := append([]byte("\x7fELF\x02\x01"), make([]byte, 58)...)
	bin[18] = 0x3e
	base := "https://dl.test/o/r/releases/download/v0.2.1/"
	files := map[string]string{base + "dockbump-linux-amd64": string(bin), base + "SHA256SUMS": fmt.Sprintf("%x  dockbump-linux-amd64\n", sha256.Sum256(bin)),
		"https://api.test/repos/o/r/releases/latest": `{"tag_name":"v0.2.1"}`}
	target := r.env.InstallBin
	r.env.UpdateDeps = func() selfupdate.Deps {
		return selfupdate.Deps{Repo: "o/r", APIBase: "https://api.test", DownloadBase: "https://dl.test", GOOS: "linux", GOARCH: "amd64", Current: "v0.2.0",
			Target: target, Fetch: func(url string, _ int64) ([]byte, error) { return []byte(files[url]), nil }}
	}
	return r
}

func TestRunGivesTheToolItsOwnChoices(t *testing.T) {
	for _, c := range []struct {
		cfg, mode string
		delay     int64
	}{{"[app]\n", "notify", 3 * 86400}, {"maj_dockbump = \"auto\"\ndelai = \"1d\"\nfenetre = \"02:00-05:00\"\n[app]\ndelai = \"9d\"\n", "auto", 86400},
		{"maj_dockbump = \"manual\"\n[app]\n", "manual", 3 * 86400}} {
		r := updateRig(t, c.cfg)
		_, deps := r.record()
		if code := r.run("run"); code != 0 {
			t.Fatalf("code %d : %s", code, r.errOut)
		}
		tool := deps.Tool
		if tool == nil || tool.Mode != c.mode || tool.Cooldown != c.delay || tool.Current != "v0.2.0" || tool.Arch != "amd64" {
			t.Fatalf("%q : %+v", c.cfg, tool)
		}
		if want := (textutil.Window{Set: true, Start: 120, End: 300}); c.mode == "auto" && tool.Window != want {
			t.Errorf("plage horaire : %+v", tool.Window)
		}
		if tool.Install == nil {
			t.Fatal("le programme installé doit pouvoir se mettre à jour")
		}
	}
	r := updateRig(t, "maj_dockbump = \"auto\"\n[app]\n")
	r.env.InstallBin = filepath.Join(r.dir, "ailleurs", "dockbump")
	_, deps := r.record()
	r.run("run")
	if deps.Tool.Install != nil {
		t.Error("un binaire lancé d'ailleurs ne se remplace pas tout seul")
	}
}

func TestToolChoiceIsChecked(t *testing.T) {
	for _, cfg := range []string{"maj_dockbump = \"oui\"\n[app]\n", "maj_dockbump = true\n[app]\n", "[app]\nmaj_dockbump = \"auto\"\n"} {
		r := updateRig(t, cfg)
		if code := r.run("run"); code != 2 || !strings.Contains(r.errOut.String()+r.out.String(), "maj_dockbump") {
			t.Errorf("%q : code %d, %s%s", cfg, code, r.out, r.errOut)
		}
	}
}

// La page tourne avec l'ancien programme en mémoire : elle est relancée, à la main comme en automatique.
func TestUpdateRestartsThePage(t *testing.T) {
	const restart = "systemctl try-restart dockbump-page.service"
	r := updateRig(t, "[app]\n")
	if code := r.run("update", "--check"); code != 0 || len(r.docker.mutated) != 0 {
		t.Fatalf("--check : code %d, %v", code, r.docker.mutated)
	}
	if code := r.run("update"); code != 0 || !slices.Contains(r.docker.mutated, restart) {
		t.Fatalf("code %d, %v : %s", code, r.docker.mutated, r.errOut)
	}
	r = updateRig(t, "[app]\n")
	_, deps := r.record()
	r.run("run")
	if err := deps.Tool.Install("v0.2.1"); err != nil || !slices.Contains(r.docker.mutated, restart) {
		t.Fatalf("err %v, %v", err, r.docker.mutated)
	}
	if b, _ := os.ReadFile(r.env.InstallBin); !strings.HasPrefix(string(b), "\x7fELF") {
		t.Fatal("programme non remplacé")
	}
}

func TestDownloadedBinaryMustAnswerItsVersion(t *testing.T) {
	r := newRig(t, "[app]\n")
	for out, ok := range map[string]bool{"dockbump v0.2.1 linux/amd64 go1.27.5\n": true, "dockbump v0.2.10 linux/amd64\n": false, "autre v0.2.1\n": false, "": false} {
		r.docker.reply["/x/new version"] = dockerx.Result{Out: out}
		if err := r.env.runsAs("/x/new", "v0.2.1"); (err == nil) != ok {
			t.Errorf("%q : %v", out, err)
		}
	}
	r.docker.reply["/x/new version"] = dockerx.Result{RC: 1, Out: "dockbump v0.2.1 x\n"}
	if r.env.runsAs("/x/new", "v0.2.1") == nil {
		t.Error("un binaire qui échoue est accepté")
	}
	if DefaultEnv("x").UpdateDeps().Check == nil {
		t.Error("en vrai, le binaire téléchargé doit être essayé")
	}
}

// Seul le passage automatique peut écrire à côté du programme ; la page n'a aucun droit de plus.
func TestOnlyThePassMayReplaceTheProgram(t *testing.T) {
	if !strings.Contains(deploy.Service, "\nReadWritePaths=/usr/local/sbin\n") || strings.Contains(deploy.PageService, "ReadWritePaths") {
		t.Error("droits d'écriture des unités")
	}
	env := &Env{InstallBin: "/opt/x/dockbump"}
	if u := renderUnit(env, deploy.Service); !strings.Contains(u, "\nReadWritePaths=/opt/x\n") {
		t.Error("le dossier du programme de cette installation doit être ouvert")
	}
}

func TestMenuWarnsBeforeTheToolUpdatesItself(t *testing.T) {
	m, err := newMenu("[app]\n", defaultWorld(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m.set(target{}, settingOf(keyTool), []string{"auto"})
	if s := strings.Join(m.summary(palette{}), "\n"); !strings.Contains(s, "S'installeront désormais seuls") || !strings.Contains(s, "dockbump lui-même") {
		t.Fatalf("résumé :\n%s", s)
	}
	text, err := m.apply("[app]\n")
	if err != nil || !strings.Contains(text, "maj_dockbump = \"auto\"\n") || strings.Index(text, "maj_dockbump") > strings.Index(text, "[app]") {
		t.Fatalf("%v\n%s", err, text)
	}
}
