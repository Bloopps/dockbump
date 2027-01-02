package cli

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/deploy"
	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/selfupdate"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/updater"
)

// fakeDocker répond aux commandes par leur ligne exacte (réussite vide sinon) et note celles qui modifient.
type fakeDocker struct {
	t       *testing.T
	reply   map[string]dockerx.Result
	seen    []string
	mutated []string
}

func newFakeDocker(t *testing.T) *fakeDocker {
	return &fakeDocker{t: t, reply: map[string]dockerx.Result{
		"docker version --format {{.Server.Version}}": {Out: "27.0.1\n"},
		"docker compose version --short":              {Out: "2.29.0\n"},
		"docker buildx version":                       {Out: "github.com/docker/buildx v0.16\n"},
		"systemctl is-enabled dockbump.timer":         {RC: 1},
		"systemctl is-active dockbump.timer":          {RC: 3},
		"systemctl is-active dockbump-page.service":   {RC: 3},
	}}
}

func (f *fakeDocker) Run(argv []string, mutating bool, _ time.Duration) dockerx.Result {
	line := strings.Join(argv, " ")
	f.seen = append(f.seen, line)
	if mutating {
		if argv[0] != "systemctl" {
			f.t.Fatalf("la ligne de commande ne modifie rien côté docker : %s", line)
		}
		f.mutated = append(f.mutated, line)
		if r, ok := f.reply[line]; ok {
			return r
		}
		if line == "systemctl enable --now dockbump.timer" {
			f.reply["systemctl is-enabled dockbump.timer"], f.reply["systemctl is-active dockbump.timer"] = dockerx.Result{Out: "enabled\n"}, dockerx.Result{Out: "active\n"}
		}
		return dockerx.Result{}
	}
	return f.reply[line]
}
func (f *fakeDocker) RunBytes([]string, time.Duration) (int, []byte, string) {
	f.t.Fatal("RunBytes")
	return 0, nil, ""
}
func (f *fakeDocker) DryRun() bool { return false }

// rig : dossiers de l'outil dans un dossier temporaire (comme systemd les donne), piles détectées simulées.
type rig struct {
	t                     *testing.T
	dir, cfgDir, stateDir string
	cfg                   string // fichier de choix
	out, errOut           *strings.Builder
	env                   *Env
	world                 []*stacks.Stack
	detected              []map[string]bool // filtre de chaque détection (nil : toutes les piles)
	traefik               map[string]stacks.TraefikInfo
	docker                *fakeDocker
	vars                  map[string]string
	private               map[string]string // registre fictif : image -> « compte:jeton » qui la lit ; absente : publique ; "" : introuvable
	silent                map[string]bool   // image dont le registre ne répond pas
	steps                 []string          // plays : les écrans montrés, avec leur numéro
}

type fakeRegistry func(image string) (bool, error)

func (f fakeRegistry) Available(image string) (bool, error) { return f(image) }

// registry : comme un vrai registre, des identifiants refusés cachent aussi les images publiques.
func (r *rig) registry(creds func(string) (string, string)) imageFinder {
	return fakeRegistry(func(image string) (bool, error) {
		if r.silent[image] {
			return false, errors.New("registre injoignable")
		}
		user, pass := creds(hostOf(image))
		if user+pass != "" && !slices.Contains(slices.Collect(maps.Values(r.private)), user+":"+pass) {
			return false, nil
		}
		owner, private := r.private[image]
		return !private || owner != "" && owner == user+":"+pass, nil
	})
}

func stackSvc(stack, name, image string) *stacks.Service {
	return &stacks.Service{Stack: stack, Name: name, Image: image,
		Location:   stacks.Location{WorkDir: "/srv/" + stack, Files: []string{"/srv/" + stack + "/compose.yml"}},
		Containers: []stacks.Container{{ID: stack + "-" + name + "-id", Name: stack + "-" + name + "-1"}}}
}

// defaultWorld : « app » (web, base écartée d'office), « edge » (Traefik), « other » (non suivie au départ).
func defaultWorld() []*stacks.Stack {
	db := stackSvc("app", "db", "postgres")
	db.Excluded = "base de données sans version précise : avec le tag « latest »"
	return []*stacks.Stack{
		{Name: "app", Services: []*stacks.Service{db, stackSvc("app", "web", "ghcr.io/acme/app:1")}},
		{Name: "edge", Services: []*stacks.Service{stackSvc("edge", "traefik", "traefik:v3.6")}},
		{Name: "other", Services: []*stacks.Service{stackSvc("other", "x", "nginx:1")}},
	}
}

func newRig(t *testing.T, cfgText string) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t, dir: dir, cfgDir: filepath.Join(dir, "etc"), stateDir: filepath.Join(dir, "var"),
		out: &strings.Builder{}, errOut: &strings.Builder{}, world: defaultWorld(), traefik: map[string]stacks.TraefikInfo{}, docker: newFakeDocker(t)}
	r.cfg = filepath.Join(r.cfgDir, "config.toml")
	for _, d := range []string{r.cfgDir, r.stateDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if cfgText != "" {
		r.writeCfg(cfgText)
	}
	r.vars = map[string]string{"CONFIGURATION_DIRECTORY": r.cfgDir, "STATE_DIRECTORY": r.stateDir}
	r.env = &Env{Stdin: strings.NewReader(""), Stdout: r.out, Stderr: r.errOut, Version: "test",
		Getenv:       func(k string) string { return r.vars[k] },
		NewRunner:    func(bool, func(string)) dockerx.Runner { return r.docker },
		RegistryTool: func(dockerx.Runner) string { return "buildx" },
		Probe:        func(string) int { return 404 },
		Registry:     r.registry,
		HomeDir:      func(account string) string { return filepath.Join(dir, "home", account) },
		Detect: func(_ dockerx.Runner, only map[string]bool) ([]*stacks.Stack, error) {
			r.detected = append(r.detected, only)
			var out []*stacks.Stack
			for _, s := range r.world {
				if only == nil || only[s.Name] {
					out = append(out, s)
				}
			}
			return out, nil
		},
		Traefik:  func(_ dockerx.Runner, id string) stacks.TraefikInfo { return r.traefik[id] },
		UnitDir:  filepath.Join(dir, "systemd"),
		CacheDir: filepath.Join(dir, "cache"),
		Euid:     func() int { return 0 },
		Dial:     func(string) error { return nil },
		PageIP:   func() (net.IP, error) { return net.IPv4(192, 0, 2, 7), nil },
		Pause:    func(time.Duration) {},
		Now:      func() time.Time { return time.Date(2026, 10, 19, 15, 4, 5, 0, time.Local) },
		GHGet: func(string, string, string) (int, any, string) {
			r.t.Fatal("aucun appel GitHub attendu")
			return 0, nil, ""
		},
		Edit:       func(string) error { r.t.Fatal("aucun éditeur attendu"); return nil },
		Binary:     filepath.Join(dir, "bin-dockbump"),
		InstallBin: filepath.Join(dir, "bin-dockbump"),
	}
	if err := os.WriteFile(r.env.Binary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) writeCfg(text string) {
	r.t.Helper()
	if err := os.WriteFile(r.cfg, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) read() string {
	r.t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

// run lance la commande (la configuration du banc n'appartient pas à root : --allow-untrusted-config).
func (r *rig) run(args ...string) int {
	r.t.Helper()
	return Main(append([]string{"--allow-untrusted-config"}, args...), r.env)
}

func (r *rig) fresh() { r.out.Reset(); r.errOut.Reset() }

func (r *rig) must(want string) {
	r.t.Helper()
	if !strings.Contains(r.out.String(), want) {
		r.t.Fatalf("%q absent de la sortie :\n%s%s", want, r.out, r.errOut)
	}
}

func (r *rig) mustNot(unwanted string) {
	r.t.Helper()
	if strings.Contains(r.out.String()+r.errOut.String(), unwanted) {
		r.t.Fatalf("%q ne doit pas apparaître :\n%s%s", unwanted, r.out, r.errOut)
	}
}

func (r *rig) state() *state.State {
	r.t.Helper()
	st, err := state.Load(filepath.Join(r.stateDir, "state.json"))
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

func join(l []string) string { return strings.Join(l, ",") }

type call struct {
	kind  string
	apply bool
	yes   bool
	on    bool
	names []string
	note  bool
}

type recorder struct{ calls *[]call }

func (e recorder) Cycle(apply bool, names []string, notify bool) (int, error) {
	*e.calls = append(*e.calls, call{kind: "cycle", apply: apply, names: names, note: notify})
	return 0, nil
}
func (e recorder) NowCmd(names []string, yes bool) (int, error) {
	*e.calls = append(*e.calls, call{kind: "now", names: names, yes: yes})
	return 0, nil
}
func (e recorder) View() *updater.View { return nil }

func (e recorder) RevertCmd(names []string, ask func(string) bool) (int, error) {
	*e.calls = append(*e.calls, call{kind: "revert", names: names, yes: ask == nil})
	return 0, nil
}

func (e recorder) RevertPluginCmd(service, plugin string, ask func(string) bool) (int, error) {
	*e.calls = append(*e.calls, call{kind: "revert-plugin", names: []string{service, plugin}, yes: ask == nil})
	return 0, nil
}

func (e recorder) IgnoreIssue(ref string, on bool) (int, error) {
	*e.calls = append(*e.calls, call{kind: "ignore-issue", names: []string{ref}, on: on})
	return 0, nil
}

func (e recorder) Hold(names []string, on bool) (int, error) {
	*e.calls = append(*e.calls, call{kind: "hold", names: names, on: on})
	return 0, nil
}

// record remplace le cœur par un enregistreur ; deps reçoit ce que la ligne de commande lui a donné.
func (r *rig) record() (*[]call, *updater.Deps) {
	var calls []call
	deps := &updater.Deps{}
	r.env.NewEngine = func(d updater.Deps) Engine {
		*deps = d
		return recorder{&calls}
	}
	return &calls, deps
}

func cfgNames(c *config.Config) []string {
	var out []string
	for _, s := range c.Services {
		out = append(out, s.Name)
	}
	return out
}

func TestCommandsPassTheirNamesAndOptionsToTheEngine(t *testing.T) {
	r := newRig(t, "[app]\n")
	calls, _ := r.record()
	for _, c := range []struct {
		args []string
		want call
	}{
		{[]string{"run", "app/web"}, call{kind: "cycle", apply: true, names: []string{"app/web"}}},
		{[]string{"run"}, call{kind: "cycle", apply: true, names: []string{}}},
		{[]string{"check", "app", "app/web", "--notify"}, call{kind: "cycle", names: []string{"app", "app/web"}, note: true}},
		{[]string{"check"}, call{kind: "cycle", names: []string{}}},
		{[]string{"now", "app", "--yes"}, call{kind: "now", names: []string{"app"}, yes: true}},
		{[]string{"now", "app"}, call{kind: "now", names: []string{"app"}}},
		{[]string{"revert", "app/web", "--yes"}, call{kind: "revert", names: []string{"app/web"}, yes: true}},
		{[]string{"revert", "app/web"}, call{kind: "revert", names: []string{"app/web"}}},
		{[]string{"hold", "app", "app/web"}, call{kind: "hold", names: []string{"app", "app/web"}, on: true}},
		{[]string{"unhold", "app"}, call{kind: "hold", names: []string{"app"}}},
		{[]string{"revert", "edge/traefik", "--plugin", "bouncer"}, call{kind: "revert-plugin", names: []string{"edge/traefik", "bouncer"}}},
		{[]string{"revert", "--plugin=bouncer", "edge/traefik", "--yes"}, call{kind: "revert-plugin", names: []string{"edge/traefik", "bouncer"}, yes: true}},
		{[]string{"ignore-issue", "owner/repo#444"}, call{kind: "ignore-issue", names: []string{"owner/repo#444"}, on: true}},
		{[]string{"unignore-issue", "owner/repo#444"}, call{kind: "ignore-issue", names: []string{"owner/repo#444"}}},
	} {
		*calls = nil
		if rc := r.run(c.args...); rc != 0 {
			t.Fatalf("%v : code %d (%s)", c.args, rc, r.out.String()+r.errOut.String())
		}
		if len(*calls) != 1 || !reflect.DeepEqual((*calls)[0], c.want) {
			t.Errorf("%v : appel %+v, attendu %+v", c.args, *calls, c.want)
		}
	}
}

func TestPluginCommandsRefuseAmbiguousArguments(t *testing.T) {
	r := newRig(t, "[app]\n")
	calls, _ := r.record()
	for _, args := range [][]string{
		{"revert", "a/b", "c/d", "--plugin", "x"},
		{"revert", "a/b", "--plugin", "x", "--plugin", "y"},
		{"revert", "a/b", "--plugin"},
		{"ignore-issue"},
		{"ignore-issue", "a/b#1", "c/d#2"},
		{"unignore-issue"},
	} {
		*calls = nil
		if rc := r.run(args...); rc != 2 || len(*calls) != 0 {
			t.Errorf("%v : code %d, appels %+v", args, rc, *calls)
		}
	}
}

// Le cœur reçoit les services détectés des piles suivies (et seulement elles), les chemins trouvés, les écartés et
// l'emplacement de chaque pile.
func TestTheEngineGetsWhatWasDetected(t *testing.T) {
	r := newRig(t, "delai = \"2d\"\n[app]\nmode = \"auto\"\n[edge]\n")
	r.traefik["edge-traefik-id"] = stacks.TraefikInfo{ConfigFile: "/srv/edge/traefik.yml"}
	_, deps := r.record()
	if rc := r.run("check"); rc != 0 {
		t.Fatalf("code %d : %s", rc, r.out)
	}
	if len(r.detected) != 1 || !reflect.DeepEqual(r.detected[0], map[string]bool{"app": true, "edge": true}) {
		t.Fatalf("détection : %v (seulement les piles du fichier)", r.detected)
	}
	if got := join(cfgNames(deps.Cfg)); got != "app/web,edge/traefik" {
		t.Fatalf("services : %s", got)
	}
	web := deps.Cfg.Services[0]
	if web.Mode != "auto" || web.Cooldown != 2*86400 || web.Project != "app" || web.ComposeDir != "/srv/app" {
		t.Fatalf("web : %+v", web)
	}
	if deps.Cfg.Services[1].TraefikConfig != "/srv/edge/traefik.yml" {
		t.Fatal("configuration Traefik détectée non transmise")
	}
	s := deps.Cfg.Settings
	if s.StateFile != filepath.Join(r.stateDir, "state.json") || s.LockFile != filepath.Join(r.stateDir, "lock") ||
		s.NotifyURLFile != filepath.Join(r.cfgDir, "webhook") || s.RegistryTool != "buildx" || s.GithubTokenFile != "" {
		t.Fatalf("réglages : %+v", s)
	}
	if len(deps.Skipped) != 1 || deps.Skipped[0].Name != "app/db" {
		t.Fatalf("écartés : %+v", deps.Skipped)
	}
	if got := deps.Stacks["app"]; got == nil || join(got.Services) != "web" || got.WorkDir != "/srv/app" {
		t.Fatalf("piles : %+v", deps.Stacks)
	}
	if deps.State == nil || deps.Notifier == nil || deps.Run != r.docker {
		t.Fatal("dépendances incomplètes")
	}
}

// Une application introuvable ou une table de service absent devient un service en erreur : le cœur le signale
// (jamais en silence), avec le dernier emplacement connu.
func TestProblemsReachTheEngineAsServicesInError(t *testing.T) {
	r := newRig(t, "[app]\n[app.nope]\nmode = \"manual\"\n[gone]\n")
	st := r.state()
	st.Stacks = map[string]*state.Stack{"gone": {WorkDir: "/srv/gone", Files: []string{"/srv/gone/compose.yml"}, Services: []string{"x"}}}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	_, deps := r.record()
	if rc := r.run("check"); rc != 0 {
		t.Fatalf("code %d : %s", rc, r.out)
	}
	byName := map[string]*config.Service{}
	for _, s := range deps.Cfg.Services {
		byName[s.Name] = s
	}
	gone, nope := byName["gone"], byName["app/nope"]
	if gone == nil || !strings.Contains(gone.Problem, "application introuvable") ||
		!strings.Contains(gone.Problem, "dernier dossier connu : /srv/gone") || !strings.Contains(gone.Problem, "docker compose -p gone") {
		t.Fatalf("pile introuvable : %+v", gone)
	}
	if nope == nil || !strings.Contains(nope.Problem, "pas de service nope") || nope.Stack != "app" {
		t.Fatalf("table de service absent : %+v", nope)
	}
	if byName["app/web"] == nil || byName["app/web"].Problem != "" {
		t.Fatal("le reste de la pile est suivi")
	}
	if _, ok := deps.Stacks["gone"]; !ok {
		t.Fatal("une pile introuvable reste connue (elle n'est pas oubliée)")
	}
}

func TestNotifyTestCommand(t *testing.T) {
	r := newRig(t, "[app]\n")
	if rc := r.run("notify-test"); rc != 1 {
		t.Errorf("code %d, attendu 1", rc)
	}
	r.must("Les notifications ne sont pas configurées")
}

func TestNotifyTestSendsAMessageAndNeverPrintsTheURL(t *testing.T) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var m map[string]any
		b, _ := io.ReadAll(req.Body)
		json.Unmarshal(b, &m)
		got = append(got, m)
		w.WriteHeader(204)
	}))
	defer srv.Close()
	r := newRig(t, "[app]\n")
	os.WriteFile(filepath.Join(r.cfgDir, "webhook"), []byte(srv.URL+"/hook/SECRET-TOKEN\n"), 0o600)
	os.WriteFile(filepath.Join(r.cfgDir, "webhook.format"), []byte("json\n"), 0o600)
	if rc := r.run("notify-test"); rc != 0 {
		t.Fatalf("code %d : %s", rc, r.out.String())
	}
	if len(got) != 1 || got[0]["title"] != "dockbump : test" {
		t.Errorf("message reçu : %v", got)
	}
	r.mustNot("SECRET-TOKEN")
}

func TestBadConfigExitCode2(t *testing.T) {
	for text, want := range map[string]string{
		"[app]\nmode = \"turbo\"\n":               "mode",
		"[settings]\n[[service]]\nname = \"a\"\n": "ancien format",
		"[App]\n":                       "App",
		"[app]\n[app.web]\n[app.web]\n": "",
		"delai = \"3d\"\n[app]\ndelai = \"demain\"\n": "delai",
	} {
		r := newRig(t, text)
		if rc := r.run("validate"); rc != 2 {
			t.Errorf("%q : code %d, attendu 2\n%s", text, rc, r.out)
		}
		r.must("✗ Fichier de réglages non valide : ")
		r.must(want)
	}
	r := newRig(t, "")
	if rc := r.run("check"); rc != 2 {
		t.Fatalf("fichier absent : code %d", rc)
	}
	r.must("dockbump init")
}

func TestLockPreventsConcurrentRuns(t *testing.T) {
	r := newRig(t, "[app]\n")
	held, err := os.OpenFile(filepath.Join(r.stateDir, "lock"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	calls, _ := r.record()
	waits := 0
	r.env.Pause = func(time.Duration) { waits++ }
	if rc := r.run("run"); rc != 0 || waits != 0 { // le minuteur n'attend pas : l'heure suivante vient
		t.Errorf("code %d, attendu 0 ; %d attentes", rc, waits)
	}
	r.must("Une vérification est en cours")
	// check attend : il part dès que le verrou est rendu, et renonce s'il ne l'est jamais
	r.fresh()
	if rc := r.run("check"); rc != 0 || len(*calls) != 0 || waits != busyTries {
		t.Errorf("verrou jamais rendu : code %d, appels %v, %d attentes", rc, *calls, waits)
	}
	r.must("Une vérification est déjà en cours")
	r.must("rien n'a été modifié")
	r.fresh()
	waits = 0
	r.env.Pause = func(time.Duration) {
		if waits++; waits == 3 {
			_ = syscall.Flock(int(held.Fd()), syscall.LOCK_UN)
		}
	}
	if rc := r.run("check"); rc != 0 || len(*calls) != 1 || waits != 3 {
		t.Errorf("verrou rendu : code %d, appels %v, %d attentes", rc, *calls, waits)
	}
	r.mustNot("rien n'a été modifié")
	*calls = nil
	relock := func() {
		if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
	}
	// les réglages sont relus après l'attente : ceux d'avant ne valent plus
	relock()
	r.fresh()
	r.env.Pause = func(time.Duration) {
		r.writeCfg("delai = \"n'importe quoi\"\n[app]\n")
		_ = syscall.Flock(int(held.Fd()), syscall.LOCK_UN)
	}
	if rc := r.run("check"); rc == 0 || len(*calls) != 0 {
		t.Errorf("réglages devenus invalides pendant l'attente : code %d, appels %v", rc, *calls)
	}
	r.writeCfg("[app]\n")
	relock() // rendu malgré l'erreur
	if len(*calls) != 0 {
		t.Errorf("le cœur ne doit pas tourner quand le verrou est pris : %+v", *calls)
	}
	// validate et list sont en lecture seule : pas de verrou
	r.fresh()
	r.run("validate")
	r.run("list")
	r.mustNot("Une vérification est en cours")
	held.Close()
	if rc := r.run("run"); rc != 0 || len(*calls) != 1 {
		t.Errorf("après libération : code %d, appels %v", rc, *calls)
	}
}

func TestUntrustedConfigRefusedAsRoot(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.env.CheckTrusted = func(path string) error { return config.CheckTrusted(path, 0, 1000, 0o644) }
	for _, cmd := range []string{"validate", "check", "list", "add", "delete"} {
		r.fresh()
		args := []string{cmd}
		if cmd == "add" || cmd == "delete" {
			args = append(args, "app")
		}
		if rc := Main(args, r.env); rc != 2 {
			t.Errorf("%s : code %d, attendu 2", cmd, rc)
		}
		r.must("modifiable par d'autres comptes que root")
	}
	r.fresh()
	if rc := r.run("validate"); rc == 2 {
		t.Errorf("--allow-untrusted-config doit sauter la vérification : %s", r.out.String())
	}
}

func TestStateErrorExitsWith1(t *testing.T) {
	r := newRig(t, "[app]\n")
	os.WriteFile(filepath.Join(r.stateDir, "state.json"), []byte("{pas du json"), 0o600)
	if rc := r.run("check"); rc != 1 {
		t.Errorf("code %d, attendu 1", rc)
	}
	r.must("✗ L'historique de dockbump est illisible")
}

func TestUnknownNameExitsWith1(t *testing.T) {
	r := newRig(t, "[app]\n")
	if rc := r.run("hold", "inconnu"); rc != 1 {
		t.Errorf("code %d, attendu 1", rc)
	}
	r.must("inconnu")
	// une pile et un service suivis sont des noms valides pour le vrai cœur
	r.fresh()
	if rc := r.run("hold", "app", "app/web"); rc != 0 {
		t.Fatalf("code %d : %s", rc, r.out)
	}
	if st := r.state(); !st.HasHold("app") || !st.HasHold("app/web") {
		t.Fatalf("pauses : %v", st.Holds)
	}
}

// ── set-webhook ──

type neverRead struct{ t *testing.T }

func (n neverRead) Read([]byte) (int, error) {
	n.t.Error("l'entrée standard ne doit pas être lue en mode interactif")
	return 0, io.EOF
}

func hookServer(t *testing.T) (string, *[]string) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		paths = append(paths, req.URL.Path)
		w.WriteHeader(204)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/hook/SECRET-TOKEN", &paths
}

func TestSetWebhookHiddenInputDetectedFormatAndTestMessage(t *testing.T) {
	r := newRig(t, "")
	url, hits := hookServer(t)
	r.env.Stdin = neverRead{t}
	r.env.IsTerminal = func(io.Reader) bool { return true }
	prompt := ""
	r.env.ReadHidden = func(p string) (string, error) { prompt = p; return url, nil }
	if rc := r.run("set-webhook"); rc != 0 {
		t.Fatalf("code %d : %s", rc, r.out.String())
	}
	if !strings.Contains(prompt, "masquée") {
		t.Errorf("invite %q sans « masquée »", prompt)
	}
	got, _ := os.ReadFile(filepath.Join(r.cfgDir, "webhook"))
	format, _ := os.ReadFile(filepath.Join(r.cfgDir, "webhook.format"))
	if string(got) != url+"\n" || strings.TrimSpace(string(format)) != "json" {
		t.Errorf("fichiers : %q %q", got, format)
	}
	if len(*hits) != 1 || (*hits)[0] != "/hook/SECRET-TOKEN" {
		t.Fatalf("message de test : %v", *hits)
	}
	r.must("✓ Message de test envoyé.")
	r.mustNot("SECRET-TOKEN")
}

func TestSetWebhookReadsOnlyTheFirstLineOfStdin(t *testing.T) {
	r := newRig(t, "")
	url, _ := hookServer(t)
	r.env.Stdin = strings.NewReader(url + "\nautre chose\n")
	if rc := r.run("set-webhook"); rc != 0 {
		t.Fatalf("code %d : %s", rc, r.out.String())
	}
	target := filepath.Join(r.cfgDir, "webhook")
	got, _ := os.ReadFile(target)
	if string(got) != url+"\n" {
		t.Errorf("fichier : %q", got)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o600 {
		t.Errorf("droits %o", info.Mode().Perm())
	}
}

func TestSetWebhookSaysWhenTheTestMessageFails(t *testing.T) {
	r := newRig(t, "")
	r.env.Stdin = strings.NewReader("http://127.0.0.1:1/hook/SECRET-TOKEN\n")
	if rc := r.run("set-webhook"); rc != 1 {
		t.Fatalf("code %d : %s", rc, r.out.String())
	}
	r.must("L'adresse reste enregistrée")
	r.mustNot("SECRET-TOKEN")
}

func TestTheURLIsNeverACommandLineArgument(t *testing.T) {
	r := newRig(t, "")
	if rc := r.run("set-webhook", "https://example.test/hook/SECRET-TOKEN"); rc != 2 {
		t.Errorf("code %d, attendu 2", rc)
	}
	if _, err := os.Stat(filepath.Join(r.cfgDir, "webhook")); err == nil {
		t.Error("rien ne doit être écrit")
	}
	r.mustNot("SECRET-TOKEN")
}

// ── ligne de commande ──

func TestUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"sans commande":                        {},
		"commande inconnue":                    {"explose"},
		"ancienne commande status":             {"status"},
		"option globale après la commande":     {"check", "--dry-run"},
		"option inconnue":                      {"--nope", "check"},
		"now sans nom":                         {"now", "--yes"},
		"hold sans nom":                        {"hold"},
		"argument en trop":                     {"validate", "x"},
		"--config sans valeur":                 {"--config"},
		"option de sous-commande inconnue":     {"run", "--notify"},
		"valeur donnée à une option booléenne": {"--dry-run=1", "check"},
		"add sans pile":                        {"add"},
		"add mode inconnu":                     {"add", "app", "--mode", "turbo"},
		"add nom invalide":                     {"add", "App"},
		"delete sans pile":                     {"delete"},
		"list avec un nom":                     {"list", "app"},
		"init mode inconnu":                    {"init", "--mode=turbo"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, "[app]\n")
			if rc := Main(args, r.env); rc != 2 {
				t.Errorf("code %d, attendu 2", rc)
			}
			if !strings.Contains(r.errOut.String(), "dockbump") {
				t.Errorf("message d'usage absent : %q", r.errOut.String())
			}
		})
	}
}

func TestOptionPrefixesAndEqualsForm(t *testing.T) {
	r := newRig(t, "")
	other := filepath.Join(r.dir, "autre.toml")
	os.WriteFile(other, []byte("[app]\n"), 0o644)
	calls, _ := r.record()
	if rc := Main([]string{"--conf=" + other, "--allow", "check", "app", "--not"}, r.env); rc != 0 {
		t.Fatalf("code %d : %s%s", rc, r.out.String(), r.errOut.String())
	}
	if len(*calls) != 1 || !(*calls)[0].note {
		t.Errorf("appels : %+v", *calls)
	}
}

func TestHelpAndVersion(t *testing.T) {
	r := newRig(t, "")
	if rc := Main([]string{"-h"}, r.env); rc != 0 || !strings.Contains(r.out.String(), "Utilisation : sudo dockbump COMMANDE") {
		t.Errorf("-h : code %d, sortie %q", rc, r.out.String())
	}
	r.fresh()
	if rc := Main([]string{"version"}, r.env); rc != 0 || !strings.Contains(r.out.String(), "dockbump test") {
		t.Errorf("version : code %d, sortie %q", rc, r.out.String())
	}
}

func TestUpdateCommandNeedsNoConfigAndCheckChangesNothing(t *testing.T) {
	var out, errOut strings.Builder
	target := filepath.Join(t.TempDir(), "dockbump")
	os.WriteFile(target, []byte("ancien"), 0o755)
	fetched := 0
	env := &Env{Stdout: &out, Stderr: &errOut, Tag: "v0.1.0", UpdateDeps: func() selfupdate.Deps {
		return selfupdate.Deps{Repo: "o/r", APIBase: "https://api.test", DownloadBase: "https://dl.test", GOOS: "linux", GOARCH: "amd64", Current: "v0.1.0", Target: target,
			Fetch: func(url string, limit int64) ([]byte, error) { fetched++; return []byte(`{"tag_name":"v0.2.0"}`), nil }}
	}}
	if code := Main([]string{"--config", filepath.Join(t.TempDir(), "absente.toml"), "update", "--check"}, env); code != 0 {
		t.Fatalf("code %d : %s %s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "v0.2.0") || fetched != 1 {
		t.Fatalf("sortie %q, %d lectures", out.String(), fetched)
	}
	out.Reset()
	if code := Main([]string{"--dry-run", "update"}, env); code != 0 || fetched != 2 {
		t.Fatalf("--dry-run a téléchargé : code %d, %d lectures", code, fetched)
	}
	if b, _ := os.ReadFile(target); string(b) != "ancien" {
		t.Fatal("binaire modifié")
	}
	if code := Main([]string{"update", "--oups"}, env); code != 2 {
		t.Fatalf("option inconnue : code %d", code)
	}
}

// unités systemd : d'origine sans marqueur = à jour ; ancienne version = proposée (aperçu, refus possible) ;
// marqueur courant = laissée ; « run » déjà choisi est gardé.
func TestMigrateUnits(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.env.InstallBin = "/usr/local/sbin/dockbump"
	os.MkdirAll(r.env.UnitDir, 0o755)
	svc := filepath.Join(r.env.UnitDir, "dockbump.service")
	pristine := strings.Join(strings.Split(deploy.Service, "\n")[1:], "\n") // sans le marqueur
	os.WriteFile(svc, []byte(pristine), 0o644)
	os.WriteFile(filepath.Join(r.env.UnitDir, pageUnit), []byte(renderUnit(r.env, deploy.PageService)), 0o644) // la page : voir TestMigratePageUnit
	r.run("migrate", "--yes")
	r.must("unités systemd sont à jour")

	old := "# dockbump-unit-version: 1\n[Service]\nExecStart=/usr/local/sbin/dockbump --config /etc/dockbump/updates.toml run\nNice=5\n"
	os.WriteFile(svc, []byte(old), 0o644)
	r.fresh()
	r.run("validate")
	r.must("services systemd")
	r.env.Stdin = strings.NewReader("n\n")
	r.fresh()
	r.run("migrate")
	if b, _ := os.ReadFile(svc); string(b) != old {
		t.Fatal("unité modifiée malgré le refus")
	}
	r.must("-Nice=5")
	r.run("--dry-run", "migrate", "--yes")
	if b, _ := os.ReadFile(svc); string(b) != old {
		t.Fatal("--dry-run a écrit")
	}
	r.fresh()
	if code := r.run("migrate", "--yes"); code != 0 {
		t.Fatalf("code %d : %s %s", code, r.out.String(), r.errOut.String())
	}
	b, _ := os.ReadFile(svc)
	if !strings.Contains(string(b), "dockbump-unit-version: 5") || !strings.Contains(string(b), "ExecStart=/usr/local/sbin/dockbump run\n") ||
		strings.Contains(string(b), "--config") || !strings.Contains(string(b), "ConfigurationDirectory=dockbump") {
		t.Fatalf("unité non remplacée ou « run » perdu :\n%s", b)
	}
	if baks, _ := filepath.Glob(svc + ".bak-*"); len(baks) != 1 {
		t.Fatalf("sauvegardes : %v", baks)
	}
	if join(r.docker.mutated) != "systemctl daemon-reload" {
		t.Fatalf("commandes : %v", r.docker.mutated)
	}
	// une ancienne unité en « check » reçoit l'unité fournie telle quelle
	os.WriteFile(svc, []byte(strings.Replace(old, " run\n", " check\n", 1)), 0o644)
	r.run("migrate", "--yes")
	if b, _ := os.ReadFile(svc); !strings.Contains(string(b), "ExecStart=/usr/local/sbin/dockbump check\n") {
		t.Fatalf("unité :\n%s", b)
	}
	// unité portant le marqueur courant : adaptée mais laissée
	b, _ = os.ReadFile(svc)
	os.WriteFile(svc, []byte(strings.Replace(string(b), "Nice=10", "Nice=3", 1)), 0o644)
	r.fresh()
	r.run("migrate", "--yes")
	r.must("unités systemd sont à jour")
}

// Les adresses de remplacement du registre et de Docker Hub sont réservées aux tests : 127.0.0.1 ou localhost seulement.
func TestTestEndpointOnlyLocal(t *testing.T) {
	for v, want := range map[string]string{
		"http://127.0.0.1:5000/":     "http://127.0.0.1:5000",
		"http://localhost:1":         "http://localhost:1",
		"https://registry.evil.test": "",
		"http://10.0.0.1:5000":       "",
		"ftp://127.0.0.1":            "",
		"":                           "",
	} {
		if got := testEndpoint(v); got != want {
			t.Errorf("testEndpoint(%q) = %q, attendu %q", v, got, want)
		}
	}
}

// Les commandes docker lancées par l'outil lisent les identifiants de registre de l'outil (dossier d'état), même lancé
// à la main hors systemd.
func TestDockerCommandsUseTheToolCredentials(t *testing.T) {
	e := &Env{Getenv: func(k string) string {
		if k == "STATE_DIRECTORY" {
			return "/x/state"
		}
		return ""
	}}
	e.fill()
	ex, ok := e.NewRunner(false, func(string) {}).(*dockerx.Exec)
	if !ok || join(ex.Env) != "DOCKER_CONFIG=/x/state/docker" {
		t.Fatalf("runner : %#v", e.NewRunner(false, nil))
	}
	e = &Env{Getenv: func(k string) string {
		if k == "DOCKER_CONFIG" {
			return "/mine"
		}
		return ""
	}}
	e.fill()
	if ex := e.NewRunner(false, nil).(*dockerx.Exec); join(ex.Env) != "DOCKER_CONFIG=/mine" {
		t.Fatalf("DOCKER_CONFIG donné : %v", ex.Env)
	}
}

// L'API GitHub de remplacement est réservée aux tests : 127.0.0.1 seulement (de faux avis pourraient sinon accélérer
// une mise à jour) ; la pause après démarrage peut être raccourcie, jamais allongée.
func TestTestOverridesAreLocalOrShorterOnly(t *testing.T) {
	r := newRig(t, "[app]\n")
	_, deps := r.record()
	r.vars["DOCKBUMP_GITHUB_API"] = "https://evil.test"
	r.vars["DOCKBUMP_SETTLE_SECONDS"] = "3600"
	r.vars["DOCKBUMP_VERIFY_SECONDS"] = "60"
	r.run("check")
	if deps.Cfg.Settings.VerifySeconds != 5 {
		t.Fatalf("intervalle de vérification allongé : %d s", deps.Cfg.Settings.VerifySeconds)
	}
	if deps.Cfg.Settings.GithubAPI != "https://api.github.com" || deps.Cfg.Settings.SettleSeconds != 20 {
		t.Fatalf("réglages : %s, %d s", deps.Cfg.Settings.GithubAPI, deps.Cfg.Settings.SettleSeconds)
	}
	r.vars["DOCKBUMP_GITHUB_API"] = "http://127.0.0.1:8080/"
	r.vars["DOCKBUMP_SETTLE_SECONDS"] = "0"
	r.vars["DOCKBUMP_VERIFY_SECONDS"] = "0"
	r.run("check")
	if deps.Cfg.Settings.VerifySeconds != 0 {
		t.Fatalf("intervalle de vérification : %d s", deps.Cfg.Settings.VerifySeconds)
	}
	if deps.Cfg.Settings.GithubAPI != "http://127.0.0.1:8080" || deps.Cfg.Settings.SettleSeconds != 0 {
		t.Fatalf("réglages : %s, %d s", deps.Cfg.Settings.GithubAPI, deps.Cfg.Settings.SettleSeconds)
	}
}
