package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/state"
)

const ownerFile = "# mes choix\ndelai = \"3d\"\n\n# la boutique\n[app]\nmode = \"auto\"\n\n[app.web]\nfenetre = \"02:00-05:00\"\n\n[edge]\n"

func (r *rig) backups() []string {
	b, _ := filepath.Glob(r.cfg + ".bak-*")
	return b
}

func TestListShowsFollowedStacksWithEffectiveSettingsAndSources(t *testing.T) {
	r := newRig(t, ownerFile)
	r.traefik["edge-traefik-id"] = stacks.TraefikInfo{ConfigFile: "/srv/edge/traefik.yml"}
	st := r.state()
	st.Repos = map[string]*state.Repo{"app/web": {Repo: "acme/app", Level: "certain", Source: "étiquette OCI source"}}
	st.Holds = []string{"edge"}
	st.Errors = map[string]string{"app/web": "pull refusé"}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if code := r.run("list"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("Applications suivies : 2\n  app : Installer automatiquement · 1 service, 1 non suivi\n    ✗ web : pull refusé\n  edge : Prévenir · en pause · 1 service\n")
	r.mustNot("ghcr.io/acme/app") // l'image et le dépôt : avec --details
	r.mustNot("other")
	if len(r.detected) != 1 || r.detected[0]["other"] {
		t.Fatalf("list ne détecte que les piles suivies : %v", r.detected)
	}
	r.fresh()
	if code := r.run("list", "--all"); code != 0 {
		t.Fatalf("code %d", code)
	}
	r.must("Applications non suivies : 1\n  other : 1 service\n")
	if r.detected[len(r.detected)-1] != nil {
		t.Fatal("list --all détecte toutes les piles")
	}
	r.fresh()
	if code := r.run("list", "--details"); code != 0 {
		t.Fatalf("code %d", code)
	}
	for _, want := range []string{
		"app\n  dossier /srv/app\n",
		"db : non suivi : base de données sans version précise",
		"web : Installer automatiquement · délai 3 j · 02:00-05:00\n      image ghcr.io/acme/app:1\n      dépôt GitHub acme/app\n      ✗ pull refusé\n",
		"traefik : Prévenir · en pause\n",
		"dépôt GitHub recherché à la prochaine vérification\n      configuration Traefik /srv/edge/traefik.yml\n",
	} {
		r.must(want)
	}
	r.fresh()
	if code := r.run("list", "--json", "--all"); code != 0 {
		t.Fatalf("code %d", code)
	}
	var out []listStack
	if err := json.Unmarshal([]byte(r.out.String()), &out); err != nil {
		t.Fatalf("JSON : %v\n%s", err, r.out)
	}
	if len(out) != 3 || out[0].Name != "app" || !out[0].Followed || out[2].Name != "other" || out[2].Followed {
		t.Fatalf("piles : %+v", out)
	}
	web := out[0].Services[1]
	if web.Name != "app/web" || web.Mode != "auto" || web.DelaySeconds != 3*86400 || web.Repo != "acme/app" || web.RepoLevel != "certain" || web.Held {
		t.Fatalf("web : %+v", web)
	}
	if !out[1].Services[0].Held {
		t.Fatal("une pause sur la pile vaut pour ses services")
	}
}

func TestListShowsProblemsAndWrittenRepo(t *testing.T) {
	r := newRig(t, "[app]\ndepot = \"acme/app\"\n[app.nope]\nmode = \"manual\"\n[gone]\n")
	if code := r.run("list"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("✗ nope : table [app.nope]")
	r.must("  gone\n    ✗ application introuvable")
	r.fresh()
	r.run("list", "--details")
	r.must("dépôt GitHub acme/app (choisi dans les réglages)")
	r.must("nope : ne peut pas être vérifié\n      ✗ table [app.nope]")
	r = newRig(t, "delai = \"3d\"\n")
	r.run("list")
	r.must("Aucune application n'est suivie.")
}

func TestValidate(t *testing.T) {
	r := newRig(t, "[app]\n[edge]\n")
	tc := filepath.Join(r.dir, "traefik.yml")
	r.traefik["edge-traefik-id"] = stacks.TraefikInfo{ConfigFile: tc}
	// configuration Traefik illisible, pas de webhook : un problème, un avertissement
	if code := r.run("validate"); code != 1 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("✗ edge/traefik : le fichier de configuration de Traefik est illisible.\n")
	r.must("⚠ Les notifications ne sont pas configurées")
	r.must("· 1 service n'est pas suivi. Pour savoir pourquoi :\n    sudo dockbump list --details\n")
	r.must("✗ 1 problème à corriger.\n")
	os.WriteFile(tc, []byte("experimental:\n  plugins:\n    p:\n      moduleName: github.com/a/b\n      version: v1.0.0\n"), 0o644)
	os.WriteFile(filepath.Join(r.cfgDir, "webhook"), []byte("https://x.test/h\n"), 0o644)
	r.fresh()
	if code := r.run("validate"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("⚠ L'adresse de notification est lisible par d'autres comptes")
	r.must("✓ Réglages valides : 2 applications suivies, 2 services.\n")
	// pile introuvable, compose indisponible
	r.writeCfg("[gone]\n")
	r.docker.reply["docker compose version --short"] = dockerx.Result{RC: 1, Err: "no compose"}
	r.fresh()
	if code := r.run("validate"); code != 1 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("✗ gone : application introuvable")
	r.must("✗ Docker Compose ne répond pas : no compose")
}

func TestValidateRefusesPluginsInAutoWithoutTheTraefikAPI(t *testing.T) {
	r := newRig(t, "[edge]\nplugins = \"auto\"\n")
	tc := filepath.Join(r.dir, "traefik.yml")
	os.WriteFile(tc, []byte("experimental:\n  plugins:\n    p:\n      moduleName: github.com/a/b\n      version: v1.0.0\n"), 0o644)
	os.WriteFile(filepath.Join(r.cfgDir, "webhook"), []byte("https://x.test/h\n"), 0o600)
	r.traefik["edge-traefik-id"] = stacks.TraefikInfo{ConfigFile: tc}
	if code := r.run("validate"); code != 1 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("✗ edge/traefik : les plugins ne peuvent pas être installés automatiquement, car l'API de Traefik ne répond pas dans son conteneur (conteneur introuvable).\n")
	ps := ""
	for _, l := range r.docker.seen {
		if strings.HasPrefix(l, "docker compose ") && strings.HasSuffix(l, " ps -q --all traefik") {
			ps = l
		}
	}
	if ps == "" {
		t.Fatalf("conteneur jamais cherché : %v", r.docker.seen)
	}
	r.docker.reply[ps] = dockerx.Result{Out: "cid1\n"}
	api := "docker exec cid1 wget -qO- -T 5 http://127.0.0.1:8080/api/http/"
	r.docker.reply[api+"routers?per_page=1000"] = dockerx.Result{Out: `[{"name":"web@file","status":"enabled"}]`}
	r.fresh()
	if code := r.run("validate"); code != 1 {
		t.Fatalf("middlewares illisibles : code %d\n%s", code, r.out)
	}
	r.must("(réponse illisible)")
	r.docker.reply[api+"middlewares?per_page=1000"] = dockerx.Result{Out: `[{"name":"p@file","status":"enabled","plugin":{"p":{"key":"SECRET"}}}]`}
	r.fresh()
	if code := r.run("validate"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("✓ Réglages valides")
	r.mustNot("SECRET")
	// plugins à prévenir (défaut) : l'API n'est pas demandée
	r.writeCfg("[edge]\n")
	r.docker.seen = nil
	r.fresh()
	if code := r.run("validate"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	for _, l := range r.docker.seen {
		if strings.Contains(l, " exec ") || strings.Contains(l, " ps ") {
			t.Fatalf("API lue sans plugins en auto : %s", l)
		}
	}
	r.mustNot("API de Traefik")
}

func TestValidateOnlineChecksWrittenRepos(t *testing.T) {
	r := newRig(t, "[app]\ndepot = [\"acme/app\", \"acme/typo\"]\n[edge]\ndepot = \"acme/app\"\n")
	os.WriteFile(filepath.Join(r.cfgDir, "github_token"), []byte("ghp_SECRET\n"), 0o600)
	var urls []string
	r.env.GHGet = func(url, token, _ string) (int, any, string) {
		urls = append(urls, url)
		if token != "ghp_SECRET" {
			t.Errorf("jeton : %q", token)
		}
		if strings.HasSuffix(url, "/typo") {
			return 404, nil, ""
		}
		return 200, map[string]any{}, ""
	}
	if code := r.run("validate", "--online"); code != 1 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if join(urls) != "https://api.github.com/repos/acme/app,https://api.github.com/repos/acme/typo" {
		t.Fatalf("requêtes : %v", urls)
	}
	r.must("✓ Dépôt GitHub acme/app trouvé (app/web, edge/traefik)")
	r.must("✗ Dépôt GitHub acme/typo introuvable (app/web).")
	r.mustNot("ghp_SECRET")
}

func TestAddFollowsADetectedStackInNotifyByDefault(t *testing.T) {
	r := newRig(t, ownerFile)
	if code := r.run("add", "other", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.out, r.errOut)
	}
	if got := r.read(); got != ownerFile+"\n[other]\n" {
		t.Fatalf("fichier :\n%s", got)
	}
	if len(r.backups()) != 1 {
		t.Fatalf("sauvegardes : %v", r.backups())
	}
	if b, _ := os.ReadFile(r.backups()[0]); string(b) != ownerFile {
		t.Fatal("sauvegarde différente de l'original")
	}
	r.must("other sera suivie. Mode : Prévenir.")
	r.must("Réglages enregistrés")
	r.mustNot("@@")
	r.fresh()
	if code := r.run("add", "other", "--yes"); code != 0 {
		t.Fatalf("code %d", code)
	}
	r.must("other est déjà suivie")
	r.must("sudo dockbump edit other")
	r.mustNot("Réglages enregistrés")
}

func TestAddWithAnExplicitMode(t *testing.T) {
	r := newRig(t, "[app]\n")
	if code := r.run("add", "other", "edge", "--mode", "auto", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); got != "[app]\n\n[other]\nmode = \"auto\"\n\n[edge]\nmode = \"auto\"\n" {
		t.Fatalf("fichier :\n%s", got)
	}
}

func TestAddRefusesAStackThatIsNotOnTheHost(t *testing.T) {
	r := newRig(t, "[app]\n")
	if code := r.run("add", "nulle", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("Aucune application Docker Compose ne porte le nom « nulle » sur ce serveur.")
	r.must("Applications trouvées : app, edge, other")
	if r.read() != "[app]\n" || len(r.backups()) != 0 {
		t.Fatal("rien n'est écrit")
	}
	r = newRig(t, "")
	if code := r.run("add", "app", "--yes"); code != 2 {
		t.Fatalf("fichier absent : code %d", code)
	}
	r.must("dockbump init")
}

func TestAddAsksForConfirmation(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.env.Stdin = strings.NewReader("n\n")
	if code := r.run("add", "other"); code != 1 || r.read() != "[app]\n" {
		t.Fatalf("refus : code %d", code)
	}
	r.must("Rien n'a été modifié.")
	r.env.Stdin = strings.NewReader("")
	if code := r.run("add", "other"); code != 1 || r.read() != "[app]\n" {
		t.Fatalf("sans réponse : code %d", code)
	}
	r.env.Stdin = strings.NewReader("o\n")
	if code := r.run("add", "other"); code != 0 || !strings.Contains(r.read(), "[other]") {
		t.Fatalf("accord : code %d", code)
	}
}

func TestAddAndDeleteDryRunWriteNothing(t *testing.T) {
	r := newRig(t, ownerFile)
	for _, args := range [][]string{{"--dry-run", "add", "other", "--yes"}, {"--dry-run", "delete", "app", "--yes"}} {
		r.fresh()
		if code := r.run(args...); code != 0 {
			t.Fatalf("%v : code %d", args, code)
		}
		r.must("Simulation : rien n'a été modifié.")
		if r.read() != ownerFile || len(r.backups()) != 0 {
			t.Fatalf("%v a écrit", args)
		}
	}
}

func TestDeleteRemovesTheStackTablesAndCleansTheState(t *testing.T) {
	r := newRig(t, ownerFile)
	st := r.state()
	st.Holds = []string{"app", "app/web", "edge"}
	st.Errors = map[string]string{"app/web": "x", "edge/traefik": "y"}
	st.Repos = map[string]*state.Repo{"app/web": {Repo: "acme/app"}, "edge/traefik": {Repo: "traefik/traefik"}}
	st.Alerts = map[string]int64{"absent:app/web:ref": 1, "newsvc:edge/x": 1, "global": 1}
	st.Stacks = map[string]*state.Stack{"app": {Services: []string{"web"}}, "edge": {Services: []string{"traefik"}}}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if code := r.run("delete", "app", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); got != "# mes choix\ndelai = \"3d\"\n\n[edge]\n" {
		t.Fatalf("fichier :\n%q", got)
	}
	st = r.state()
	if join(st.Holds) != "edge" || len(st.Errors) != 1 || st.Repos["app/web"] != nil || st.Stacks["app"] != nil || st.Stacks["edge"] == nil {
		t.Fatalf("état : %+v", st)
	}
	if _, ok := st.Alerts["absent:app/web:ref"]; ok || len(st.Alerts) != 2 {
		t.Fatalf("alertes : %v", st.Alerts)
	}
	r.must("app ne sera plus suivie. Ses conteneurs ne sont pas modifiés.")
	// ajouter puis retirer rend le fichier d'origine
	r = newRig(t, ownerFile)
	r.run("add", "other", "--yes")
	r.run("delete", "other", "--yes")
	if r.read() != ownerFile {
		t.Fatalf("add puis delete :\n%q", r.read())
	}
}

func TestDeleteKeepStateAndRefusals(t *testing.T) {
	r := newRig(t, ownerFile)
	st := r.state()
	st.Holds = []string{"app"}
	st.Save()
	if code := r.run("delete", "app", "--keep-state", "--yes"); code != 0 {
		t.Fatalf("code %d", code)
	}
	if join(r.state().Holds) != "app" {
		t.Fatal("--keep-state garde l'état")
	}
	before := r.read()
	if code := r.run("delete", "other", "--yes"); code != 1 || r.read() != before {
		t.Fatalf("pile non suivie : code %d", code)
	}
	r.must("other n'est pas suivie")
	// refus à la confirmation : ni fichier ni état touchés
	r = newRig(t, ownerFile)
	st = r.state()
	st.Holds = []string{"app"}
	st.Save()
	r.env.Stdin = strings.NewReader("n\n")
	if code := r.run("delete", "app"); code != 1 || r.read() != ownerFile || join(r.state().Holds) != "app" {
		t.Fatalf("refus : code %d", code)
	}
}

func TestEditCommandsRefuseWhileAPassIsRunning(t *testing.T) {
	r := newRig(t, ownerFile)
	f, err := os.OpenFile(filepath.Join(r.stateDir, "lock"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	r.env.Edit = func(path string) error { return os.WriteFile(path, []byte("[edge]\n"), 0o600) }
	for _, args := range [][]string{{"add", "other", "--yes"}, {"delete", "app", "--yes"}, {"edit", "--yes"}} {
		r.fresh()
		if code := r.run(args...); code != 1 {
			t.Fatalf("%v : code %d", args, code)
		}
		r.must("Une vérification est en cours")
	}
	if r.read() != ownerFile {
		t.Fatal("modifié pendant un passage")
	}
}

func TestEditValidatesShowsADiffAndKeepsABackup(t *testing.T) {
	r := newRig(t, ownerFile)
	opened := 0
	r.env.Edit = func(path string) error {
		opened++
		b, _ := os.ReadFile(path)
		if opened == 1 { // première édition invalide : l'éditeur est rouvert
			return os.WriteFile(path, append(b, []byte("[app]\nmode = \"turbo\"\n")...), 0o600)
		}
		return os.WriteFile(path, []byte(strings.Replace(ownerFile, "mode = \"auto\"", "mode = \"notify\"", 1)), 0o600)
	}
	r.env.Stdin = strings.NewReader("o\no\n")
	if code := r.run("edit"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if opened != 2 {
		t.Fatalf("éditeur ouvert %d fois", opened)
	}
	r.must("Le fichier modifié n'est pas valide")
	r.must("-mode = \"auto\"")
	r.must("+mode = \"notify\"")
	if !strings.Contains(r.read(), "mode = \"notify\"") || len(r.backups()) != 1 {
		t.Fatalf("fichier :\n%s\nsauvegardes %v", r.read(), r.backups())
	}
}

func TestEditRefusesWhenTheFileChangedMeanwhileAndStopsOnEditorError(t *testing.T) {
	r := newRig(t, ownerFile)
	r.env.Edit = func(path string) error {
		os.WriteFile(r.cfg, []byte("[edge]\n"), 0o644) // quelqu'un d'autre écrit pendant l'édition
		return os.WriteFile(path, []byte("[app]\n"), 0o600)
	}
	if code := r.run("edit", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("Le fichier de réglages a été modifié entre-temps")
	if r.read() != "[edge]\n" {
		t.Fatal("l'écriture de l'autre est gardée")
	}
	r.env.Edit = func(string) error { return errors.New("vi: signal") }
	r.fresh()
	if code := r.run("edit", "--yes"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("L'éditeur s'est arrêté sur une erreur")
	// annulé si l'on refuse de rouvrir un fichier invalide
	r.env.Edit = func(path string) error { return os.WriteFile(path, []byte("[App]\n"), 0o600) }
	r.env.Stdin = strings.NewReader("n\n")
	r.fresh()
	if code := r.run("edit"); code != 1 || r.read() != "[edge]\n" {
		t.Fatalf("code %d", code)
	}
	r.must("Rien n'a été modifié.")
}

// Si la relecture du fichier écrit échoue, l'ancien fichier est remis en place (avec ses droits).
func TestAFileThatFailsToReadBackIsRolledBack(t *testing.T) {
	r := newRig(t, ownerFile)
	os.Chmod(r.cfg, 0o640)
	r.env.LoadChoices = func(path string) (*config.Choices, error) {
		if r.read() != ownerFile {
			return nil, &config.Error{Msg: "relecture impossible"}
		}
		return config.LoadChoices(path)
	}
	if code := r.run("add", "other", "--yes"); code != 1 {
		t.Fatalf("code %d\n%s%s", code, r.out, r.errOut)
	}
	r.must("l'ancien est remis en place")
	if r.read() != ownerFile {
		t.Fatalf("le fichier n'a pas été restauré :\n%s", r.read())
	}
	if fi, _ := os.Stat(r.cfg); fi.Mode().Perm() != 0o640 {
		t.Fatalf("droits = %v", fi.Mode().Perm())
	}
	if len(r.backups()) != 1 {
		t.Fatalf("la sauvegarde reste : %v", r.backups())
	}
}

func TestRemoveStacksKeepsEverythingElse(t *testing.T) {
	in := "# en-tête\ndelai = \"3d\"\n\n# commentaire de app\n[app]\nmode = \"auto\"\n\n[\"app\".web] # service\nfenetre = \"02:00-05:00\"\n\n[edge]\n# fin de edge\n\n[apps]\n"
	got := removeStacks(in, []string{"app"})
	if got != "# en-tête\ndelai = \"3d\"\n\n[edge]\n# fin de edge\n\n[apps]\n" {
		t.Fatalf("obtenu :\n%q", got)
	}
	if got := removeStacks(in, []string{"edge", "apps"}); got != "# en-tête\ndelai = \"3d\"\n\n# commentaire de app\n[app]\nmode = \"auto\"\n\n[\"app\".web] # service\nfenetre = \"02:00-05:00\"\n" {
		t.Fatalf("fin de fichier :\n%q", got)
	}
	if removeStacks(in, []string{"nulle"}) != in {
		t.Fatal("rien à retirer : fichier intact")
	}
}
