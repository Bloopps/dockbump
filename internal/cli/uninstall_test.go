package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/paths"
)

// uninstallRig : une installation complète, telle que l'outil la laisse après des semaines d'usage.
func uninstallRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, "")
	r.cfgDir, r.stateDir = filepath.Join(r.dir, "etc", "dockbump"), filepath.Join(r.dir, "var", "dockbump")
	r.cfg = filepath.Join(r.cfgDir, "config.toml")
	r.vars["CONFIGURATION_DIRECTORY"], r.vars["STATE_DIRECTORY"] = r.cfgDir, r.stateDir
	r.env.InstallBin = filepath.Join(r.dir, "sbin", "dockbump")
	r.env.Binary = r.env.InstallBin
	for _, f := range []string{
		"etc/dockbump/config.toml", "etc/dockbump/config.toml.bak-20261219-110330", "etc/dockbump/webhook", "etc/dockbump/webhook.format",
		"etc/dockbump/github_token", "etc/dockbump/updates.toml", "etc/dockbump/discord_webhook",
		"var/dockbump/state.json", "var/dockbump/state.json.v4.bak", "var/dockbump/config-error", "var/dockbump/page/page.json",
		"var/dockbump/docker/config.json", "var/dockbump/docker/buildx/current", "var/dockbump/plugins/traefik/copie.yml",
		"systemd/dockbump.service", "systemd/dockbump.timer", "systemd/dockbump-page.service", "systemd/dockbump.service.bak-20261218-213000",
		"systemd/dockbump.service.d/override.conf", "sbin/dockbump", "sbin/.dockbump-12.new", "sbin/dockbump.bak-20261220-101010", "sbin/dockbump.bak-20261221",
		// ce qui n'est pas à l'outil
		"systemd/autre.service", "sbin/autre", "sbin/dockbump-perso", "etc/hosts", "var/docker/volumes/donnees",
	} {
		write(t, filepath.Join(r.dir, f))
	}
	return r
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tree : tous les fichiers et dossiers vides du banc.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if l, _ := os.ReadDir(p); len(l) > 0 {
				return nil
			}
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var foreign = []string{"bin-dockbump", "etc/hosts", "sbin/autre", "sbin/dockbump-perso", "systemd/autre.service", "var/docker/volumes/donnees"}

func TestUninstallRemovesEverythingItInstalledAndNothingElse(t *testing.T) {
	r := uninstallRig(t)
	if code := r.run("uninstall", "--yes"); code != 0 {
		t.Fatalf("code %d : %s%s", code, r.out, r.errOut)
	}
	if got := tree(t, r.dir); !slices.Equal(got, foreign) {
		t.Fatalf("reste : %v", got)
	}
	want := "systemctl reset-failed dockbump.service,systemctl disable --now dockbump.timer,systemctl clean --what=state dockbump.timer," +
		"systemctl disable --now dockbump-page.service,systemctl clean --what=cache dockbump-page.service,systemctl daemon-reload"
	if got := join(r.docker.mutated); got != want {
		t.Fatalf("commandes : %s", got)
	}
	r.must("dockbump est désinstallé")
	r.must("Vos conteneurs, vos images et vos fichiers compose ne sont pas modifiés.")
	r.fresh()
	if code := r.run("uninstall"); code != 0 {
		t.Fatalf("seconde fois : code %d", code)
	}
	r.must("n'est pas installé")
	if got := tree(t, r.dir); !slices.Equal(got, foreign) {
		t.Fatalf("la seconde fois a créé quelque chose : %v", got)
	}
}

func TestUninstallAsksAndSimulates(t *testing.T) {
	r := uninstallRig(t)
	before := tree(t, r.dir)
	for _, c := range []struct {
		in   string
		args []string
	}{{"", []string{"uninstall"}}, {"n\n", []string{"uninstall"}}, {"\n", []string{"uninstall"}}, {"o\n", []string{"--dry-run", "uninstall", "--yes"}}} {
		r.fresh()
		r.env.Stdin = strings.NewReader(c.in)
		if code := r.run(c.args...); code != 0 {
			t.Fatalf("%q : code %d", c.in, code)
		}
		r.must("À supprimer")
		r.must(filepath.Join(r.stateDir, "docker"))
		r.must("ien n'a été supprimé") // « Rien… » après un refus, « Simulation : rien… » en simulation
		if got := tree(t, r.dir); !slices.Equal(got, before) || len(r.docker.mutated) != 0 {
			t.Fatalf("%q %v a modifié : %v %v", c.in, c.args, got, r.docker.mutated)
		}
	}
	r.env.Stdin = strings.NewReader("oui\n")
	r.run("uninstall")
	if got := tree(t, r.dir); !slices.Equal(got, foreign) {
		t.Fatalf("après oui : %v", got)
	}
}

// Avant la question, on sait que la commande elle-même va disparaître, si les réglages restent, et ce que systemd effacera.
func TestUninstallWarnsThatTheProgramGoesToo(t *testing.T) {
	const gone = "La commande « dockbump » n'existera plus"
	r := uninstallRig(t)
	cert := filepath.Join(r.env.CacheDir, "dockbump-page")
	write(t, filepath.Join(cert, "certificat.pem"))
	for _, c := range []struct {
		args     []string
		question string
	}{{[]string{"uninstall"}, "ses réglages et son historique ?"}, {[]string{"uninstall", "--keep-data"}, "en conservant les réglages et l'historique ?"}} {
		r.fresh()
		r.env.Stdin = strings.NewReader("n\n")
		r.run(c.args...)
		for _, s := range []string{"Programme dockbump", gone, cert, c.question} {
			r.must(s)
		}
		if out := r.out.String(); strings.Index(out, gone) > strings.Index(out, c.question) {
			t.Error("l'avertissement doit venir avant la question")
		}
	}
	r.fresh()
	r.run("uninstall", "--yes")
	r.must("  Pour le réinstaller :\n    https://github.com/Bloopps/dockbump#installation")
}

// dataOf : les réglages et l'historique du banc, sans le verrou.
func dataOf(t *testing.T, r *rig) (out []string) {
	t.Helper()
	for _, f := range tree(t, r.dir) {
		if (strings.HasPrefix(f, "etc/dockbump") || strings.HasPrefix(f, "var/dockbump")) && !strings.HasSuffix(f, "/lock") {
			out = append(out, f)
		}
	}
	return out
}

// Au terminal, la question permet de garder les réglages et l'historique. Entrée, quitter ou « Annuler » ne suppriment rien.
func TestUninstallOffersToKeepTheData(t *testing.T) {
	const all, keep, cancel = "1. Tout supprimer (réglages et historique compris)", "2. Garder les réglages et l'historique (un prochain init les reprend)", "3. Annuler"
	for _, c := range []struct {
		name, in string
		args     []string
		shown    []string
		program  bool // encore là à la fin
		data     bool
	}{
		{"tout", "1\n", nil, []string{all, keep, cancel, "(au choix)"}, false, false},
		{"garder", "2\n", nil, []string{all, keep, cancel, "Conservé : "}, false, true},
		{"annuler", "3\n", nil, []string{cancel, "Rien n'a été supprimé."}, true, true},
		{"entrée", "\n", nil, []string{"(Entrée : 3)", "Rien n'a été supprimé."}, true, true},
		{"sans réponse", "", nil, []string{"Rien n'a été supprimé."}, true, true},
		{"oui n'est pas un choix", "oui\n", nil, []string{"Réponse non valide", "Rien n'a été supprimé."}, true, true},
		{"--keep-data, entrée", "\n", []string{"--keep-data"}, []string{"1. Désinstaller", "2. Annuler", "Rien n'a été supprimé."}, true, true},
		{"--keep-data, oui", "1\n", []string{"--keep-data"}, []string{"Les réglages et l'historique sont gardés.", "Conservé : "}, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := uninstallRig(t)
			before := dataOf(t, r)
			r.env.IsTerminal = func(io.Reader) bool { return true }
			r.env.Stdin = strings.NewReader(c.in)
			if code := r.run(append([]string{"uninstall"}, c.args...)...); code != 0 {
				t.Fatalf("code %d : %s%s", code, r.out, r.errOut)
			}
			for _, s := range c.shown {
				r.must(s)
			}
			if len(c.args) > 0 {
				r.mustNot("Tout supprimer")
				r.mustNot("(au choix)")
			}
			bak := filepath.Join(filepath.Dir(r.env.InstallBin), "dockbump.bak-20261221")
			unit := filepath.Join(r.env.UnitDir, "dockbump.timer")
			if present(r.env.InstallBin) != c.program || present(bak) != c.program || present(unit) != c.program || (len(r.docker.mutated) == 0) != c.program {
				t.Fatalf("programme : %v, commandes : %v", tree(t, r.dir), r.docker.mutated)
			}
			if got := dataOf(t, r); c.data && !slices.Equal(got, before) || !c.data && len(got) != 0 {
				t.Fatalf("données : %v", got)
			}
		})
	}
	// plus rien à garder : la question ne le propose pas
	r := uninstallRig(t)
	os.RemoveAll(r.cfgDir)
	os.RemoveAll(r.stateDir)
	r.env.IsTerminal = func(io.Reader) bool { return true }
	r.env.Stdin = strings.NewReader("1\n")
	r.run("uninstall")
	r.mustNot("Garder")
	if got := tree(t, r.dir); slices.ContainsFunc(got, func(f string) bool { return strings.Contains(f, "dockbump.") }) {
		t.Fatalf("reste : %v", got)
	}
}

// Dans un cadre du terminal : la même question, et ce qui suit le choix.
func TestUninstallChoiceOnTheScreen(t *testing.T) {
	for _, c := range []struct {
		replies       []int
		program, data bool
	}{{[]int{0}, false, false}, {[]int{1}, false, true}, {[]int{2}, true, true}, {nil, true, true}} {
		r := uninstallRig(t)
		before := dataOf(t, r)
		asked, output := atTerminal(t, r, c.replies)
		if code := r.run("uninstall"); code != 0 {
			t.Fatalf("%v : code %d\n%s", c.replies, code, output())
		}
		if got := dataOf(t, r); present(r.env.InstallBin) != c.program || c.data != (len(got) > 0) || c.data && !slices.Equal(got, before) {
			t.Fatalf("%v : %v", c.replies, tree(t, r.dir))
		}
		if !slices.Equal(*asked, []string{"Désinstaller dockbump"}) {
			t.Fatalf("questions : %q", *asked)
		}
		mustHave(t, output(), "Anciennes copies du programme")
	}
}

// Une copie du programme n'est supprimée que si c'est un fichier ; un dossier ou un lien de ce nom est cité.
func TestUninstallLeavesWhatOnlyLooksLikeACopy(t *testing.T) {
	r := uninstallRig(t)
	dir, link := r.env.InstallBin+".bak-dossier", r.env.InstallBin+".bak-lien"
	write(t, filepath.Join(dir, "photo.jpg"))
	if err := os.Symlink(filepath.Join(r.dir, "etc", "hosts"), link); err != nil {
		t.Fatal(err)
	}
	if code := r.run("uninstall", "--yes"); code != 0 {
		t.Fatalf("code %d : %s", code, r.out)
	}
	if !present(filepath.Join(dir, "photo.jpg")) || !present(link) || present(r.env.InstallBin+".bak-20261221") {
		t.Fatalf("reste : %v", tree(t, r.dir))
	}
	r.must("Conservé : " + dir + ", " + link)
	r.mustNot("(au choix)") // --yes : aucune question ne suivra
}

func TestUninstallKeepData(t *testing.T) {
	r := uninstallRig(t)
	data := func() []string { return dataOf(t, r) }
	before := data()
	if code := r.run("uninstall", "--keep-data", "--yes"); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got := data(); len(got) != 14 || !slices.Equal(got, before) {
		t.Fatalf("données : %v", got)
	}
	if present(r.env.InstallBin) || present(filepath.Join(r.env.UnitDir, "dockbump.timer")) {
		t.Fatal("programme ou unité encore là")
	}
	r.must("Conservé")
}

// Réinstaller sur des réglages gardés : ils sont repris tels quels, et ce qui reste à faire (le minuteur est arrêté) est dit.
func TestInitAfterUninstallKeepData(t *testing.T) {
	r := newInitRig(t)
	r.env.InstallBin = filepath.Join(r.dir, "sbin", "dockbump")
	r.env.Binary = filepath.Join(r.dir, "bin-dockbump")
	os.MkdirAll(filepath.Dir(r.env.InstallBin), 0o755)
	const cfg = "[app]\nmode = \"auto\"\n"
	r.writeCfg(cfg)
	for _, u := range providedUnits() {
		os.Remove(filepath.Join(r.env.UnitDir, u.name))
	}
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d : %s%s", code, r.out, r.errOut)
	}
	r.must("Réglages existants conservés : " + r.cfg)
	r.must("Installation terminée")
	r.must(timerOnCmd)
	r.mustNot("Rien n'a été modifié")
	if mode, _ := schedule(r.env); mode != passRun {
		t.Fatalf("passage automatique : %q", mode)
	}
	if r.read() != cfg || len(r.detected) != 0 {
		t.Fatal("les réglages gardés ne sont ni refaits ni modifiés")
	}
	r.fresh()
	if code := r.run("init", "--yes"); code != 1 { // déjà installé : rien à reprendre
		t.Fatalf("deuxième init : code %d", code)
	}
	r.must("Rien n'a été modifié")
}

// Un fichier que l'outil n'a pas écrit n'est jamais supprimé, ni ce que vise un lien symbolique.
func TestUninstallLeavesUnknownFilesAndLinkTargets(t *testing.T) {
	r := uninstallRig(t)
	notes, own := filepath.Join(r.cfgDir, "mes-notes.txt"), filepath.Join(r.stateDir, "perso", "photo.jpg")
	conf := filepath.Join(r.env.UnitDir, "dockbump.timer.d", "LISEZMOI")
	target := filepath.Join(r.dir, "ailleurs", "precieux")
	for _, f := range []string{notes, own, conf, target} {
		write(t, f)
	}
	os.RemoveAll(filepath.Join(r.stateDir, "docker"))
	if err := os.Symlink(filepath.Dir(target), filepath.Join(r.stateDir, "docker")); err != nil {
		t.Fatal(err)
	}
	if code := r.run("uninstall", "--yes"); code != 0 {
		t.Fatalf("code %d : %s", code, r.out)
	}
	for _, f := range []string{notes, own, conf, target} {
		if !present(f) {
			t.Errorf("%s supprimé", f)
		}
	}
	r.must(notes)
	r.must(filepath.Join(r.stateDir, "perso"))
	if present(r.cfg) || present(filepath.Join(r.stateDir, "state.json")) || present(r.env.InstallBin) {
		t.Fatal("ce qui est à l'outil devait partir")
	}
}

// STATE_DIRECTORY=/var/lib : « docker » y est le dossier de Docker lui-même, avec tous les volumes.
func TestUninstallRefusesADirectoryThatIsNotItsOwn(t *testing.T) {
	for _, v := range []string{"STATE_DIRECTORY", "CONFIGURATION_DIRECTORY"} {
		r := uninstallRig(t)
		before := tree(t, r.dir)
		r.vars[v] = filepath.Join(r.dir, "var")
		if code := r.run("uninstall", "--yes"); code != 1 {
			t.Fatalf("%s : code %d", v, code)
		}
		if got := tree(t, r.dir); !slices.Equal(got, before) || len(r.docker.mutated) != 0 {
			t.Fatalf("%s : modifié malgré le refus : %v", v, got)
		}
	}
	r := uninstallRig(t)
	if code := r.run("--config", r.cfg, "uninstall", "--yes"); code != 2 || !present(r.cfg) {
		t.Fatalf("--config : code %d", code)
	}
}

func TestUninstallWaitsForARunningPassage(t *testing.T) {
	r := uninstallRig(t)
	unlock, err := lock(filepath.Join(r.stateDir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	before := tree(t, r.dir)
	if code := r.run("uninstall", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("Une vérification est en cours")
	if got := tree(t, r.dir); !slices.Equal(got, before) || len(r.docker.mutated) != 0 {
		t.Fatalf("modifié pendant un passage : %v", got)
	}
}

// failing : un systemctl dont une commande échoue.
type failing struct {
	*fakeDocker
	on string
}

func (f failing) Run(argv []string, mutating bool, d time.Duration) dockerx.Result {
	if strings.HasPrefix(strings.Join(argv, " "), f.on) {
		return dockerx.Result{RC: 1, Err: "Failed: refus"}
	}
	return f.fakeDocker.Run(argv, mutating, d)
}

func TestUninstallSystemdFailures(t *testing.T) {
	r := uninstallRig(t)
	before := tree(t, r.dir)
	r.env.NewRunner = func(bool, func(string)) dockerx.Runner {
		return failing{r.docker, "systemctl disable --now dockbump-page"}
	}
	if code := r.run("uninstall", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	got := slices.DeleteFunc(tree(t, r.dir), func(f string) bool { return f == "var/dockbump/lock" })
	if !slices.Equal(got, before) {
		t.Fatalf("la page tourne encore, rien ne devait être supprimé : %v", got)
	}
	// le nettoyage par systemd est secondaire : dit, et le reste continue
	r.fresh()
	r.env.NewRunner = func(bool, func(string)) dockerx.Runner { return failing{r.docker, "systemctl clean"} }
	if code := r.run("uninstall", "--yes"); code != 0 {
		t.Fatalf("code %d", code)
	}
	r.must("sudo systemctl clean --what=cache dockbump-page.service")
	if got := tree(t, r.dir); !slices.Equal(got, foreign) {
		t.Fatalf("reste : %v", got)
	}
}

func TestUninstallKeepsTheProgramWhenSomethingResists(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignore les droits des dossiers")
	}
	r := uninstallRig(t)
	stuck := filepath.Join(r.stateDir, "plugins", "traefik")
	os.Chmod(stuck, 0o500)
	t.Cleanup(func() { os.Chmod(stuck, 0o700) })
	if code := r.run("uninstall", "--yes"); code != 1 {
		t.Fatalf("code %d : %s", code, r.out)
	}
	if !present(r.env.InstallBin) {
		t.Fatal("sans le programme, la commande ne peut pas être relancée")
	}
	r.mustNot("est désinstallé")
	os.Chmod(stuck, 0o700)
	if code := r.run("uninstall", "--yes"); code != 0 {
		t.Fatalf("relancée : code %d : %s", code, r.out)
	}
	if got := tree(t, r.dir); !slices.Equal(got, foreign) {
		t.Fatalf("reste : %v", got)
	}
}

func TestUninstallNeedsRootAndSaysHow(t *testing.T) {
	r := uninstallRig(t)
	r.env.Euid = func() int { return 1000 }
	if code := r.run("uninstall", "--keep-data"); code != 1 || !strings.Contains(r.errOut.String(), "sudo dockbump uninstall --keep-data\n") {
		t.Fatalf("code %d : %s", code, r.errOut)
	}
}

// Tout fichier que l'outil range dans ses dossiers est reconnu : un nouveau chemin de paths.Paths oublié ici casse ce test.
func TestUninstallKnowsEveryPathOfTheTool(t *testing.T) {
	p := paths.Detect(func(string) string { return "" }, "")
	for _, f := range []string{p.Config, p.State, p.Lock, p.Webhook, p.OldWebhook, p.WebhookFmt, p.GithubToken, p.DockerConfig, errorMark(p)} {
		known := configFiles
		if filepath.Dir(f) == p.StateDir {
			known = append(slices.Clone(stateFiles), stateDirs...)
		}
		if !matchAny(known, filepath.Base(f)) {
			t.Errorf("%s resterait après uninstall", f)
		}
	}
	if filepath.Base(p.ConfigDir) != ownDir || filepath.Base(p.StateDir) != ownDir {
		t.Error("ownDir ne correspond plus aux dossiers de l'outil")
	}
	if _, _, err := ownFiles(filepath.Join(t.TempDir(), "absent"), configFiles, nil); errors.Is(err, os.ErrNotExist) {
		t.Error("un dossier absent n'est pas une erreur")
	}
}

// La liste de ce qui part et la question juste en dessous sont dans des cadres de même largeur.
func TestUninstallFramesHaveTheSameWidth(t *testing.T) {
	for _, w := range []int{60, 80, 140} {
		p := ttyPalette(w)
		var list []string
		(&uninstallPlan{binary: []string{"/usr/local/sbin/dockbump"}}).show(p, true, func(s string) { list = append(list, s) })
		question := (&choice{title: "Désinstaller dockbump", opts: []reply{{label: "Annuler"}}}).lines(p, w)
		if a, b := visible(list[0]), visible(question[1]); a != b || a < 40 {
			t.Errorf("%d colonnes : %d puis %d\n%s\n%s", w, a, b, list[0], question[1])
		}
	}
}
