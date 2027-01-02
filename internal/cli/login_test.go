package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/stacks"
)

const appImage = "ghcr.io/acme/app:1" // celle de app/web dans defaultWorld

func (r *rig) credsFile() string { return filepath.Join(r.stateDir, "docker", "config.json") }

// logged : « compte:jeton » enregistré par dockbump pour ce registre.
func (r *rig) logged(host string) string {
	u, p := registry.DockerConfigCreds(filepath.Join(r.stateDir, "docker"))(host)
	if u+p == "" {
		return ""
	}
	return u + ":" + p
}

// dockerLogin : une connexion déjà faite sur le serveur par un compte, avec `docker login`.
func (r *rig) dockerLogin(account, host, user, pass string) {
	r.t.Helper()
	raw, err := registry.WithLogin(nil, host, user, pass)
	if err != nil {
		r.t.Fatal(err)
	}
	dir := filepath.Join(r.dir, "home", account, ".docker")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// noSecret : un jeton ne sort jamais à l'écran, ni dans le fichier de réglages.
func (r *rig) noSecret() {
	r.t.Helper()
	cfg, _ := os.ReadFile(r.cfg)
	if all := r.out.String() + r.errOut.String() + string(cfg); strings.Contains(all, "SECRET") {
		r.t.Fatalf("jeton affiché :\n%s", all)
	}
}

func TestLoginForAScriptChecksBeforeSaving(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.private = map[string]string{appImage: "moi:SECRET-bon", "ghcr.io/x/y:1": "lui:SECRET-sans-acces"}
	for name, c := range map[string]struct{ in, want string }{
		"jeton refusé": {"moi\nSECRET-faux\n", "Connexion refusée par ghcr.io, ou ce compte n'a pas accès à ces images. Rien n'a été enregistré."},
		"sans accès":   {"lui\nSECRET-sans-acces\n", "Connexion refusée par ghcr.io"},
		"sans jeton":   {"moi\n", "Le compte puis le jeton sont attendus"},
		"vide":         {"", "Le compte puis le jeton sont attendus"},
		"compte":       {"moi:SECRET-bon\nx\n", "Un nom d'utilisateur ne contient ni espace ni « : »."},
	} {
		r.fresh()
		r.env.Stdin = strings.NewReader(c.in)
		if code := r.run("login", "ghcr.io"); code != 1 || r.logged("ghcr.io") != "" {
			t.Fatalf("%s : code %d, enregistré %q", name, code, r.logged("ghcr.io"))
		}
		if _, there := exists(r.credsFile()); there {
			t.Fatalf("%s : fichier créé", name)
		}
		r.must(c.want)
		r.noSecret()
	}
	r.env.Stdin = strings.NewReader("moi\nSECRET-bon\n")
	if code := r.run("--dry-run", "login", "ghcr.io"); code != 0 || r.logged("ghcr.io") != "" {
		t.Fatalf("simulation : code %d, enregistré %q", code, r.logged("ghcr.io"))
	}
	r.must("Simulation : la connexion n'a pas été enregistrée.")
	r.fresh()
	r.env.Stdin = strings.NewReader("moi\nSECRET-bon\n")
	if code := r.run("login", "https://ghcr.io/"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), r.out)
	}
	r.must("Connexion réussie : l'image d'app est lisible.")
	r.must("Connexion à ghcr.io enregistrée.")
	r.must("sudo dockbump check app")
	r.noSecret()
	fi, err := os.Stat(r.credsFile())
	dir, derr := os.Stat(filepath.Dir(r.credsFile()))
	if err != nil || derr != nil || fi.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
		t.Fatalf("droits : %v %v", fi.Mode(), dir.Mode())
	}
}

func TestLoginRefusesWhatCannotBeChecked(t *testing.T) {
	r := newRig(t, "[app]\n[edge]\n")
	r.env.Stdin = strings.NewReader("moi\nSECRET\n")
	if code := r.run("login", "quay.io"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("Aucune application suivie n'utilise une image de quay.io. Rien n'a été enregistré.")
	r.fresh()
	if code := r.run("login", "ghcr.io"); code != 0 {
		t.Fatalf("code %d", code)
	}
	r.must("Les images de ghcr.io sont lisibles sans connexion. Il n'y a rien à faire.")
	r.silent = map[string]bool{appImage: true}
	r.fresh()
	if code := r.run("login", "ghcr.io"); code != 1 || r.logged("ghcr.io") != "" {
		t.Fatalf("panne : code %d", code)
	}
	r.must("ghcr.io n'a pas répondu. Réessayez dans quelques minutes.")
	for _, args := range [][]string{{"login"}, {"login", "SECRET-colle-ici"}, {"login", "ghcr.io", "moi"}, {"login", "ghcr.io", "-pSECRET"}, {"login", "ghcr.io", "--password=SECRET"}} {
		r.fresh()
		if code := r.run(args...); code != 2 {
			t.Fatalf("%q : code %d", args, code)
		}
		r.noSecret()
	}
	if _, there := exists(r.credsFile()); there {
		t.Fatal("fichier créé")
	}
}

// Une nouvelle connexion remplace celle du registre : elle ne doit rien faire perdre.
func TestLoginNeverLosesAnImage(t *testing.T) {
	r := newRig(t, "[app]\n[other]\n")
	r.world = append(defaultWorld()[:2], &stacks.Stack{Name: "other", Services: []*stacks.Service{stackSvc("other", "x", "ghcr.io/lui/x:1")}})
	r.private = map[string]string{appImage: "moi:SECRET-a", "ghcr.io/lui/x:1": "lui:SECRET-b"}
	r.env.Stdin = strings.NewReader("moi\nSECRET-a\n")
	if code := r.run("login", "ghcr.io"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-a" {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("Ce compte ne peut pas lire : ghcr.io/lui/x:1.")
	r.mustNot("Connexion réussie : ")
	r.fresh()
	r.env.Stdin = strings.NewReader("lui\nSECRET-b\n")
	if code := r.run("login", "ghcr.io"); code != 1 || r.logged("ghcr.io") != "moi:SECRET-a" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), r.out)
	}
	r.must("Ce compte ne donne pas accès à toutes les images que dockbump lit déjà : " + appImage)
}

// Une image introuvable n'empêche pas de renouveler le jeton du même compte ; un autre compte, lui, doit apporter quelque chose.
func TestLoginRenewsATokenDespiteAMissingImage(t *testing.T) {
	r := newRig(t, "[app]\n[other]\n")
	r.world = append(defaultWorld()[:2], &stacks.Stack{Name: "other", Services: []*stacks.Service{stackSvc("other", "x", "ghcr.io/lui/x:1")}})
	r.private = map[string]string{appImage: "", "a": "moi:SECRET-a", "b": "moi:SECRET-b", "c": "lui:SECRET-c"} // app introuvable, x publique
	if err := saveLogin(toolPaths(r.env, globals{}), login{host: "ghcr.io", user: "moi", pass: "SECRET-a"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		in, want string
		code     int
	}{{"lui\nSECRET-c\n", "moi:SECRET-a", 1}, {"moi\nSECRET-faux\n", "moi:SECRET-a", 1}, {"moi\nSECRET-b\n", "moi:SECRET-b", 0}} {
		r.fresh()
		r.env.Stdin = strings.NewReader(c.in)
		if code := r.run("login", "ghcr.io"); code != c.code || r.logged("ghcr.io") != c.want {
			t.Fatalf("%q : code %d, enregistré %q\n%s", c.in, code, r.logged("ghcr.io"), r.out)
		}
	}
	r.must("Ce compte ne peut pas lire : " + appImage)
}

func TestLoginAtTheTerminalOffersTheServerConnection(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.private = map[string]string{appImage: "moi:SECRET-bon"}
	r.vars["SUDO_USER"] = "ubuntu"
	r.dockerLogin("ubuntu", "ghcr.io", "moi", "SECRET-perime")
	r.dockerLogin("root", "ghcr.io", "moi", "SECRET-bon")
	var offers [][]string
	asked, output := atTerminal(t, r, nil)
	replies := []int{0, 0}
	r.env.Choose = func(_ palette, c *choice) error {
		var o []string
		for _, x := range c.opts {
			o = append(o, strings.TrimSpace(x.label+" "+x.note))
		}
		offers = append(offers, o)
		c.cur, replies = replies[0], replies[1:]
		return nil
	}
	if code := r.run("login", "ghcr.io"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), output())
	}
	want := [][]string{{"moi connexion de ubuntu", "moi connexion de root", "Ajouter un compte", "Annuler"}, {"moi", "Ajouter un compte", "Annuler"}}
	if !reflect.DeepEqual(offers, want) || len(*asked) != 0 {
		t.Fatalf("choix proposés : %q", offers)
	}
	mustHave(t, output(), "Connexion refusée par ghcr.io", "✓ Connexion            ghcr.io, compte moi, vérifiée", "Connexion à ghcr.io enregistrée.")
	if strings.Contains(output(), "SECRET") {
		t.Fatal("jeton affiché")
	}
	// la connexion en place n'est pas proposée ; annuler ne change rien
	before, _ := os.ReadFile(r.credsFile())
	offers, replies = nil, []int{2}
	if code := r.run("login", "ghcr.io"); code != 1 || !reflect.DeepEqual(offers, [][]string{{"moi", "Ajouter un compte", "Annuler"}}) {
		t.Fatalf("code %d, choix %q", code, offers)
	}
	if after, _ := os.ReadFile(r.credsFile()); string(after) != string(before) {
		t.Fatal("annuler a modifié les identifiants")
	}
	mustHave(t, output(), "Rien n'a été modifié.")
}

// Un jeton mis à la place du nom du compte n'est affiché ni dans la question, ni dans le récapitulatif.
func TestLoginNeverShowsATokenAsTheAccount(t *testing.T) {
	for _, user := range []string{"ghp_SECRET", "github_pat_SECRET", "GHO_SECRET", "glpat-SECRET", "dckr_pat_SECRET", "<token>"} {
		r := newBareRig(t)
		r.private = map[string]string{appImage: user + ":SECRET-bon"}
		r.vars["SUDO_USER"] = "ubuntu"
		r.dockerLogin("ubuntu", "ghcr.io", user, "SECRET-bon")
		r.env.Stdin = lines("", "1", "", "", "", "")
		if code := r.run("init"); code != 0 || r.logged("ghcr.io") != user+":SECRET-bon" {
			t.Fatalf("%s : code %d\n%s", user, code, r.out)
		}
		r.must("1. Compte enregistré\n")
		r.must("   Connexion            ghcr.io\n")
		r.mustNot(user)
		r.noSecret()
	}
	if got := (login{user: "ghost"}).account(); got != "ghost" { // un nom qui commence seulement comme un jeton
		t.Fatalf("compte %q", got)
	}
}

func TestLoginTypedAtTheTerminal(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.private = map[string]string{appImage: "moi:SECRET-bon"}
	// un compte impossible, puis le bon ; un jeton refusé, puis oublié, est redemandé seul
	asked, output := atTerminal(t, r, []int{0}, "moi:x", "moi", "SECRET-faux", "", "SECRET-bon")
	if code := r.run("login", "ghcr.io"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), output())
	}
	if len(*asked) != 6 || !strings.Contains((*asked)[2], "ni espace ni") {
		t.Fatalf("écrans : %q", *asked)
	}
	if strings.Contains(output(), "SECRET") {
		t.Fatal("jeton affiché")
	}
}

// ── init ──

func privateRig(t *testing.T) *rig {
	r := newBareRig(t)
	r.private = map[string]string{appImage: "moi:SECRET-bon"}
	r.vars["SUDO_USER"] = "ubuntu"
	r.dockerLogin("ubuntu", "ghcr.io", "moi", "SECRET-bon")
	return r
}

func TestInitNotesPrivateImagesThenAsksOnce(t *testing.T) {
	r := privateRig(t)
	r.world[2].Services[0].Image = "ghcr.io/acme/x:2" // deux applications, un seul registre
	r.private["ghcr.io/acme/x:2"] = "moi:SECRET-bon"
	r.env.Stdin = lines("", "", "", "", "1", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	out := r.out.String()
	note, first, ask := strings.Index(out, "image privée : connexion à ghcr.io nécessaire"), strings.Index(out, "Numéros, séparés"), strings.Index(out, "◆ 5/5  Connexion à ghcr.io")
	if note < 0 || note > first || ask < first || strings.Count(out, "  Connexion à ghcr.io\n") != 1 {
		t.Fatalf("la mention précède la première question, la connexion est demandée en dernier, une seule fois :\n%s", out)
	}
	for _, want := range []string{"Les images d'app et d'other sont privées, ou introuvables sur ghcr.io.", "Quel compte voulez-vous utiliser ?",
		"1. moi\n", "2. Ajouter un compte\n", "3. Plus tard\n",
		"Connexion réussie : les images d'app et d'other sont lisibles.", "◆ 2/5  Quand une nouvelle version sort",
		"   Connexion            ghcr.io, compte moi\n", "Connexion à ghcr.io enregistrée"} {
		r.must(want)
	}
	r.mustNot("dockbump login")
	r.noSecret()
	if r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("enregistré : %q", r.logged("ghcr.io"))
	}
}

// Rien n'est copié avant l'accord, ni en simulation, ni sans question (--yes).
func TestInitCopiesNoCredentialsWithoutAgreement(t *testing.T) {
	for name, c := range map[string]struct {
		args    []string
		answers []string
		code    int
	}{
		"refus":      {[]string{"init"}, []string{"", "", "", "", "1", "n"}, 1},
		"abandon":    {[]string{"init"}, []string{"", "", "4", "1"}, 1},
		"question":   {[]string{"init"}, []string{"", "", "4"}, 1},
		"simulation": {[]string{"--dry-run", "init"}, []string{"", "", "4", "1"}, 0},
		"--yes":      {[]string{"init", "--yes"}, nil, 0},
	} {
		r := privateRig(t)
		r.env.Stdin = lines(c.answers...)
		if code := r.run(c.args...); code != c.code || r.logged("ghcr.io") != "" {
			t.Fatalf("%s : code %d, enregistré %q\n%s", name, code, r.logged("ghcr.io"), r.out)
		}
		if name == "--yes" {
			r.mustNot("  Connexion à ghcr.io\n")
			r.must("ghcr.io, à configurer plus tard")
			r.must("dockbump login ghcr.io")
		}
		r.noSecret()
	}
}

func TestInitLoginLeftForLaterBlocksNothingAndComesBack(t *testing.T) {
	r := privateRig(t)
	r.env.Stdin = lines("", "", "", "", "3", "")
	if code := r.run("init"); code != 0 || r.logged("ghcr.io") != "" || !strings.Contains(r.read(), "[app]") {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), r.out)
	}
	r.must("ghcr.io, à configurer plus tard")
	r.must("dockbump login ghcr.io")
	r.fresh()
	r.env.Stdin = lines("4", "1") // init relancé : ce qui restait (comment être prévenu), puis la connexion
	if code := r.run("init"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), r.out)
	}
	r.must("◆ 1/3  Comment vous prévenir ?")
	r.must("◆ 2/2  Connexion à ghcr.io")
	r.must("Connexion à ghcr.io enregistrée")
	r.fresh()
	r.env.Stdin = lines("4")
	r.run("init")
	r.mustNot("Connexion à")
}

// Réglages gardés, programme réinstallé, puis abandon au milieu des questions : l'installation reste, aucune connexion n'est copiée.
func TestInitAgainAbandonedCopiesNoCredentials(t *testing.T) {
	r := privateRig(t)
	r.world[2].Services[0].Image = "registre.exemple.fr/x:2" // un second registre : il reste une question après la première connexion
	r.private["registre.exemple.fr/x:2"] = "moi:SECRET-bon"
	os.MkdirAll(r.cfgDir, 0o755)
	r.writeCfg("[app]\n\n[other]\n")
	r.env.Stdin = lines("o", "n", "4", "1")
	r.run("init")
	r.must("◆ 4/4  Connexion à registre.exemple.fr")
	r.must("Connexion réussie")
	r.must("Programme installé")
	if r.logged("ghcr.io") != "" {
		t.Fatalf("enregistré : %q", r.logged("ghcr.io"))
	}
}

// Sans image privée choisie, init garde ses autres questions ; un registre muet ne bloque rien.
func TestInitAsksNoLoginWhenNoneIsNeeded(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(*rig)
		apps    string
	}{
		"publique":     {func(r *rig) { r.private = nil }, ""},
		"pas choisie":  {func(*rig) {}, "2"},
		"sans réponse": {func(r *rig) { r.silent = map[string]bool{appImage: true} }, ""},
		"écartée":      {func(r *rig) { r.world[0].Services[1].Excluded = "image locale" }, "2"},
		"déjà faite": {func(r *rig) {
			os.MkdirAll(filepath.Dir(r.credsFile()), 0o700)
			if err := saveLogin(toolPaths(r.env, globals{}), login{host: "ghcr.io", user: "moi", pass: "SECRET-bon"}); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		r := privateRig(t)
		c.prepare(r)
		r.env.Stdin = lines(c.apps, "", "", "", "")
		if code := r.run("init"); code != 0 {
			t.Fatalf("%s : code %d\n%s", name, code, r.out)
		}
		r.mustNot("Connexion à")
		if noted := strings.Contains(r.out.String(), "image privée"); noted != (name == "pas choisie") {
			t.Fatalf("%s : mention %v\n%s", name, noted, r.out)
		}
		r.must("◆ 4/4  Notifications")
	}
}

// Une application ignorée ne sera pas annoncée : init ne demande rien pour elle, ni la première fois, ni relancé. login, lui, reste possible.
func TestInitAsksNoLoginForAnIgnoredApplication(t *testing.T) {
	r := privateRig(t)
	r.env.Stdin = lines("", "3", "1=manual", "4", "")
	if code := r.run("init"); code != 0 || !strings.Contains(r.read(), "[app]\nmode = \"manual\"\n") {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("connexion à ghcr.io nécessaire") // la liste la signale : le mode n'est pas encore choisi
	r.must("   Ignorer              app\n")
	r.mustNot("Connexion")
	r.mustNot("dockbump login")
	for _, cfg := range []string{"[app]\nmode = \"manual\"\n", "[app]\n\n[app.web]\nmode = \"manual\"\n"} {
		r.writeCfg(cfg)
		r.fresh()
		r.env.Stdin = lines("4")
		r.run("init")
		r.mustNot("Connexion")
	}
	r.fresh()
	r.env.Stdin = lines("moi", "SECRET-bon")
	if code := r.run("login", "ghcr.io"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("login : code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), r.out)
	}
	r = privateRig(t)
	if code := r.run("init", "--yes", "--mode", "manual"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.mustNot("Connexion")
}

// Entrée passe toutes les questions, même celle d'un registre pour lequel le serveur ne connaît aucun compte ; un compte connu, lui, est
// proposé d'avance.
func TestInitEnterPassesEveryQuestion(t *testing.T) {
	r := privateRig(t)
	r.vars["SUDO_USER"] = ""
	recap, _ := r.recap(turn{qApps, nothing}, turn{qMode, enter(0)}, turn{qTell, enter(byMessage)}, turn{qAlert, enterText("")}, turn{qConnect, enter(1)}, turn{qRecap, enter(0)})
	mustHave(t, recap, "Connexion ghcr.io, à configurer plus tard")
	if r.logged("ghcr.io") != "" || r.webhook() != "" || slices.Contains(r.docker.mutated, enablePage) {
		t.Fatalf("enregistré %q, adresse %q, %v", r.logged("ghcr.io"), r.webhook(), r.docker.mutated)
	}
	r = privateRig(t)
	r.recap(turn{qApps, nothing}, turn{qMode, enter(0)}, turn{qTell, enter(byMessage)}, turn{qAlert, enterText("")}, turn{qConnect, enter(0)}, turn{qRecap, enter(0)})
	if r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("le compte du serveur est proposé d'avance : enregistré %q", r.logged("ghcr.io"))
	}
	r = newRig(t, "[app]\n") // login : on vient pour se connecter, un compte est demandé d'avance
	r.private = map[string]string{appImage: "moi:SECRET-bon"}
	var first *choice
	atTerminal(t, r, nil)
	r.env.Choose = func(_ palette, c *choice) error { first = c; return errQuit }
	if r.run("login", "ghcr.io"); first == nil || first.opts[first.cur].label != "Ajouter un compte" {
		t.Fatalf("login : %+v", first)
	}
}

func TestInitListAtTheTerminalShowsPrivateImages(t *testing.T) {
	r := privateRig(t)
	r.world[0].Services = append(r.world[0].Services, stackSvc("app", "worker", "ghcr.io/acme/worker:1"))
	r.private["ghcr.io/acme/worker:1"] = "moi:SECRET-bon"
	cands := describeCandidates(r.world)
	s := &setup{env: r.env, run: r.docker, p: toolPaths(r.env, globals{})}
	s.findLogins(cands)
	l := newPickList(cands, defaultDelay)
	l.simple = true
	for _, w := range []int{60, 80, 100} {
		for _, name := range []string{"app", "un-nom-assez-long", "un-nom-vraiment-tres-long-pour-une-application"} {
			r.world[0].Name = name
			for form, screen := range map[string][]string{"liste": l.lines(ttyPalette(w), w), "tableau": table(ttyPalette(w).screen(w, wideFrame), cands)} {
				text := ansi.ReplaceAllString(strings.Join(screen, "\n"), "")
				if n := strings.Count(text, "connexion"); n != 1 && (len(name) < 20 || n > 1) { // un nom très long peut prendre toute la ligne
					t.Fatalf("%s, %d colonnes : une mention, celle d'app :\n%s", form, w, text)
				}
				for _, l := range screen {
					if visible(l) >= w {
						t.Fatalf("%s, %d colonnes : ligne trop longue : %q", form, w, l)
					}
				}
			}
		}
	}
	r.world[0].Name = "app"
	mustHave(t, strings.Join(table(palette{}, cands), "\n"), "images privées : connexion à ghcr.io nécessaire")
	screen := ansi.ReplaceAllString(strings.Join(l.lines(ttyPalette(80), 80), "\n"), "")
	if mustHave(t, screen, "app ▸     2 services   connexion à ghcr.io nécessaire"); strings.Contains(screen, "…") {
		t.Fatalf("la mention est seule plutôt que coupée :\n%s", screen)
	}
	// un service laissé de côté n'est pas demandé
	for _, sr := range cands[0].subs {
		sr.follow = false
	}
	cands[0].subs[0].follow = true
	if needs := needsOf(s.readable, followedApps(cands)); len(needs) != 1 || len(needs[0].images) != 1 {
		t.Fatalf("obtenu %+v", needs)
	}
}

func table(p palette, cands []*candidate) (out []string) {
	stacksTable(p, cands, func(l string) { out = append(out, l) })
	return out
}

// ── add et edit ──

func TestAddOffersTheLoginOnlyForTheNewApplication(t *testing.T) {
	r := newRig(t, "[edge]\n")
	r.private = map[string]string{appImage: "moi:SECRET-bon", "traefik:v3.6": "x:y"}
	if code := r.run("add", "app", "--yes"); code != 0 || r.logged("ghcr.io") != "" {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("dockbump ne peut pas lire l'image d'app")
	r.must(" dockbump login ghcr.io")
	r.mustNot("docker.io") // edge était déjà suivie : `check` s'en charge
	r.mustNot("◆")

	r = newRig(t, "[edge]\n") // déclinée : rien n'est demandé
	r.private = map[string]string{appImage: "moi:SECRET-bon"}
	r.env.Stdin = lines("n")
	r.run("add", "app")
	r.mustNot("ne peut pas lire")

	r = newRig(t, "[edge]\n")
	r.private = map[string]string{appImage: "moi:SECRET-bon"}
	r.vars["SUDO_USER"] = "ubuntu"
	r.dockerLogin("ubuntu", "ghcr.io", "moi", "SECRET-bon")
	_, output := atTerminal(t, r, []int{0})
	r.env.Stdin = lines("o")
	if code := r.run("add", "app"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), output())
	}
	mustHave(t, output(), "Connexion à ghcr.io enregistrée.")
}

func TestEditOffersTheLoginWhenAnApplicationIsAdded(t *testing.T) {
	r := menuRig(t, "[edge]\n", func(m *menu) error { m.toggleStack(m.stackOf("app")); return nil })
	private := allImages([]appImages{imagesOf(r.world[slices.IndexFunc(r.world, func(s *stacks.Stack) bool { return s.Name == "app" })], func(string) bool { return true })}, "")
	r.private = map[string]string{}
	for _, img := range private {
		r.private[img] = "moi:SECRET-bon"
	}
	r.env.Stdin = lines("o", "2") // enregistrer, puis « Plus tard »
	if code := r.run("edit"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("Pour vous connecter :")
	r.must("dockbump login " + hostOf(private[0]))
	r = menuRig(t, "[edge]\n", func(m *menu) error { m.top().cur = 0; m.key("m"); return nil }, autoApp)
	r.private = map[string]string{"traefik:v3.6": "moi:x"}
	r.env.Stdin = lines("o")
	r.run("edit")
	r.mustNot("Pour vous connecter") // aucune application ajoutée
}

// Une image construite sur le serveur est, elle aussi, inconnue de son registre : aucune connexion n'y changerait rien.
func TestNoLoginForAnImageThatComesFromNoRegistry(t *testing.T) {
	const built, pulled, gone = `{"Build":[{"Ref":"x"}]}`, `{"Pull":[{"Repository":"docker.io/library/nginx"}]}`, "Error response from daemon: No such image: x"
	for name, c := range map[string]struct {
		image string
		reply dockerx.Result
		need  bool
	}{
		"construite":              {"nginx:1", dockerx.Result{Out: built}, false},
		"construite, autre nom":   {"ghcr.io/acme/x:dev", dockerx.Result{Out: built}, false},
		"téléchargée":             {"nginx:1", dockerx.Result{Out: pulled}, true},
		"téléchargée et refaite":  {"nginx:1", dockerx.Result{Out: `{"Build":[{}],"Pull":[{}]}`}, true},
		"origine inconnue":        {"nginx:1", dockerx.Result{Out: "null\n"}, true},
		"Docker 28":               {"nginx:1", dockerx.Result{RC: 1, Err: "template parsing error: no entry for key \"Identity\""}, true},
		"absente, sans registre":  {"nginx:1", dockerx.Result{RC: 1, Err: gone}, false},
		"absente, registre nommé": {"ghcr.io/acme/x:1", dockerx.Result{RC: 1, Err: gone}, true},
	} {
		r := newRig(t, "[edge]\n")
		r.world[2].Services[0].Image = c.image
		r.private = map[string]string{c.image: ""}
		r.docker.reply["docker image inspect --format {{json .Identity}} "+c.image] = c.reply
		if code := r.run("add", "other", "--yes"); code != 0 {
			t.Fatalf("%s : code %d", name, code)
		}
		if need := strings.Contains(r.out.String(), "dockbump login "+hostOf(c.image)); need != c.need {
			t.Errorf("%s : connexion proposée %v\n%s", name, need, r.out)
		}
	}
	// dans login : ni cherchée, ni citée parmi les images qui restent illisibles
	r := newRig(t, "[app]\n[other]\n")
	r.world = append(defaultWorld()[:2], &stacks.Stack{Name: "other", Services: []*stacks.Service{stackSvc("other", "x", "ghcr.io/acme/x:dev")}})
	r.private = map[string]string{appImage: "moi:SECRET-bon", "ghcr.io/acme/x:dev": ""}
	r.docker.reply["docker image inspect --format {{json .Identity}} ghcr.io/acme/x:dev"] = dockerx.Result{Out: built}
	r.env.Stdin = strings.NewReader("moi\nSECRET-bon\n")
	if code := r.run("login", "ghcr.io"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("Connexion réussie : l'image d'app est lisible.")
	r.mustNot("x:dev")
	r = privateRig(t) // dans init non plus
	r.world[2].Services[0].Image = "ghcr.io/acme/x:dev"
	r.private["ghcr.io/acme/x:dev"] = ""
	r.docker.reply["docker image inspect --format {{json .Identity}} ghcr.io/acme/x:dev"] = dockerx.Result{Out: built}
	r.env.Stdin = lines("", "", "", "", "1", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("Connexion réussie : l'image d'app est lisible.")
	r.mustNot("Ce compte ne peut pas lire")
}

// ── détail ──

type slowRegistry struct{ asked atomic.Int32 }

func (s *slowRegistry) Available(image string) (bool, error) {
	s.asked.Add(1)
	if image == "lente" {
		time.Sleep(300 * time.Millisecond)
	}
	return true, nil
}

func TestReadableDoesNotWaitForASilentRegistry(t *testing.T) {
	s := &slowRegistry{}
	start := time.Now()
	got := readable(s, []string{"a", "lente", "b"}, 100*time.Millisecond)
	if took := time.Since(start); took > 250*time.Millisecond || !reflect.DeepEqual(got, map[string]bool{"a": true, "b": true}) {
		t.Fatalf("%v en %v", got, took)
	}
	many := make([]string, 50)
	for i := range many {
		many[i] = fmt.Sprint(i)
	}
	if got := readable(s, many, time.Second); len(got) != 50 || s.asked.Load() != 53 {
		t.Fatalf("%d réponses, %d demandes", len(got), s.asked.Load())
	}
	if got := readable(s, nil, time.Second); len(got) != 0 {
		t.Fatal("aucune image")
	}
}

func TestLoginNeedReadsWell(t *testing.T) {
	for want, n := range map[string]loginNeed{
		"l'image de blog":                                        {apps: []string{"blog"}, images: []string{"a"}},
		"les images de blog, d'agenda et de wiki":                {apps: []string{"blog", "agenda", "wiki"}, images: []string{"a", "b"}},
		"les images de b, d'a, de c et de 2 autres applications": {apps: []string{"b", "a", "c", "d", "e"}, images: []string{"a", "b"}},
	} {
		if got := n.what(); got != want {
			t.Errorf("obtenu %q, attendu %q", got, want)
		}
	}
}

// Le fichier d'un autre compte garde son propriétaire, et une erreur ne montre pas le contenu.
func TestSaveLoginErrorsNeverQuoteTheFile(t *testing.T) {
	r := newRig(t, "")
	p := toolPaths(r.env, globals{})
	os.MkdirAll(p.DockerConfig, 0o700)
	os.WriteFile(r.credsFile(), []byte(`{"auths": SECRET`), 0o600)
	err := saveLogin(p, login{host: "ghcr.io", user: "moi", pass: "SECRET-bon"})
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "contenu illisible") {
		t.Fatalf("erreur : %v", err)
	}
	if b, _ := os.ReadFile(r.credsFile()); string(b) != `{"auths": SECRET` {
		t.Fatalf("fichier modifié : %s", b)
	}
	os.WriteFile(r.credsFile(), []byte(`{"auths":{"quay.io":{"auth":"eDp5"}},"HttpHeaders":{"X":"1"}}`), 0o644)
	if err := saveLogin(p, login{host: "ghcr.io", user: "moi", pass: "b"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(r.credsFile())
	var got map[string]map[string]any
	if json.Unmarshal(b, &got) != nil || len(got["auths"]) != 2 || got["HttpHeaders"]["X"] != "1" {
		t.Fatalf("fichier : %s", b)
	}
	if fi, _ := os.Stat(r.credsFile()); fi.Mode().Perm() != 0o600 {
		t.Fatalf("droits : %v", fi.Mode())
	}
}

func TestAccountInputIsShownAndKeepsItsEnd(t *testing.T) {
	in := &secretInput{label: "Compte", title: "Compte pour ghcr.io", hint: "nom d'utilisateur", empty: "revenir", shown: true}
	p := ttyPalette(80)
	mustHave(t, ansi.ReplaceAllString(strings.Join(in.lines(p, 80), "\n"), ""), "nom d'utilisateur", "Entrée  revenir")
	for _, k := range strings.Repeat("a", 200) + "fin" {
		in.key(string(k))
	}
	for _, l := range in.lines(p, 80) {
		if visible(l) >= 80 {
			t.Fatalf("ligne trop longue : %q", l)
		}
	}
	mustHave(t, strings.Join(in.lines(p, 80), "\n"), "…a", "afin")
	in.buf = "moi"
	in.key("\r")
	mustHave(t, ansi.ReplaceAllString(strings.Join(in.lines(p, 80), "\n"), ""), "✓ Compte               moi")
}
