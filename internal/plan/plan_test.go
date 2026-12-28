package plan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/tomlmini"
	"github.com/Bloopps/dockbump/internal/traefik"
)

func choices(t *testing.T, text string) *config.Choices {
	t.Helper()
	doc, err := tomlmini.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.ParseChoices(doc)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func svc(stack, name, image string) *stacks.Service {
	return &stacks.Service{Stack: stack, Name: name, Image: image,
		Location:   stacks.Location{WorkDir: "/srv/" + stack, Files: []string{"/srv/" + stack + "/compose.yml"}, EnvFiles: []string{"/srv/" + stack + "/.env"}},
		Containers: []stacks.Container{{ID: stack + "-" + name + "-id", Name: stack + "-" + name + "-1"}}}
}

func world() []*stacks.Stack {
	web, worker := svc("app", "web", "ghcr.io/acme/app:1"), svc("app", "worker", "ghcr.io/acme/app:1")
	web.Group, worker.Group = "g1", "g1"
	db := svc("app", "db", "postgres:17")
	db.Excluded = "base de données : écartée d'office"
	proxy := svc("edge", "traefik", "traefik:v3.6")
	return []*stacks.Stack{
		{Name: "app", Services: []*stacks.Service{db, web, worker, svc("app", "cron", "alpine:3")}},
		{Name: "edge", Services: []*stacks.Service{proxy}},
		{Name: "other", Services: []*stacks.Service{svc("other", "x", "nginx")}},
	}
}

func names(l []*config.Service) []string {
	out := []string{}
	for _, s := range l {
		out = append(out, s.Name)
	}
	return out
}

func TestBuildFollowsEveryServiceOfAFollowedStackOnly(t *testing.T) {
	ch := choices(t, "delai = \"2d\"\n[app]\nmode = \"auto\"\nignorer = [\"cron\"]\ndepot = \"acme/app\"\n[app.worker]\nnotes = false\n[edge]\nmode = \"manual\"\n")
	res := Build(ch, world(), func(id string) stacks.TraefikInfo {
		if id != "edge-traefik-id" {
			t.Fatalf("Traefik lu sur %s", id)
		}
		return stacks.TraefikInfo{ConfigFile: "/srv/edge/traefik.yml", ArgPlugins: []traefik.Plugin{{Name: "p", ModuleName: "github.com/a/b", Version: "v1"}}}
	})
	if got := names(res.Services); !reflect.DeepEqual(got, []string{"app/web", "app/worker", "edge/traefik"}) {
		t.Fatalf("services suivis : %v", got)
	}
	want := []Skip{{"app/db", "base de données : écartée d'office"}, {"app/cron", "choisi dans les réglages"}}
	if !reflect.DeepEqual(res.Skipped, want) {
		t.Fatalf("écartés : %+v", res.Skipped)
	}
	if len(res.Problems) != 0 {
		t.Fatalf("problèmes : %+v", res.Problems)
	}
	web, worker, proxy := res.Services[0], res.Services[1], res.Services[2]
	if web.Mode != "auto" || worker.Mode != "auto" || proxy.Mode != "manual" || web.Problem != "" || worker.Problem != "" {
		t.Fatalf("modes : %s %s %s", web.Mode, worker.Mode, proxy.Mode)
	}
	if web.Cooldown != 2*86400 || web.Stack != "app" || web.Project != "app" || web.Service != "web" || web.ComposeDir != "/srv/app" {
		t.Fatalf("web : %+v", web)
	}
	if !reflect.DeepEqual(web.ComposeFiles, []string{"/srv/app/compose.yml"}) || !reflect.DeepEqual(web.EnvFiles, []string{"/srv/app/.env"}) {
		t.Fatalf("emplacement : %v %v", web.ComposeFiles, web.EnvFiles)
	}
	if web.Group != "app/web+worker" || worker.Group != web.Group || proxy.Group != "" {
		t.Fatalf("groupes : %q %q %q", web.Group, worker.Group, proxy.Group)
	}
	if !reflect.DeepEqual(web.Advisories, []string{"acme/app"}) || len(proxy.Advisories) != 0 {
		t.Fatalf("depot : %v %v", web.Advisories, proxy.Advisories)
	}
	if !web.Cleanup || !web.ReleaseNotes || worker.ReleaseNotes {
		t.Fatal("défauts : ancienne image retirée, notes de release activées")
	}
	if proxy.TraefikConfig != "/srv/edge/traefik.yml" || len(proxy.TraefikPlugins) != 1 || web.TraefikConfig != "" {
		t.Fatalf("Traefik : %q %v", proxy.TraefikConfig, proxy.TraefikPlugins)
	}
	if got := res.Stacks["app"]; !reflect.DeepEqual(got.Services, []string{"web", "worker"}) || got.Location.WorkDir != "/srv/app" {
		t.Fatalf("pile vue : %+v", got)
	}
	if _, ok := res.Stacks["other"]; ok {
		t.Fatal("une pile non suivie n'est pas retenue")
	}
}

func TestBuildProblems(t *testing.T) {
	ch := choices(t, "[gone]\n[app]\n[app.nope]\nmode = \"manual\"\n[edge]\n")
	det := world()
	det[1].Problem = "ordre impossible : cycle"
	det[0].Services[1].Problem = "fichier compose illisible"
	det[0].Services[3].Location = stacks.Location{}
	res := Build(ch, det, nil)
	got := map[string]string{}
	for _, p := range res.Problems {
		got[p.Name] = p.Reason
	}
	if !strings.Contains(got["gone"], "application introuvable") || !strings.Contains(got["edge"], "cycle") ||
		!strings.Contains(got["app/nope"], "pas de service nope. Ses services : db, web, worker, cron") || len(got) != 3 {
		t.Fatalf("problèmes : %+v", res.Problems)
	}
	byName := map[string]*config.Service{}
	for _, s := range res.Services {
		byName[s.Name] = s
	}
	if byName["app/web"].Problem != "fichier compose illisible" || byName["app/cron"].Problem != "dossier de l'application inconnu" || byName["app/worker"].Problem != "" {
		t.Fatalf("problèmes de service : %q %q", byName["app/web"].Problem, byName["app/cron"].Problem)
	}
	if byName["edge/traefik"] == nil {
		t.Fatal("un problème de pile n'empêche pas de suivre ses services (le cœur refuse ceux en erreur)")
	}
}

func TestBuildNotesIgnoreIsCompiled(t *testing.T) {
	ch := choices(t, "[edge]\nnotes_ignorer = [\"^chore\"]\nnotes = false\ngarder_ancienne_image = true\n")
	res := Build(ch, world(), nil)
	s := res.Services[0]
	if len(s.IgnoreRE) != 1 || !s.IgnoreRE[0].MatchString("chore: x") || s.ReleaseNotes || s.Cleanup {
		t.Fatalf("service : %+v", s)
	}
}

func TestBuildRefusesAGroupWithDifferentSettings(t *testing.T) {
	res := Build(choices(t, "[app]\n[app.worker]\nmode = \"manual\"\n"), world(), nil)
	for _, s := range res.Services {
		if s.Name == "app/web" || s.Name == "app/worker" {
			if !strings.Contains(s.Problem, "web, worker utilisent la même image") || !strings.Contains(s.Problem, "[app]") {
				t.Fatalf("%s : %q", s.Name, s.Problem)
			}
		}
	}
	// mêmes réglages écrits par service : accepté
	res = Build(choices(t, "[app]\n[app.worker]\nmode = \"manual\"\n[app.web]\nmode = \"manual\"\n"), world(), nil)
	for _, s := range res.Services {
		if s.Problem != "" {
			t.Fatalf("%s : %q", s.Name, s.Problem)
		}
	}
	// un réglage qui ne compte pas pour le groupe (notes) peut différer
	res = Build(choices(t, "[app]\n[app.worker]\nnotes = false\n"), world(), nil)
	for _, s := range res.Services {
		if s.Problem != "" {
			t.Fatalf("%s : %q", s.Name, s.Problem)
		}
	}
}

// Le mode des plugins Traefik : le réglage « plugins », à défaut le mode du service.
// Sans « plugins » : jamais auto (installation automatique demandée explicitement), manual si le service l'est.
func TestBuildPluginsModeIsNeverAutoUnlessWritten(t *testing.T) {
	res := Build(choices(t, "[edge]\nmode = \"notify\"\nplugins = \"auto\"\n[app]\nmode = \"manual\"\n"), world(), nil)
	for _, s := range res.Services {
		want := map[string]string{"edge/traefik": "auto", "app/web": "manual", "app/worker": "manual", "app/cron": "manual"}[s.Name]
		if s.PluginsMode != want {
			t.Errorf("%s : plugins %q, attendu %q (mode %q)", s.Name, s.PluginsMode, want, s.Mode)
		}
	}
}

func TestBuildPluginsModeOfAnAutoServiceIsNotify(t *testing.T) {
	res := Build(choices(t, "[edge]\nmode = \"auto\"\n[app]\nmode = \"notify\"\n"), world(), nil)
	for _, s := range res.Services {
		if s.PluginsMode != "notify" {
			t.Errorf("%s : plugins %q, attendu notify (mode %q)", s.Name, s.PluginsMode, s.Mode)
		}
	}
}

// « auto » écrit pour la pile ne vaut pas pour sa base : elle prévient, sauf réglage à son nom.
func TestADatabaseIsInstalledOnlyWhenAskedForItself(t *testing.T) {
	db := svc("app", "db", "postgres:17")
	db.Database = true
	st := []*stacks.Stack{{Name: "app", Services: []*stacks.Service{db, svc("app", "web", "ghcr.io/acme/app:1")}}}
	for text, want := range map[string]string{
		"[app]\nmode = \"auto\"\n":                              "notify",
		"[app]\nmode = \"auto\"\n[app.db]\ndelai = \"7d\"\n":    "notify",
		"[app]\nmode = \"auto\"\n[app.db]\nmode = \"auto\"\n":   "auto",
		"[app]\nmode = \"notify\"\n[app.db]\nmode = \"auto\"\n": "auto",
		"[app]\nmode = \"manual\"\n":                            "manual",
		"[app]\n":                                               "notify",
	} {
		res := Build(choices(t, text), st, nil)
		if len(res.Services) != 2 || !res.Services[0].Database || res.Services[1].Database || res.Services[0].Mode != want {
			t.Errorf("%q : mode %q, attendu %q", text, res.Services[0].Mode, want)
		}
		if strings.HasPrefix(text, "[app]\nmode = \"auto\"") && res.Services[1].Mode != "auto" {
			t.Errorf("%q : l'application reste en auto", text)
		}
	}
}
