// Package e2e lance le vrai binaire en sous-processus, avec un faux `docker` dans le PATH (testdata/fakedocker) et des
// serveurs HTTP locaux pour GitHub et le webhook. Rien ne touche un vrai Docker ni un vrai service distant.
package e2e

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var binDir string // contient `dockbump`, `docker` et `systemctl` (les faux)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "du-e2e-")
	if err != nil {
		panic(err)
	}
	code := 1
	func() {
		defer os.RemoveAll(dir)
		for _, b := range []struct{ out, pkg string }{{"dockbump", "../cmd/dockbump"}, {"docker", "../testdata/fakedocker"}, {"systemctl", "../testdata/fakedocker"}} {
			cmd := exec.Command("go", "build", "-o", filepath.Join(dir, b.out), b.pkg)
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				fmt.Fprintf(os.Stderr, "compilation de %s : %v\n%s", b.pkg, err, out)
				return
			}
		}
		binDir = dir
		code = m.Run()
	}()
	os.Exit(code)
}

func man(n int) string { return fmt.Sprintf("{\"schemaVersion\":2,\"n\":%d}\n", n) }

func dig(n int) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(man(n)))) }

func idOf(n int) string { return "id-" + dig(n)[7:19] }

type container struct {
	ID      string `json:"id"`
	ImageID string `json:"image_id"`
	Status  string `json:"status"`
	Name    string `json:"name,omitempty"`
}

type world struct {
	Registry       map[string]string            `json:"registry"`
	Images         map[string][]string          `json:"images"`
	Tags           map[string]string            `json:"tags"`
	By             map[string]string            `json:"by"`
	Containers     map[string]*container        `json:"containers"`
	Compose        map[string]map[string]string `json:"compose"`
	Files          map[string][]string          `json:"files,omitempty"`
	LabelFiles     map[string][]string          `json:"label_files,omitempty"`
	FailUp         []string                     `json:"fail_up"`
	Labels         map[string]map[string]string `json:"labels"`
	DigestVersions map[string]string            `json:"digest_versions"`
	Log            [][]string                   `json:"log"`
	Removed        []string                     `json:"removed,omitempty"`
}

// rig : une pile « traefik » (dossier <tmp>/traefik, un service traefik) ; les dossiers de l'outil sont donnés comme
// systemd les donne ($CONFIGURATION_DIRECTORY, $STATE_DIRECTORY).
type rig struct {
	t         *testing.T
	tmp, dir  string
	shimState string
	cfgDir    string
	state     string
	cfg       string
	api       string // API GitHub de remplacement ("" : port fermé)
	registry  string // registre de remplacement ("" : port fermé)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	tmp := t.TempDir()
	r := &rig{t: t, tmp: tmp, dir: filepath.Join(tmp, "traefik"), shimState: filepath.Join(tmp, "world.json"),
		cfgDir: filepath.Join(tmp, "etc"), state: filepath.Join(tmp, "var", "state.json")}
	r.cfg = filepath.Join(r.cfgDir, "config.toml")
	for _, d := range []string{r.dir, r.cfgDir, filepath.Join(tmp, "var"), filepath.Join(tmp, "run")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.writeWorld(2, nil, "", "")
	r.writeCfg("0", "")
	return r
}

// name : nom du service suivi (pile/service).
const name = "traefik/traefik"

func (r *rig) writeFile(path, content string) {
	r.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// writeCfg : le fichier de choix (la pile traefik en auto, avec ce délai, plus extra).
func (r *rig) writeCfg(cooldown, extra string) {
	r.writeFile(r.cfg, fmt.Sprintf("[traefik]\nmode = \"auto\"\ndelai = %q\n%s\n", cooldown, extra))
}

// writeWorld remet le monde dans l'état de départ : traefik tourne sur id-old, le registre est à la révision `remote`.
func (r *rig) writeWorld(remote int, failUp []string, oldVersion, newVersion string) {
	w := world{
		Registry:   map[string]string{"traefik:v3.6": man(remote)},
		Images:     map[string][]string{"id-old": {"traefik@" + dig(1)}},
		Tags:       map[string]string{"traefik:v3.6": "id-old"},
		By:         map[string]string{},
		Containers: map[string]*container{r.dir + "|traefik": {ID: "cid1", ImageID: "id-old", Status: "running"}},
		Compose:    map[string]map[string]string{r.dir: {"traefik": "traefik:v3.6"}},
		FailUp:     failUp,
		Labels:     map[string]map[string]string{},
	}
	if oldVersion != "" {
		w.Labels["id-old"] = map[string]string{"org.opencontainers.image.version": oldVersion}
	}
	if newVersion != "" {
		w.DigestVersions = map[string]string{dig(remote): newVersion}
	}
	r.saveWorld(&w)
}

func (r *rig) saveWorld(w *world) {
	b, err := json.Marshal(w)
	if err != nil {
		r.t.Fatal(err)
	}
	r.writeFile(r.shimState, string(b))
}

func (r *rig) world() *world {
	r.t.Helper()
	b, err := os.ReadFile(r.shimState)
	if err != nil {
		r.t.Fatal(err)
	}
	var w world
	if err := json.Unmarshal(b, &w); err != nil {
		r.t.Fatal(err)
	}
	return &w
}

func (r *rig) image() string { return r.world().Containers[r.dir+"|traefik"].ImageID }

// du lance le programme ; sortie standard et erreur sont réunies (comme stdout + stderr dans les messages d'échec).
func (r *rig) du(args ...string) (int, string) { return r.duIn("", args...) }

func (r *rig) duIn(stdin string, args ...string) (int, string) {
	r.t.Helper()
	cmd := exec.Command(filepath.Join(binDir, "dockbump"), append([]string{"--allow-untrusted-config"}, args...)...)
	api := r.api
	if api == "" {
		api = "http://127.0.0.1:1"
	}
	registry := r.registry
	if registry == "" {
		registry = "http://127.0.0.1:1"
	}
	cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"), "SHIM_STATE="+r.shimState,
		"CONFIGURATION_DIRECTORY="+r.cfgDir, "STATE_DIRECTORY="+filepath.Join(r.tmp, "var"),
		"DOCKER_CONFIG="+filepath.Join(r.tmp, "var", "docker"), "DOCKBUMP_SETTLE_SECONDS=0", "DOCKBUMP_VERIFY_SECONDS=0",
		// jamais de vrai registre, de Docker Hub ni de GitHub : port fermé de la machine, ou serveur local du test
		"DOCKBUMP_REGISTRY_URL="+registry, "DOCKBUMP_HUB_API=http://127.0.0.1:1", "DOCKBUMP_GITHUB_API="+api)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			r.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return code, string(out)
}

func (r *rig) ok(args ...string) string {
	r.t.Helper()
	code, out := r.du(args...)
	if code != 0 {
		r.t.Fatalf("%v : code %d\n%s", args, code, out)
	}
	return out
}

func (r *rig) wantImage(want string, why string) {
	r.t.Helper()
	if got := r.image(); got != want {
		r.t.Fatalf("image = %s, attendu %s (%s)", got, want, why)
	}
}

func (r *rig) pulls() [][]string { return r.logWhere(func(c []string) bool { return c[0] == "pull" }) }

func (r *rig) logWhere(f func([]string) bool) [][]string {
	var out [][]string
	for _, c := range r.world().Log {
		if len(c) > 0 && f(c) {
			out = append(out, c)
		}
	}
	return out
}

func mustContain(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Fatalf("%q absent de :\n%s", w, text)
		}
	}
}

func mustNotContain(t *testing.T, text string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(text, n) {
			t.Fatalf("%q ne doit pas apparaître dans :\n%s", n, text)
		}
	}
}

func readState(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// ── Cycle de vie ──

func TestFullLife(t *testing.T) {
	r := newRig(t)
	mustContain(t, r.ok("validate"), "Réglages valides")

	out := r.ok("--dry-run", "run") // simulation : rien ne bouge
	mustContain(t, out, "Simulation")
	r.wantImage("id-old", "Simulation")
	if exists(r.state) {
		t.Fatal("la simulation a écrit l'état")
	}

	r.writeCfg("1d", "")
	mustContain(t, r.ok("check"), "nouvelle version : "+name, "(délai 1 j)", "(rien n'est installé)") // observe seulement
	r.wantImage("id-old", "check")
	if _, ok := readState(t, r.state)["images"].(map[string]any)["traefik:v3.6"]; !ok {
		t.Fatal("check n'a pas mémorisé l'image")
	}

	r.ok("run") // délai pas écoulé : rien
	r.wantImage("id-old", "délai")

	_, out = r.du("now", "traefik") // sans --yes : simulation
	r.wantImage("id-old", "now sans --yes")
	mustContain(t, out, "--yes")

	out = r.ok("now", "traefik", "--yes") // voie rapide
	r.wantImage(idOf(2), "now --yes")
	mustContain(t, out, "vérifié (en marche (l'image n'expose aucun port TCP))")
	if got := r.pulls(); len(got) != 1 || !slices.Equal(got[0], []string{"pull", "traefik@" + dig(2)}) {
		t.Fatalf("pulls = %v", got)
	}

	out = r.ok("run") // tout est à jour
	mustContain(t, out, "à jour")
	mustNotContain(t, out, "hunter2") // le contenu de compose config ne sort jamais
}

func TestOldImageIsRemovedAfterASuccessfulUpdateOnly(t *testing.T) {
	r := newRig(t)
	out := r.ok("run")
	if got := r.world().Removed; !slices.Equal(got, []string{"id-old"}) {
		t.Fatalf("supprimées = %v", got)
	}
	mustContain(t, out, "fait : "+name, "image précédente supprimée")
	r.writeWorld(3, []string{idOf(3)}, "", "")
	if code, _ := r.du("run"); code != 1 {
		t.Fatalf("code = %d", code)
	}
	if got := r.world().Removed; len(got) != 0 {
		t.Fatalf("échec : rien n'est supprimé, supprimées = %v", got)
	}
}

func TestCleanupCanBeTurnedOff(t *testing.T) {
	r := newRig(t)
	r.writeCfg("0", "garder_ancienne_image = true")
	r.ok("run")
	r.wantImage(idOf(2), "mise à jour")
	if got := r.world().Removed; len(got) != 0 {
		t.Fatalf("supprimées = %v", got)
	}
}

func TestCheckAndRunAcceptNames(t *testing.T) {
	r := newRig(t)
	mustContain(t, r.ok("check", name), "limité à "+name)
	code, out := r.du("check", "inconnu")
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	mustContain(t, out, "inconnu : inconnu")
	r.wantImage("id-old", "check n'applique rien")
	r.ok("run", "traefik") // le nom de la pile vaut pour tous ses services
	r.wantImage(idOf(2), "run PILE")
}

func TestStoppedContainerIsLeftAlone(t *testing.T) {
	r := newRig(t)
	w := r.world()
	w.Containers[r.dir+"|traefik"].Status = "exited"
	r.saveWorld(w)
	for _, args := range [][]string{{"run"}, {"check"}, {"now", name, "--yes"}} {
		r.ok(args...)
	}
	mustContain(t, r.ok("run"), "conteneur arrêté (exited), non vérifié")
	r.wantImage("id-old", "conteneur arrêté")
	w = r.world()
	if s := w.Containers[r.dir+"|traefik"].Status; s != "exited" {
		t.Fatalf("statut = %s", s)
	}
	touched := r.logWhere(func(c []string) bool {
		return c[0] == "pull" || c[0] == "tag" || (len(c) > 1 && c[0] == "image" && c[1] == "rm") || slices.Contains(c, "up")
	})
	if len(touched) != 0 {
		t.Fatalf("commandes qui modifient : %v", touched)
	}
	if reg := r.logWhere(func(c []string) bool { return len(c) > 1 && c[0] == "buildx" && c[1] == "imagetools" }); len(reg) != 0 {
		t.Fatalf("le registre n'est même pas interrogé : %v", reg)
	}
}

// ── Piles à plusieurs fichiers compose (notes du 14/11/2026) ──

// multiFile : la pile a été lancée avec compose.yml et compose.traefik.yml, dont le container_name donne « traefik » ;
// l'étiquette Compose du conteneur annonce les fichiers `listed` (tous, sauf étiquette trompeuse).
func (r *rig) multiFile(listed ...string) []string {
	r.t.Helper()
	all := []string{filepath.Join(r.dir, "compose.yml"), filepath.Join(r.dir, "compose.traefik.yml")}
	for _, f := range all {
		r.writeFile(f, "services: {}\n")
	}
	w := r.world()
	w.Files = map[string][]string{r.dir: all}
	labels := make([]string, len(listed))
	for i, f := range listed {
		labels[i] = filepath.Join(r.dir, f)
	}
	w.LabelFiles = map[string][]string{r.dir: labels}
	w.Containers[r.dir+"|traefik"].Name = "traefik"
	r.saveWorld(w)
	return all
}

func TestMultiFileStackGetsEveryFileOnEveryComposeCall(t *testing.T) {
	r := newRig(t)
	want := r.multiFile("compose.yml", "compose.traefik.yml")
	out := r.ok("run")
	r.wantImage(idOf(2), "mise à jour")
	mustContain(t, out, "fait : "+name)
	calls := r.logWhere(func(c []string) bool { return c[0] == "compose" })
	sawUp := false
	for _, c := range calls {
		var got []string
		for i, a := range c {
			if a == "-f" && i+1 < len(c) {
				got = append(got, c[i+1])
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("fichiers %v au lieu de %v dans %q", got, want, c)
		}
		sawUp = sawUp || slices.Contains(c, "up")
	}
	if !sawUp {
		t.Fatalf("aucun up parmi %v", calls)
	}
	if n := r.world().Containers[r.dir+"|traefik"].Name; n != "traefik" {
		t.Fatalf("nom après up = %s", n)
	}
}

func TestContainerRenamedByUpIsAFailureNotASuccess(t *testing.T) {
	r := newRig(t)
	r.multiFile("compose.yml") // l'étiquette oublie l'override : le conteneur est recréé sous un autre nom
	code, out := r.du("run")
	if code != 1 {
		t.Fatalf("code = %d\n%s", code, out)
	}
	mustContain(t, out, "s'appelle maintenant traefik-traefik-1 au lieu de traefik", "ne démarre pas avec la nouvelle image")
	mustNotContain(t, out, "✓ Mise à jour réussie")
	if got := r.world().Removed; len(got) != 0 {
		t.Fatalf("l'image précédente doit rester : supprimées = %v", got)
	}
}

func TestFailureAlertsWithoutRollbackAndExitsWith1(t *testing.T) {
	r := newRig(t)
	r.writeWorld(2, []string{idOf(2)}, "", "")
	code, out := r.du("run")
	if code != 1 {
		t.Fatalf("code = %d\n%s", code, out)
	}
	mustContain(t, out, "ne démarre pas avec la nouvelle image")
	ups := r.logWhere(func(c []string) bool { return c[0] == "compose" && slices.Contains(c, "up") })
	if len(ups) != 1 {
		t.Fatalf("un seul `up` : pas de second pour revenir en arrière, obtenu %d", len(ups))
	}
	if got := r.world().Tags["traefik:v3.6"]; got != idOf(2) {
		t.Fatalf("l'étiquette est revenue en arrière : %s", got)
	}
	code, out = r.du("run") // pas de nouvelle tentative sur le même digest
	mustContain(t, out, "installation déjà échouée")
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
}

func TestHoldThenList(t *testing.T) {
	r := newRig(t)
	r.ok("hold", "traefik")
	mustContain(t, r.ok("run"), "en pause")
	r.wantImage("id-old", "pause")
	mustContain(t, r.ok("list"), "traefik : Installer automatiquement · en pause")
	r.ok("unhold", "traefik")
	r.ok("run")
	r.wantImage(idOf(2), "après unhold")
}

func TestBadConfigAndUnknownName(t *testing.T) {
	r := newRig(t)
	r.writeCfg("0", "oups = 1")
	if code, _ := r.du("validate"); code != 2 {
		t.Fatalf("code = %d", code)
	}
	r.writeCfg("0", "")
	if code, _ := r.du("now", "inconnu", "--yes"); code != 1 {
		t.Fatalf("code = %d", code)
	}
}

// ── Serveur HTTP local (GitHub et webhook) ──

type server struct {
	*httptest.Server
	mu    sync.Mutex
	gets  []string
	posts []map[string]any
}

func (s *server) Gets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.gets...)
}

func (s *server) Posts() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any{}, s.posts...)
}

// serve répond `body` (code 200) ou `{}` (autre code) à tout GET dont le chemin contient `only` ; 404 sinon.
func serve(t *testing.T, only string, body any, code int) *server {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			s.mu.Lock()
			s.gets = append(s.gets, req.URL.RequestURI())
			s.mu.Unlock()
			if !strings.Contains(req.URL.Path, only) {
				http.Error(w, "{}", http.StatusNotFound)
				return
			}
			if code != 200 {
				w.WriteHeader(code)
				io.WriteString(w, "{}")
				return
			}
			w.Write(data)
		case http.MethodPost:
			var m map[string]any
			b, _ := io.ReadAll(req.Body)
			json.Unmarshal(b, &m)
			s.mu.Lock()
			s.posts = append(s.posts, m)
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func threeHoursAgo() string { return time.Now().UTC().Add(-3 * time.Hour).Format(time.RFC3339) }

// ── Avis de sécurité ──

func advisoryServer(t *testing.T) *server {
	return serve(t, "/security-advisories", []any{map[string]any{
		"ghsa_id": "GHSA-2222-3333-4444", "cve_id": "CVE-2026-12345", "severity": "high",
		"published_at": threeHoursAgo(), "summary": "Contournement d'authentification",
		"vulnerabilities": []any{map[string]any{"vulnerable_version_range": "< 3.6.3"}},
	}}, 200)
}

func (r *rig) cfgAdvisories(api string) {
	r.api = api
	r.writeCfg("3d", "depot = \"acme/proxy\"\nnotes = false\ndelai_securite = \"0\"")
}

func TestAdvisoryConfirmedFixIsAppliedDespiteTheLongCooldown(t *testing.T) {
	r := newRig(t)
	srv := advisoryServer(t)
	r.writeWorld(2, nil, "3.6.2", "3.6.3")
	r.cfgAdvisories(srv.URL)
	mustContain(t, r.ok("run"), "corrigé dans 3.6.3 (version installée : 3.6.2). Délai réduit", "fait : "+name, "correctif de sécurité appliqué")
	r.wantImage(idOf(2), "appliqué alors que le délai normal est de 3 jours")
	if got := srv.Gets(); !slices.Equal(got, []string{"/repos/acme/proxy/security-advisories?per_page=50"}) {
		t.Fatalf("requêtes = %v", got)
	}
}

func TestAdvisoryCandidateStillVulnerableWaitsTheNormalDelay(t *testing.T) {
	r := newRig(t)
	srv := advisoryServer(t)
	r.writeWorld(2, nil, "3.6.2", "3.6.2")
	r.cfgAdvisories(srv.URL)
	mustContain(t, r.ok("run"), "La nouvelle version (3.6.2) ne la corrige pas : le délai normal s'applique")
	r.wantImage("id-old", "candidate encore touchée")
}

func TestAdvisoryCheckDoesNotPullEvenWithAnAdvisory(t *testing.T) {
	r := newRig(t)
	srv := advisoryServer(t)
	r.writeWorld(2, nil, "3.6.2", "3.6.3")
	r.cfgAdvisories(srv.URL)
	out := r.ok("check")
	if got := r.pulls(); len(got) != 0 {
		t.Fatalf("pulls = %v", got)
	}
	mustContain(t, out, "La nouvelle image sera analysée à la prochaine vérification automatique")
}

func TestAdvisoryUnreachableAPIIsNotFatal(t *testing.T) {
	r := newRig(t)
	r.writeWorld(2, nil, "3.6.2", "3.6.3")
	r.cfgAdvisories("http://127.0.0.1:9")
	mustContain(t, r.ok("run"), "injoignable")
	r.wantImage("id-old", "sans avis, le délai normal s'applique")
}

// ── Notes de release ──

func rel(tag, body string, pre bool) map[string]any {
	return map[string]any{"tag_name": tag, "body": body, "published_at": threeHoursAgo(), "prerelease": pre, "draft": false}
}

func (r *rig) cfgReleases(api, cooldown, extra string) {
	r.api = api
	r.writeFile(filepath.Join(r.cfgDir, "webhook"), api+"/hook/SECRET-TOKEN\n")
	r.writeCfg(cooldown, "depot = \"acme/proxy\"\n"+extra)
}

// releaseGets : requêtes de notes de release (`depot` sert aussi aux avis de sécurité, lus à côté).
func releaseGets(s *server) []string {
	var out []string
	for _, g := range s.Gets() {
		if strings.Contains(g, "/releases") {
			out = append(out, g)
		}
	}
	return out
}

func content(t *testing.T, p map[string]any) string {
	t.Helper()
	s, ok := p["content"].(string)
	if !ok {
		t.Fatalf("corps sans « content » : %v", p)
	}
	return s
}

func TestReleaseAlertIsSentOnceAndNothingIsApplied(t *testing.T) {
	r := newRig(t)
	srv := serve(t, "/releases", []any{
		rel("v3.6.3", "Fixes CVE-2026-12345 and a path traversal", false),
		rel("v3.6.1", "CVE-2020-0001 (older than the running version)", false),
		rel("v3.7.0-rc1", "CVE-2026-9999", true),
	}, 200)
	r.writeWorld(2, nil, "3.6.2", "3.6.3")
	r.cfgReleases(srv.URL, "3d", "")
	out := r.ok("run")
	if got := releaseGets(srv); !slices.Equal(got, []string{"/repos/acme/proxy/releases?per_page=30"}) {
		t.Fatalf("requêtes = %v", got)
	}
	posts := srv.Posts()
	if len(posts) != 1 {
		t.Fatalf("%d messages, attendu 1\n%s", len(posts), out)
	}
	c := content(t, posts[0])
	mustContain(t, c, "3.6.2 → v3.6.3", "CVE-2026-12345", "path traversal", "https://github.com/acme/proxy/releases/tag/v3.6.3")
	mustNotContain(t, c, "CVE-2020-0001")
	if am, _ := json.Marshal(posts[0]["allowed_mentions"]); string(am) != `{"parse":[]}` {
		t.Fatalf("allowed_mentions = %s", am)
	}
	r.wantImage("id-old", "une note de release n'accélère rien : délai de 3 jours en cours")
	if got := r.pulls(); len(got) != 0 {
		t.Fatalf("pulls = %v", got)
	}
	mustNotContain(t, out, "SECRET-TOKEN")
	r.ok("run") // nouveau processus : l'état disque dédoublonne
	if n := len(srv.Posts()); n != 1 {
		t.Fatalf("%d messages après le second passage", n)
	}
	st := readState(t, r.state)
	if _, ok := st["alerts"].(map[string]any)["release:"+name+":v3.6.3"]; !ok {
		t.Fatalf("alertes = %v", st["alerts"])
	}
	if n := len(st["releases"].(map[string]any)["acme/proxy"].(map[string]any)["items"].([]any)); n != 3 {
		t.Fatalf("%d releases mémorisées", n)
	}
}

func TestReleaseCheckReportsButSendsNothing(t *testing.T) {
	r := newRig(t)
	srv := serve(t, "/releases", []any{rel("v3.6.3", "Fixes CVE-2026-12345", false)}, 200)
	r.writeWorld(2, nil, "3.6.2", "")
	r.cfgReleases(srv.URL, "3d", "")
	mustContain(t, r.ok("check"), "à lire : "+name+" 3.6.3 corrige des failles de sécurité (version installée : 3.6.2)", "CVE-2026-12345")
	if n := len(srv.Posts()); n != 0 {
		t.Fatalf("%d messages", n)
	}
}

func TestReleaseMissingRepositoryAndUnreachableAPIAreNotErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		api  string
	}{{"404", 404, ""}, {"500", 500, ""}, {"injoignable", 200, "http://127.0.0.1:9"}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			api := tc.api
			if api == "" {
				api = serve(t, "/releases", []any{}, tc.code).URL
			}
			r.writeWorld(2, nil, "3.6.2", "")
			r.cfgReleases(api, "0", "")
			mustNotContain(t, r.ok("run"), "ERREUR")
			r.wantImage(idOf(2), "la mise à jour normale n'est jamais empêchée")
		})
	}
}

func TestReleaseUnreadableVersionGivesOneAlertAndNoRequest(t *testing.T) {
	r := newRig(t)
	srv := serve(t, "/releases", []any{rel("v3.6.3", "Fixes CVE-2026-12345", false)}, 200)
	r.writeWorld(2, nil, "", "") // image sans étiquette de version
	r.cfgReleases(srv.URL, "3d", "")
	r.ok("run")
	r.ok("run")
	posts := srv.Posts()
	if len(posts) != 1 {
		t.Fatalf("%d messages, attendu 1", len(posts))
	}
	mustContain(t, content(t, posts[0]), "La version installée est inconnue")
	if got := releaseGets(srv); len(got) != 0 {
		t.Fatalf("requêtes = %v", got)
	}
}

func TestReleaseValidateRefusesUnknownKeys(t *testing.T) {
	r := newRig(t)
	r.writeCfg("0", "notes = true") // aucun dépôt écrit : accepté, il est détecté à chaque passage
	if code, out := r.du("validate"); code != 0 {
		t.Fatalf("code = %d\n%s", code, out)
	}
	r.writeCfg("0", "note = true") // faute de frappe
	if code, _ := r.du("validate"); code != 2 {
		t.Fatalf("code = %d", code)
	}
}

func TestOneReportUpdateAndReleaseAlertArriveInASinglePost(t *testing.T) {
	r := newRig(t)
	srv := serve(t, "/releases", []any{rel("v3.6.3", "Fixes CVE-2026-12345", false)}, 200)
	r.writeWorld(2, nil, "3.6.2", "3.6.3")
	r.cfgReleases(srv.URL, "0", "")
	out := r.ok("run")
	posts := srv.Posts()
	if len(posts) != 1 {
		t.Fatalf("UN seul message pour le passage, obtenu %d", len(posts))
	}
	mustContain(t, content(t, posts[0]), "1 mise à jour", "Mises à jour réussies", "À lire : ", "CVE-2026-12345")
	mustNotContain(t, out, "SECRET-TOKEN")
	r.ok("run")
	if n := len(srv.Posts()); n != 1 {
		t.Fatalf("rien de nouveau : aucun message, obtenu %d", n)
	}
}

// ── set-webhook ──

func TestSetWebhookThroughStdin(t *testing.T) {
	r := newRig(t)
	srv := serve(t, "/nothing", nil, 200)
	url := srv.URL + "/hook/AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	target := filepath.Join(r.cfgDir, "webhook")
	code, out := r.duIn(url+"\n", "set-webhook")
	if code != 0 {
		t.Fatalf("code = %d\n%s", code, out)
	}
	if posts := srv.Posts(); len(posts) != 1 || posts[0]["title"] != "dockbump : test" {
		t.Fatalf("message de test (format json détecté) : %v", posts)
	}
	if f, _ := os.ReadFile(filepath.Join(r.cfgDir, "webhook.format")); strings.TrimSpace(string(f)) != "json" {
		t.Fatalf("format = %q", f)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != url+"\n" {
		t.Fatalf("fichier = %q (%v)", got, err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o600 {
		t.Fatalf("droits = %v", fi.Mode().Perm())
	}
	mustNotContain(t, out, "AbCdEfGh")
	if log := r.world().Log; len(log) != 0 {
		t.Fatalf("aucune commande docker lancée, obtenu %v", log)
	}
}

// Un registre comme ghcr.io : le jeton d'accès ne s'obtient qu'avec le bon compte. login l'essaie, puis l'enregistre pour les commandes docker.
func TestLoginAgainstAPrivateRegistry(t *testing.T) {
	r := newRig(t)
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		seen = append(seen, req.Method+" "+req.URL.Path)
		mu.Unlock()
		switch user, pass, _ := req.BasicAuth(); {
		case req.URL.Path == "/token" && user == "moi" && pass == "JETON-bon":
			io.WriteString(w, `{"token":"acces"}`)
		case req.URL.Path == "/token":
			w.WriteHeader(http.StatusForbidden)
		case req.Header.Get("Authorization") != "Bearer acces":
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+req.Host+`/token",service="essai"`)
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)
	r.registry = srv.URL
	target := filepath.Join(r.tmp, "var", "docker", "config.json")
	code, out := r.duIn("moi\nJETON-faux\n", "login", "docker.io")
	if code != 1 || exists(target) {
		t.Fatalf("jeton refusé : code %d\n%s", code, out)
	}
	mustContain(t, out, "Connexion refusée par docker.io")
	mustNotContain(t, out, "JETON")
	code, out = r.duIn("moi\nJETON-bon\n", "login", "docker.io")
	if code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	mustContain(t, out, "Connexion réussie : l'image de traefik est lisible.", "Connexion à docker.io enregistrée.")
	mustNotContain(t, out, "JETON", "bW9p") // ni en clair, ni en base64
	b, err := os.ReadFile(target)
	if fi, serr := os.Stat(target); err != nil || serr != nil || fi.Mode().Perm() != 0o600 || !strings.Contains(string(b), `"https://index.docker.io/v1/"`) {
		t.Fatalf("fichier %s (%v)", b, err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, s := range seen {
		if s != "GET /token" && s != "HEAD /v2/library/traefik/manifests/v3.6" {
			t.Errorf("rien n'est téléchargé, obtenu %s", s)
		}
	}
	if len(r.pulls()) != 0 {
		t.Error("aucune image téléchargée")
	}
}

// ── Piles détectées ──

// addService ajoute à la pile un service qui tourne (image à jour sur le registre).
func (r *rig) addService(svc string) {
	r.t.Helper()
	w := r.world()
	w.Compose[r.dir][svc] = "acme/" + svc + ":1"
	w.Registry["acme/"+svc+":1"] = man(7)
	w.Images[idOf(7)] = []string{"acme/" + svc + "@" + dig(7)}
	w.Tags["acme/"+svc+":1"] = idOf(7)
	w.Containers[r.dir+"|"+svc] = &container{ID: "cid-" + svc, ImageID: idOf(7), Status: "running"}
	r.saveWorld(w)
}

func TestANewServiceInAFollowedStackIsFollowedAndAnnouncedOnce(t *testing.T) {
	r := newRig(t)
	srv := serve(t, "/nothing", nil, 200)
	r.api = srv.URL
	r.writeFile(filepath.Join(r.cfgDir, "webhook"), srv.URL+"/hook/SECRET-TOKEN\n")
	r.ok("check") // première observation de la pile : rien d'annoncé
	if n := len(srv.Posts()); n != 0 {
		t.Fatalf("première observation : %d message(s)", n)
	}
	r.addService("whoami")
	mustContain(t, r.ok("list", "--details"), "whoami : Installer automatiquement")
	r.ok("check") // observation : rien n'est envoyé, et l'annonce n'est pas perdue pour autant
	if n := len(srv.Posts()); n != 0 {
		t.Fatalf("check n'envoie rien : %d message(s)", n)
	}
	r.ok("run")
	posts := srv.Posts()
	if len(posts) != 1 {
		t.Fatalf("%d message(s), attendu 1", len(posts))
	}
	mustContain(t, fmt.Sprint(posts[0]), "Nouveau service suivi : traefik/whoami", "sudo dockbump edit traefik")
	r.ok("run")
	if n := len(srv.Posts()); n != 1 {
		t.Fatalf("annoncé une seule fois, obtenu %d messages", n)
	}
	// ignoré : plus suivi, et dit comme tel
	r.writeCfg("0", `ignorer = ["whoami"]`)
	mustContain(t, r.ok("list", "--details"), "whoami : non suivi : choisi dans les réglages")
}

func TestAStackThatDisappearedIsReportedNotSilentlyDropped(t *testing.T) {
	r := newRig(t)
	r.ok("check") // l'emplacement de la pile est retenu
	w := r.world()
	delete(w.Containers, r.dir+"|traefik")
	r.saveWorld(w)
	code, out := r.du("run")
	if code != 1 {
		t.Fatalf("code = %d\n%s", code, out)
	}
	mustContain(t, out, "application introuvable", "dernier dossier connu : "+r.dir, "docker compose -p traefik --project-directory "+r.dir+" up -d")
	if st := readState(t, r.state); st["stacks"].(map[string]any)["traefik"] == nil {
		t.Fatal("la pile reste connue dans l'état")
	}
}

func TestAddFollowsAnotherDetectedStack(t *testing.T) {
	r := newRig(t)
	other := filepath.Join(r.tmp, "whoami")
	w := r.world()
	w.Compose[other] = map[string]string{"web": "traefik/whoami:1"}
	w.Containers[other+"|web"] = &container{ID: "cid-w", ImageID: "id-old", Status: "running"}
	r.saveWorld(w)
	mustContain(t, r.ok("list", "--all"), "Applications non suivies : 1\n  whoami : 1 service")
	code, out := r.du("add", "nulle", "--yes")
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	mustContain(t, out, "Aucune application Docker Compose ne porte le nom « nulle »")
	r.ok("add", "whoami", "--yes")
	b, _ := os.ReadFile(r.cfg)
	if !strings.HasSuffix(string(b), "\n[whoami]\n") {
		t.Fatalf("fichier :\n%s", b)
	}
	mustContain(t, r.ok("list", "--details"), "whoami\n  dossier "+other, "web : Prévenir")
}

// ── Instantané de la page ──

func TestPageSnapshotIsWrittenByAFullCheckOrRunOnly(t *testing.T) {
	r := newRig(t)
	pageFile := filepath.Join(r.tmp, "var", "page", "page.json")
	r.ok("--dry-run", "check")
	if exists(pageFile) {
		t.Fatal("la simulation a écrit l'instantané")
	}
	r.ok("check")
	b, err := os.ReadFile(pageFile)
	if err != nil {
		t.Fatalf("check n'a pas écrit l'instantané : %v", err)
	}
	mustContain(t, string(b), `"schema": 7`, `"cmd": "check"`, `"name": "traefik",`)
	mustContain(t, string(b), `"timer": {`, `"active": "active"`, `"next": 1893456000`) // lu par l'outil, avec le faux systemctl
	mustNotContain(t, string(b), "hunter2", "discord", "webhook")
	st, _ := os.Stat(filepath.Join(r.tmp, "var", "page"))
	if st.Mode().Perm() != 0o755 {
		t.Fatalf("dossier de la page en %v", st.Mode().Perm())
	}
	r.ok("run")
	b, _ = os.ReadFile(pageFile)
	mustContain(t, string(b), `"cmd": "run"`, `"Mise à jour faite"`, `sudo dockbump revert traefik/traefik`) // la mise à jour faite par ce passage
}
