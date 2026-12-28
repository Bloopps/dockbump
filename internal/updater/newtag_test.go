package updater

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/page"
)

// ntSetup : un service « web » à jour dont le compose suit `tag`, en version `version` ; `releases` sont celles de son dépôt et
// `published` les étiquettes que le registre connaît, avec la version que chacune donne.
func ntSetup(t *testing.T, tag, version string, releases []string, published map[string]string) (*env, []M) {
	t.Helper()
	b := newBase(t)
	dir := filepath.Join(t.TempDir(), "web")
	b.ok(os.Mkdir(dir, 0o755) == nil)
	b.world.Add("web/app", dir, "app", "example.org/app:"+tag, 1, fakeworld.WithVersion(version))
	b.world.Registry["example.org/app:"+tag] = manifest(1)
	b.vers = map[string]string{}
	n := 10
	for tg, v := range published {
		n++
		b.world.Registry["example.org/app:"+tg] = manifest(n)
		if v != "" {
			b.vers["example.org/app:"+tg+"@"+dg(n)] = v
		}
	}
	b.gh["example/app"] = ghReply{200, []any{}, "e"}
	rels := make([]M, len(releases))
	for i, tg := range releases {
		rels[i] = release(b.clock, tg, "")
	}
	b.releasesOf("example/app", "r", rels...)
	b.write(filepath.Join(dir, "docker-compose.yml"), "services:\n  app:\n    image: example.org/app:"+tag+"\n")
	return b, []M{svcN("web/app", dir, "app", M{"stack": "web", "compose_files": []string{"docker-compose.yml"}, "mode": "notify",
		"advisories": []string{"example/app"}, "release_notes": true})}
}

func (b *env) write(path, content string) {
	b.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func dirOf(services []M) string { return services[0]["compose_dir"].(string) }

// swapSeen : le tag à changer que montre la page (nil : elle ne propose rien).
func (b *env) swapSeen(services []M) *page.Swap {
	b.t.Helper()
	a := appNamed(b.t, b.snap(b.mkPage(services), false), "web")
	if a.Sheet == nil {
		return nil
	}
	return a.Sheet.Swap
}

// La page dit quoi écrire, où, et quoi lancer : le tag tel que le registre le connaît, pas la version remise en forme.
func TestNewTag_ThePageSaysWhatToWriteWhereAndWhatToRun(t *testing.T) {
	b, list := ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, map[string]string{"v1.8.3": "v1.8.3"})
	s := b.snap(b.mkPage(list), false)
	b.voit(s, "web", `
		new | 1.8.1 → 1.8.3 | Tag à changer
		~ Changer le tag dans docker-compose.yml : v1.8.1 -> v1.8.3 ; cd `+dirOf(list)+` && sudo docker compose up -d app
		Notes : 1.8.3<example/app/releases/tag/v1.8.3>`)

	// l'image n'a pas le « v » de sa release
	b, list = ntSetup(t, "3.9.0", "3.9.0", []string{"v3.10.0", "v3.9.0"}, map[string]string{"3.10.0": "3.10.0"})
	b.eq(b.swapSeen(list).To, "3.10.0")
	// et l'inverse
	b, list = ntSetup(t, "3.9.0", "3.9.0", []string{"3.10.0", "3.9.0"}, map[string]string{"v3.10.0": "v3.10.0"})
	b.eq(b.swapSeen(list).To, "v3.10.0")
}

// « 8 » devient « 9 », qui donne la dernière 9 : la page annonce la version qui sera vraiment installée.
func TestNewTag_ABranchTagAnnouncesTheVersionItReallyGives(t *testing.T) {
	b, list := ntSetup(t, "8", "8.1.13", []string{"9.2.2", "9.1.2", "8.1.13"}, map[string]string{"9": "9.2.2"})
	b.gh["example/app"] = ghReply{200, []any{fixedIn(b, "high", "9.1.2")}, "e"}
	s := b.snap(b.mkPage(list), false)
	b.voit(s, "web", `
		grave | 8.1.13 → 9.2.2 | Corrige !1 faille grave! · version majeure
		~ Changer le tag dans docker-compose.yml : 8 -> 9 ; cd `+dirOf(list)+` && sudo docker compose up -d app
		Faille : 9.1.2 : high/`+ghsaA+`
		Notes : 9.2.2<example/app/releases/tag/9.2.2>`)

	// la branche existe, mais n'a pas encore la version qui corrige, ou sa version est illisible : 9 n'est dit nulle part
	for _, given := range []string{"9.1.1", ""} {
		b, list = ntSetup(t, "8", "8.1.13", []string{"9.1.2", "8.1.13"}, map[string]string{"9": given})
		b.gh["example/app"] = ghReply{200, []any{fixedIn(b, "high", "9.1.2")}, "e"}
		b.voit(b.snap(b.mkPage(list), false), "web", `
			grave | 8.1.13 → 9.1.2 | Corrige !1 faille grave! · version majeure
			À faire : changer le tag [8] dans le compose
			Faille : 9.1.2 : high/`+ghsaA+`
			Notes : 9.1.2<example/app/releases/tag/9.1.2>`)
	}
}

// Rien de sûr : la page dit que le tag est à changer, sans jamais inventer le nouveau.
func TestNewTag_ATagTheRegistryDoesNotKnowIsNeverProposed(t *testing.T) {
	want := `
		new | 1.8.1 → 1.8.3 | Tag à changer
		À faire : changer le tag [v1.8.1] dans le compose
		Notes : 1.8.3<example/app/releases/tag/v1.8.3>`
	b, list := ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, nil)
	b.voit(b.snap(b.mkPage(list), false), "web", want)
	b.eq(b.digCalls, []string{"example.org/app:v1.8.3", "example.org/app:1.8.3"})

	b, list = ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, map[string]string{"v1.8.3": "v1.8.3"})
	b.tagErr = errors.New("registre en panne")
	b.voit(b.snap(b.mkPage(list), false), "web", want)
}

// Un dépôt aux milliers d'étiquettes : la recherche générale ne trouve pas la version, l'étiquette complète la prouve.
func TestNewTag_TheFullTagProvesTheVersionOfABranchTag(t *testing.T) {
	b, list := ntSetup(t, "v3", "v3.4.3", []string{"v4.0.1", "v3.4.3"}, map[string]string{"v4": ""})
	b.world.Registry["example.org/app:v4.0.1"] = b.world.Registry["example.org/app:v4"]
	b.in(`"t": "v4"`, dump(appNamed(t, b.snap(b.mkPage(list), false), "web")))
	// une autre empreinte : v4 n'est pas encore la 4.0.1
	b, list = ntSetup(t, "v3", "v3.4.3", []string{"v4.0.1", "v3.4.3"}, map[string]string{"v4": ""})
	b.world.Registry["example.org/app:v4.0.1"] = manifest(99)
	b.notIn(`"t": "v4"`, dump(appNamed(t, b.snap(b.mkPage(list), false), "web")))
}

func TestNewTag_AMajorReleaseIsSaidWithTheTagThatGivesIt(t *testing.T) {
	b, list := ntSetup(t, "v3", "v3.4.3", []string{"v4.0.1", "v3.4.3"}, map[string]string{"v4": "v4.0.1"})
	day := dayMonth(b.clock.t - 3600)
	b.voit(b.snap(b.mkPage(list), false), "web", `
		ok | 3.4.3 | Version majeure 4.0.1 · sortie le `+day+`
		Majeure : 4.0.1<example/app/releases/tag/v4.0.1>, avec le tag [v4]
		Tag : [v3]`)
}

// Un tag donné par une variable qui existe déjà : la page la trouve seule, et ne montre rien d'autre de son fichier.
func TestNewTag_AnExistingVariableIsFoundWithoutAskingAnything(t *testing.T) {
	setup := func(raw, dotenv string) (*env, []M) {
		b, list := ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, map[string]string{"v1.8.3": "v1.8.3"})
		b.world.Raw = map[string]map[string]string{dirOf(list): {"app": raw}}
		b.write(filepath.Join(dirOf(list), "docker-compose.yml"), "services:\n  app:\n    image: "+raw+"\n")
		if dotenv != "" {
			b.write(filepath.Join(dirOf(list), ".env"), dotenv)
		}
		return b, list
	}
	for _, c := range []struct{ raw, env, label, from, to string }{
		{"example.org/app:${APP_VERSION:-latest}", "DB_PASSWORD=hunter2\nAPP_VERSION=v1.8.1\n", "Changer APP_VERSION dans .env", "v1.8.1", "v1.8.3"},
		{"example.org/app:$APP_VERSION", "export APP_VERSION = \"v1.8.1\" # la bonne\n", "Changer APP_VERSION dans .env", "v1.8.1", "v1.8.3"},
		{"example.org/app:v${APP_VERSION}", "APP_VERSION=1.8.1\n", "Changer APP_VERSION dans .env", "1.8.1", "1.8.3"},                // la valeur à écrire, pas le tag
		{"example.org/app:${APP_VERSION:-v1.8.1}", "AUTRE=1\n", "Changer le tag dans docker-compose.yml", "v1.8.1", "v1.8.3"},        // rien ne la définit : c'est le compose qui change
		{"example.org/app:${APP_VERSION}", "APP_VERSION=v0.0.1\n", "Changer APP_VERSION", "v1.8.1", "v1.8.3"},                        // donnée ailleurs : le fichier n'est pas nommé
		{"${APP_IMAGE}", "APP_IMAGE=example.org/app:v1.8.1\n", "Changer le tag", "v1.8.1", "v1.8.3"},                                 // trop particulier : ni variable ni fichier
		{"example.org/app:${A}${B}", "A=v1\nB=.8.1\n", "Changer le tag", "v1.8.1", "v1.8.3"},                                         // deux variables : pareil
		{"example.org/app:${APP_VERSION:?à définir}", "APP_VERSION='v1.8.1'\n", "Changer APP_VERSION dans .env", "v1.8.1", "v1.8.3"}, // variable obligatoire
	} {
		b, list := setup(c.raw, c.env)
		w := b.swapSeen(list)
		if w == nil {
			t.Errorf("%s : rien n'est proposé", c.raw)
			continue
		}
		b.eq([]string{w.Label, w.From, w.To}, []string{c.label, c.from, c.to}, c.raw)
		data, _ := os.ReadFile(filepath.Join(b.pageDir(), page.File))
		b.notIn("hunter2", string(data), "un secret de .env dans l'instantané")
		b.notIn("hunter2", b.logtext(), "un secret de .env dans le journal")
	}
}

// Plusieurs services partagent la variable : la commande les recrée ensemble, et aucun autre.
func TestNewTag_ServicesThatShareTheVariableAreRecreatedTogether(t *testing.T) {
	b, list := ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, map[string]string{"v1.8.3": "v1.8.3"})
	dir := dirOf(list)
	b.world.Add("web/worker", dir, "worker", "example.org/worker:v1.8.1", 2, fakeworld.WithVersion("v1.8.1"))
	b.world.Registry["example.org/worker:v1.8.1"] = manifest(2)
	b.world.Add("web/cache", dir, "cache", "example.org/cache:7", 3, fakeworld.WithVersion("7.0.1"))
	b.world.Registry["example.org/cache:7"] = manifest(3)
	b.world.Raw = map[string]map[string]string{dir: {"app": "example.org/app:${V}", "worker": "example.org/worker:${V}", "cache": "example.org/cache:${V_CACHE}"}}
	b.write(filepath.Join(dir, ".env"), "V=v1.8.1\nV_CACHE=7\n")
	more := func(name string) M {
		return svcN("web/"+name, dir, name, M{"stack": "web", "compose_files": []string{"docker-compose.yml"}, "mode": "notify"})
	}
	a := appNamed(t, b.snap(b.mkPage(append(list, more("worker"), more("cache"))), false), "web")
	var got *page.Swap
	for _, i := range a.Sheet.Items {
		if i.Swap != nil {
			got = i.Swap
		}
	}
	if got == nil {
		got = a.Sheet.Swap
	}
	b.ok(got != nil && strings.HasSuffix(got.Cmd, " up -d app worker"), "commande : ", got.Cmd)
}

// La forme courte n'est montrée que si elle désigne exactement les mêmes fichiers et le même projet.
func TestNewTag_TheShortCommandIsShownOnlyWhenItMeansTheSameThing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My App")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := func(n string) string { return filepath.Join(dir, n) }
	touch := func(n string) {
		if err := os.WriteFile(file(n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	touch("docker-compose.yml")
	svc := func(project string, env []string, files ...string) *config.Service {
		return &config.Service{ComposeDir: dir, Project: project, ComposeFiles: files, EnvFiles: env}
	}
	usual := svc("myapp", nil, file("docker-compose.yml"))
	short := "cd '" + dir + "' && sudo docker compose up -d a"
	if got := shownCompose(usual, "up", "-d", "a"); got != short {
		t.Errorf("obtenu %s", got)
	}
	if got := shownCompose(svc("myapp", []string{file(".env")}, file("docker-compose.yml")), "up", "-d", "a"); got != short {
		t.Errorf("le .env du dossier est pris d'office : %s", got)
	}
	for why, s := range map[string]*config.Service{
		"autre projet":            svc("prod", nil, file("docker-compose.yml")),
		"deux fichiers":           svc("myapp", nil, file("docker-compose.yml"), file("prod.yml")),
		"autre nom":               svc("myapp", nil, file("prod.yml")),
		"fichier d'un autre lieu": svc("myapp", nil, "/ailleurs/docker-compose.yml"),
		"autre environnement":     svc("myapp", []string{file("prod.env")}, file("docker-compose.yml")),
	} {
		if got := shownCompose(s, "up", "-d", "a"); !strings.HasPrefix(got, "sudo docker compose -p ") {
			t.Errorf("%s : %s", why, got)
		}
	}
	touch("docker-compose.override.yml")
	if plainCompose(usual) {
		t.Error("un fichier override s'ajouterait")
	}
	os.Remove(file("docker-compose.override.yml"))
	touch("compose.yaml")
	if plainCompose(usual) {
		t.Error("Compose prendrait compose.yaml")
	}
}
