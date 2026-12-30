package stacks

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// fakeDocker : conteneurs (étiquettes Compose) et réponses de `compose config` par emplacement.
type fakeDocker struct {
	cons    []rawContainer
	compose map[string]string // dossier de travail -> JSON de `compose config` ("" : échec)
	errs    map[string]string // dossier -> stderr en cas d'échec
	inspect map[string]string // id -> réponse de l'inspect Traefik
	local   map[string]bool   // id d'image sans RepoDigests (construite ou étiquetée sur l'hôte)
	gone    map[string]bool   // id d'image supprimée (le conteneur reste)
	refs    map[string]string // référence -> nombre de RepoDigests
	ports   map[string]string // id ou référence d'image -> ports déclarés, en JSON
	imgFail bool
	calls   [][]string
}

func (f *fakeDocker) DryRun() bool { return false }
func (f *fakeDocker) RunBytes([]string, time.Duration) (int, []byte, string) {
	panic("inattendu")
}

func (f *fakeDocker) Run(argv []string, mutating bool, _ time.Duration) dockerx.Result {
	if mutating {
		panic("commande modifiante : " + strings.Join(argv, " "))
	}
	f.calls = append(f.calls, argv)
	j := strings.Join(argv, " ")
	switch {
	case strings.HasPrefix(j, "docker ps -a -q --no-trunc --filter label=com.docker.compose.project"):
		var ids []string
		for _, c := range f.cons {
			ids = append(ids, c.ID)
		}
		return dockerx.Result{Out: strings.Join(ids, "\n") + "\n"}
	case strings.HasPrefix(j, "docker inspect --format "+inspectFormat):
		var lines []string
		for _, c := range f.cons {
			b, _ := json.Marshal(c)
			lines = append(lines, string(b))
		}
		return dockerx.Result{Out: strings.Join(lines, "\n") + "\n"}
	case strings.HasPrefix(j, "docker inspect --format "+traefikFormat):
		return dockerx.Result{Out: f.inspect[argv[len(argv)-1]]}
	case strings.HasPrefix(j, "docker image inspect --format "+imageFormat+" "):
		if ref := argv[len(argv)-1]; !strings.HasPrefix(ref, "sha256:") {
			if n, ok := f.refs[ref]; ok && !f.imgFail {
				return dockerx.Result{Out: "sha256:x " + n + " " + cmp.Or(f.ports[ref], "null") + "\n"}
			}
			return dockerx.Result{RC: 1, Err: "Error: No such image"}
		}
		if f.imgFail {
			return dockerx.Result{RC: 1}
		}
		rc := 0
		var lines []string
		for _, id := range argv[5:] {
			if f.gone[id] {
				rc = 1 // comme docker : les autres images sont quand même décrites
				continue
			}
			n := "1"
			if f.local[id] {
				n = "0"
			}
			lines = append(lines, id+" "+n+" "+cmp.Or(f.ports[id], "null"))
		}
		return dockerx.Result{RC: rc, Out: strings.Join(lines, "\n") + "\n", Err: "Error: No such image"}
	case strings.HasPrefix(j, "docker compose -p "):
		wd := argv[argIndex(argv, "--project-directory")+1]
		out, ok := f.compose[wd]
		if !ok || out == "" {
			return dockerx.Result{RC: 1, Err: f.errs[wd]}
		}
		return dockerx.Result{Out: out}
	}
	panic("commande inattendue : " + j)
}

func argIndex(argv []string, a string) int {
	for i, v := range argv {
		if v == a {
			return i
		}
	}
	return -1
}

var nextID int

// con : un conteneur Compose (étiquettes minimales, plus extra).
func con(project, service, wd, image string, extra ...string) rawContainer {
	nextID++
	l := map[string]string{LabelProject: project, LabelService: service, LabelWorkDir: wd,
		LabelFiles: wd + "/compose.yml", LabelOneOff: "False", LabelNumber: "1"}
	for i := 0; i+1 < len(extra); i += 2 {
		l[extra[i]] = extra[i+1]
	}
	return rawContainer{ID: fmt.Sprintf("c%03d", nextID), Name: "/" + project + "-" + service + "-1", Image: image,
		ImageID: "sha256:img" + service, Status: "running", Labels: l}
}

// composeJSON : services -> (image, build, depends_on), plus une variable d'environnement secrète que rien ne doit
// jamais reprendre.
func composeJSON(project string, svcs map[string][3]string) string {
	m := map[string]any{}
	for name, v := range svcs {
		d := map[string]any{"image": v[0], "environment": map[string]string{"DB_PASSWORD": "hunter2"}}
		if v[1] != "" {
			d["build"] = map[string]string{"context": v[1]}
		}
		if v[2] != "" {
			deps := map[string]any{}
			for _, x := range strings.Split(v[2], ",") {
				deps[x] = map[string]string{"condition": "service_started"}
			}
			d["depends_on"] = deps
		}
		m[name] = d
	}
	b, _ := json.Marshal(map[string]any{"name": project, "services": m})
	return string(b)
}

func names(svcs []*Service) []string {
	var out []string
	for _, s := range svcs {
		out = append(out, s.Name)
	}
	return out
}

func find(t *testing.T, st *Stack, name string) *Service {
	t.Helper()
	for _, s := range st.Services {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("service %s absent de %v", name, names(st.Services))
	return nil
}

func detect(t *testing.T, f *fakeDocker, only map[string]bool) []*Stack {
	t.Helper()
	sts, err := Detect(f, only)
	if err != nil {
		t.Fatal(err)
	}
	// Propriété de sécurité : rien de la sortie de `compose config` hors des champs lus.
	b, _ := json.Marshal(sts)
	if strings.Contains(string(b), "hunter2") {
		t.Fatalf("environnement du compose repris : %s", b)
	}
	return sts
}

// Ordre par dépendances, image cible lue dans le compose (pas celle du conteneur), groupes par image identique,
// base de données reconnue.
func TestDetect_OrderGroupsExclusions(t *testing.T) {
	f := &fakeDocker{
		cons: []rawContainer{
			con("boutique", "web", "/srv/t", "ghcr.io/o/app:main"),
			con("boutique", "migrate", "/srv/t", "ghcr.io/o/app:main"),
			con("boutique", "sync", "/srv/t", "ghcr.io/o/app:main"),
			con("boutique", "db", "/srv/t", "postgres:17"),
		},
		compose: map[string]string{"/srv/t": composeJSON("boutique", map[string][3]string{
			"web":     {"ghcr.io/o/app:v2", "", "migrate"},
			"sync":    {"ghcr.io/o/app:v2", "", "web"},
			"migrate": {"ghcr.io/o/app:v2", "", "db"},
			"db":      {"postgres:17", "", ""},
		})},
	}
	sts := detect(t, f, nil)
	if len(sts) != 1 || sts[0].Name != "boutique" {
		t.Fatalf("piles : %+v", sts)
	}
	st := sts[0]
	if got := names(st.Services); !reflect.DeepEqual(got, []string{"db", "migrate", "web", "sync"}) {
		t.Errorf("ordre %v", got)
	}
	web := find(t, st, "web")
	if web.Image != "ghcr.io/o/app:v2" || !strings.HasPrefix(web.Group, "ghcr.io/o/app:v2|/srv/t|") || web.FullName() != "boutique/web" {
		t.Errorf("web : %+v", web)
	}
	if db := find(t, st, "db"); db.Excluded != "" || !db.Database || db.Group != "" || web.Database {
		t.Errorf("db : %+v", db)
	}
	if len(f.calls) != 4 {
		t.Errorf("un seul compose config par emplacement, un seul inspect d'images : %d appels", len(f.calls))
	}
}

// Projet, fichiers et fichier d'environnement viennent des étiquettes et sont redonnés à compose.
func TestDetect_ComposeArgsFromLabels(t *testing.T) {
	f := &fakeDocker{
		cons: []rawContainer{con("cuisine_kasm", "api", "/srv/kitchen_planner_kasm", "x/api:1",
			LabelFiles, "/srv/kitchen_planner_kasm/compose.yml,/srv/kitchen_planner_kasm/compose.prod.yml",
			LabelEnvFiles, "/srv/env/.env.local")},
		compose: map[string]string{"/srv/kitchen_planner_kasm": composeJSON("cuisine_kasm", map[string][3]string{"api": {"x/api:1", "", ""}})},
	}
	st := detect(t, f, nil)[0]
	want := []string{"docker", "compose", "-p", "cuisine_kasm", "--project-directory", "/srv/kitchen_planner_kasm",
		"-f", "/srv/kitchen_planner_kasm/compose.yml", "-f", "/srv/kitchen_planner_kasm/compose.prod.yml",
		"--env-file", "/srv/env/.env.local", "config", "--format", "json"}
	if got := f.calls[2]; !reflect.DeepEqual(got, want) {
		t.Errorf("commande\n%v\nattendu\n%v", got, want)
	}
	if api := find(t, st, "api"); api.Problem != "" || api.Image != "x/api:1" {
		t.Errorf("api : %+v", api)
	}
}

// Worktrees : le service garde l'emplacement de la majorité de ses conteneurs, signale les autres et n'est pas groupé.
func TestDetect_ContainersFromSeveralDirectories(t *testing.T) {
	f := &fakeDocker{
		cons: []rawContainer{
			con("wine", "server", "/srv/wine-b", "w/app:1"),
			con("wine", "server", "/srv/wine", "w/app:1", LabelNumber, "1"),
			con("wine", "server", "/srv/wine", "w/app:1", LabelNumber, "2"),
			con("wine", "sync", "/srv/wine", "w/app:1"),
		},
		compose: map[string]string{
			"/srv/wine":   composeJSON("wine", map[string][3]string{"server": {"w/app:1", "", ""}, "sync": {"w/app:1", "", ""}}),
			"/srv/wine-b": composeJSON("wine", map[string][3]string{"server": {"w/app:1", "", ""}}),
		},
	}
	st := detect(t, f, nil)[0]
	srv := find(t, st, "server")
	if srv.Location.WorkDir != "/srv/wine" || len(srv.Others) != 1 || srv.Others[0].WorkDir != "/srv/wine-b" || len(srv.Containers) != 2 {
		t.Errorf("server : %+v", srv)
	}
	if srv.Group != "" || find(t, st, "sync").Group != "" {
		t.Error("un service à plusieurs emplacements n'est pas groupé")
	}
}

// Déclaré sans conteneur : ERREUR ; construit localement ou épinglé : exclu ; conteneur ponctuel ignoré ;
// étiquettes incomplètes : problème dit.
func TestDetect_MissingBuiltPinnedOneOffIncomplete(t *testing.T) {
	f := &fakeDocker{
		cons: []rawContainer{
			con("p", "web", "/srv/p", "x/web:1"),
			con("p", "web", "/srv/p", "x/web:1", LabelOneOff, "True"),
			con("p", "front", "/srv/p", "p-front"),
			con("p", "pinned", "/srv/p", "x/pin@sha256:"+strings.Repeat("a", 64)),
			con("p", "odd", "", "x/odd:1"),
		},
		compose: map[string]string{"/srv/p": composeJSON("p", map[string][3]string{
			"web":    {"x/web:1", "", ""},
			"front":  {"p-front", ".", ""},
			"pinned": {"x/pin@sha256:" + strings.Repeat("a", 64), "", ""},
			"worker": {"x/worker:1", "", "web"},
			"tool":   {"", "./tool", ""},
		})},
	}
	st := detect(t, f, nil)[0]
	if w := find(t, st, "web"); len(w.Containers) != 1 {
		t.Errorf("conteneur ponctuel compté : %+v", w.Containers)
	}
	if s := find(t, st, "worker"); !strings.Contains(s.Problem, "aucun conteneur") || s.Location.WorkDir != "/srv/p" {
		t.Errorf("worker : %+v", s)
	}
	if s := find(t, st, "front"); !strings.Contains(s.Excluded, "construite sur ce serveur") {
		t.Errorf("front : %+v", s)
	}
	if s := find(t, st, "tool"); !strings.Contains(s.Excluded, "construite sur ce serveur") || s.Problem != "" {
		t.Errorf("tool (construit, sans conteneur : exclu, pas d'erreur) : %+v", s)
	}
	if s := find(t, st, "pinned"); !strings.Contains(s.Excluded, "épinglée") {
		t.Errorf("pinned : %+v", s)
	}
	if s := find(t, st, "odd"); !strings.Contains(s.Problem, "dossier ou fichiers compose inconnus") {
		t.Errorf("odd : %+v", s)
	}
}

// compose illisible : problème du service, dernière ligne de stderr seulement ; projet différent : dit.
func TestDetect_ComposeFailures(t *testing.T) {
	f := &fakeDocker{
		cons:    []rawContainer{con("a", "web", "/srv/a", "x/a:1"), con("b", "web", "/srv/b", "x/b:1")},
		compose: map[string]string{"/srv/a": "", "/srv/b": composeJSON("autre", map[string][3]string{"web": {"x/b:1", "", ""}})},
		errs:    map[string]string{"/srv/a": "warning: The \"DB_PASSWORD\" variable is not set\nopen /srv/a/.env: no such file or directory\n"},
	}
	sts := detect(t, f, nil)
	a := find(t, sts[0], "web")
	if a.Problem != "docker compose config a échoué : open /srv/a/.env: no such file or directory" {
		t.Errorf("a : %q", a.Problem)
	}
	if b := find(t, sts[1], "web"); !strings.Contains(b.Problem, "correspond au projet autre, et non b") {
		t.Errorf("b : %q", b.Problem)
	}
}

func TestDetect_OnlySelectedStacksAreRead(t *testing.T) {
	f := &fakeDocker{
		cons:    []rawContainer{con("a", "web", "/srv/a", "x/a:1"), con("b", "web", "/srv/b", "x/b:1")},
		compose: map[string]string{"/srv/a": composeJSON("a", map[string][3]string{"web": {"x/a:1", "", ""}})},
	}
	sts := detect(t, f, map[string]bool{"a": true})
	if len(sts) != 1 || sts[0].Name != "a" {
		t.Fatalf("%+v", sts)
	}
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c, " "), "/srv/b") {
			t.Error("pile non suivie lue")
		}
	}
	if p, _ := Projects(f); !reflect.DeepEqual(p, []string{"a", "b"}) {
		t.Errorf("projets %v", p)
	}
}

func TestOrder_CycleAndUnknownDependency(t *testing.T) {
	svcs := map[string]*Service{
		"a": {Name: "a", DependsOn: []string{"b"}},
		"b": {Name: "b", DependsOn: []string{"a"}},
		"c": {Name: "c", DependsOn: []string{"absent", "c"}},
	}
	got, problem := order(svcs)
	if !reflect.DeepEqual(names(got), []string{"c", "a", "b"}) || !strings.Contains(problem, "circulaires entre a, b") {
		t.Errorf("%v %q", names(got), problem)
	}
}

func TestDependsOnFallsBackToLabel(t *testing.T) {
	if got := dependsOnLabel("db:service_healthy:false,cache:service_started:true"); !reflect.DeepEqual(got, []string{"cache", "db"}) {
		t.Errorf("%v", got)
	}
	if got := dependsOn(json.RawMessage(`["b","a"]`)); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("forme liste : %v", got)
	}
}

func TestRoleExclusion(t *testing.T) {
	cases := map[string]bool{
		"nicholas-fedor/watchtower:latest": true, "wollomatic/socket-proxy:1": false, "tecnativa/docker-socket-proxy:v0.4.1": false,
		"traefik:v3.6": false, "ghcr.io/o/postgres-backup:1": false, "x/redisinsight:1": false,
	}
	for img, want := range cases {
		if got := exclusion(img, false) != ""; got != want {
			t.Errorf("%s : exclu=%v, attendu %v", img, got, want)
		}
	}
}

// ── Traefik ────────────────────────────────────────────────────────────────

func traefikInspect(args []string, wd string, mounts ...mount) string {
	b, _ := json.Marshal(map[string]any{"args": args, "wd": wd, "mounts": mounts})
	return string(b)
}

func TestTraefik_ConfigFileArgumentTranslatedByMount(t *testing.T) {
	f := &fakeDocker{inspect: map[string]string{
		"t1": traefikInspect([]string{"--configFile=/etc/traefik/traefik.yml"}, "",
			mount{"bind", "/srv/traefik/conf", "/etc/traefik"}, mount{"bind", "/srv/traefik/logs", "/logs"}),
		"t2": traefikInspect([]string{"--CONFIGFILE", "conf/t.toml"}, "/app", mount{"volume", "/var/lib/docker/volumes/v/_data", "/app/conf"}),
		"t3": traefikInspect([]string{"-configfile=/etc/traefik/traefik.yml"}, "", mount{"bind", "/srv/one.yml", "/etc/traefik/traefik.yml"}),
		"t4": traefikInspect([]string{"--configFile=/baked/traefik.yml"}, "", mount{"bind", "/srv/x", "/etc/traefik"}),
	}}
	cases := map[string]string{
		"t1": "/srv/traefik/conf/traefik.yml",
		"t2": "/var/lib/docker/volumes/v/_data/t.toml",
		"t3": "/srv/one.yml",
	}
	for id, want := range cases {
		if got := Traefik(f, id, ""); got.ConfigFile != want || !strings.Contains(got.Source, "argument --configFile") {
			t.Errorf("%s : %+v, attendu %s", id, got, want)
		}
	}
	if got := Traefik(f, "t4", ""); got.ConfigFile != "" || !strings.Contains(got.Problem, "hors de tout montage") {
		t.Errorf("t4 : %+v", got)
	}
}

func TestTraefik_DefaultLocationsAndArgPlugins(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "srv/conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "srv/conf/traefik.yaml"), []byte("x: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeDocker{inspect: map[string]string{
		"d1": traefikInspect(nil, "", mount{"bind", "/srv/conf", "/etc/traefik"}),
		"d2": traefikInspect([]string{"--experimental.plugins.Bouncer.moduleName=github.com/o/bouncer",
			"--EXPERIMENTAL.PLUGINS.bouncer.VERSION=v1.8.1", "--experimental.plugins.half.modulename=github.com/o/half",
			"--providers.x.token=SECRET"}, "", mount{"bind", "/srv/nothing", "/etc/traefik"}),
		"d3": traefikInspect(nil, ""),
	}}
	if got := Traefik(f, "d1", root); got.ConfigFile != "/srv/conf/traefik.yaml" || !strings.Contains(got.Source, "emplacement par défaut") {
		t.Errorf("d1 : %+v", got)
	}
	got := Traefik(f, "d2", root)
	want := []traefik.Plugin{{Name: "Bouncer", ModuleName: "github.com/o/bouncer", Version: "v1.8.1"}}
	if !reflect.DeepEqual(got.ArgPlugins, want) || got.ConfigFile != "" || got.Problem != "" {
		t.Errorf("d2 : %+v", got)
	}
	if b, _ := json.Marshal(got); strings.Contains(string(b), "SECRET") {
		t.Error("argument repris")
	}
	if got := Traefik(f, "d3", root); !strings.Contains(got.Problem, "introuvable") {
		t.Errorf("d3 : %+v", got)
	}
}

func TestIsTraefik(t *testing.T) {
	for img, want := range map[string]bool{"traefik:v3.6": true, "docker.io/library/traefik@sha256:x": true,
		"ghcr.io/o/traefik-plugin:1": false, "Traefik": true, "x/traefik-forward-auth:2": false} {
		if IsTraefik(img) != want {
			t.Errorf("%s", img)
		}
	}
}

// Montages imbriqués : le plus précis gagne ; /etc/traefik ne couvre pas /etc/traefik2.
func TestTraefik_MostPreciseMountAndPrefixBoundary(t *testing.T) {
	mounts := []mount{{"bind", "/srv/etc", "/etc"}, {"bind", "/srv/conf", "/etc/traefik"}, {"bind", "/srv/other", "/etc/traefik2"}}
	cases := map[string]string{
		"/etc/traefik/traefik.yml":  "/srv/conf/traefik.yml",
		"/etc/traefik2/traefik.yml": "/srv/other/traefik.yml",
		"/etc/hosts":                "/srv/etc/hosts",
	}
	for in, want := range cases {
		if got, ok := hostPath(mounts, in); !ok || got != want {
			t.Errorf("%s : %s, attendu %s", in, got, want)
		}
	}
	if got, ok := hostPath([]mount{{"bind", "/srv/conf", "/etc/traefik"}}, "/etc/traefik2/t.yml"); ok {
		t.Errorf("préfixe sans limite de dossier : %s", got)
	}
	if _, ok := hostPath([]mount{{"tmpfs", "", "/etc/traefik"}}, "/etc/traefik/t.yml"); ok {
		t.Error("tmpfs : rien sur l'hôte")
	}
}

// Image absente des registres : exclue ; même image créée avec d'autres fichiers : deux groupes distincts.
func TestDetect_LocalImageExcludedAndGroupsSplitByLocation(t *testing.T) {
	two := "/srv/t/compose.yml,/srv/t/compose.web.yml"
	f := &fakeDocker{
		cons: []rawContainer{
			con("t", "web", "/srv/t", "o/app:1", LabelFiles, two),
			con("t", "admin", "/srv/t", "o/app:1", LabelFiles, two),
			con("t", "sync", "/srv/t", "o/app:1"),
			con("t", "egress", "/srv/t", "o/app:1"),
			con("t", "server", "/srv/t", "wine-server:local"),
		},
		compose: map[string]string{"/srv/t": composeJSON("t", map[string][3]string{
			"web": {"o/app:1", "", ""}, "admin": {"o/app:1", "", ""}, "sync": {"o/app:1", "", ""}, "egress": {"o/app:1", "", ""},
			"server": {"wine-server:local", "", ""},
		})},
		local: map[string]bool{"sha256:imgserver": true},
	}
	st := detect(t, f, nil)[0]
	if s := find(t, st, "server"); !strings.Contains(s.Excluded, "absente des registres") {
		t.Errorf("server : %+v", s)
	}
	web, admin, sync, egress := find(t, st, "web"), find(t, st, "admin"), find(t, st, "sync"), find(t, st, "egress")
	if web.Group == "" || web.Group != admin.Group || sync.Group == "" || sync.Group != egress.Group || web.Group == sync.Group {
		t.Errorf("groupes : web=%q admin=%q sync=%q egress=%q", web.Group, admin.Group, sync.Group, egress.Group)
	}
	f.imgFail = true
	for _, s := range detect(t, f, nil)[0].Services {
		if strings.Contains(s.Excluded, "absente des registres") {
			t.Error("inspect en échec : rien n'est exclu")
		}
	}
}

// L'image du conteneur a été supprimée : une image absente ne bloque pas les autres, et l'image désignée par le compose
// tranche.
func TestDetect_LocalImageWhenContainerImageIsGone(t *testing.T) {
	f := &fakeDocker{
		cons: []rawContainer{con("w", "server", "/srv/w", "w/server:local"), con("w", "other", "/srv/w", "x/o:1"),
			con("w", "api", "/srv/w", "x/api:1")},
		compose: map[string]string{"/srv/w": composeJSON("w", map[string][3]string{
			"server": {"w/server:local", "", ""}, "other": {"x/o:1", "", ""}, "api": {"x/api:1", "", ""}})},
		local: map[string]bool{"sha256:imgother": true},
		gone:  map[string]bool{"sha256:imgserver": true, "sha256:imgapi": true},
		refs:  map[string]string{"w/server:local": "0"},
	}
	st := detect(t, f, nil)[0]
	if s := find(t, st, "server"); !strings.Contains(s.Excluded, "absente des registres") {
		t.Errorf("server (image du compose locale) : %+v", s)
	}
	if s := find(t, st, "other"); !strings.Contains(s.Excluded, "absente des registres") {
		t.Errorf("other (décrit malgré l'absence d'une autre image) : %+v", s)
	}
	if s := find(t, st, "api"); s.Excluded != "" {
		t.Errorf("api (image introuvable partout : pas d'exclusion) : %+v", s)
	}
}
