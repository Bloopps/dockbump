package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/stacks"
)

// Sans sudo, l'état (700, root) est illisible : une phrase et la commande à relancer, pas des erreurs de droits en série.
func TestCommandsAskForSudoWhenTheStateIsNotReadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lit tout")
	}
	r := newRig(t, "[edge]\n")
	r.env.Euid = func() int { return 1000 }
	if err := os.Chmod(r.stateDir, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(r.stateDir, 0o700)
	for cmd, want := range map[string]string{"check": "sudo dockbump check\n", "validate": "sudo dockbump validate\n",
		"now edge --yes": "sudo dockbump now edge --yes\n", "revert edge": "sudo dockbump revert edge\n", "set-webhook": "sudo dockbump set-webhook\n", "login ghcr.io": "sudo dockbump login ghcr.io\n", "edit": "sudo dockbump edit\n"} {
		r.fresh()
		if code := r.run(strings.Fields(cmd)...); code != 1 || !strings.Contains(r.errOut.String(), want) || r.out.Len() > 0 {
			t.Errorf("%s : code %d\n%s%s", cmd, code, r.out, r.errOut)
		}
	}
	r.fresh()
	if r.run("version") != 0 {
		t.Error("version n'a besoin de rien")
	}
	if len(r.detected) != 0 {
		t.Error("rien n'est lancé")
	}
	os.Chmod(r.stateDir, 0o700)
	r.fresh()
	r.run("validate")
	if strings.Contains(r.errOut.String(), "droits d'administrateur") {
		t.Error("état accessible (essai dans un dossier à soi) : rien à redire")
	}
}

// Un passage automatique qui ne peut pas lire sa configuration le dit une fois, par notification ; pas à chaque heure.
func TestABrokenConfigurationIsNotifiedOnce(t *testing.T) {
	var bodies []string
	status := 204
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.WriteHeader(status)
	}))
	defer srv.Close()
	r := newRig(t, "")
	url := srv.URL + "/secret-jeton"
	old := filepath.Join(r.cfgDir, "discord_webhook")
	os.WriteFile(old, []byte(url+"\n"), 0o600)
	os.WriteFile(filepath.Join(r.cfgDir, "updates.toml"), []byte("[settings]\n"), 0o644)
	r.run("check")
	if len(bodies) != 0 {
		t.Fatal("à la main : l'erreur est à l'écran, pas de notification")
	}
	r.vars["INVOCATION_ID"] = "abc"
	r.run("--dry-run", "run")
	if len(bodies) != 0 {
		t.Fatal("simulation : rien ne part")
	}
	status = 500
	r.run("check")
	n := len(bodies)
	status = 204
	for range 3 {
		if code := r.run("check"); code != 2 {
			t.Fatalf("code %d", code)
		}
	}
	if len(bodies) != n+1 || n == 0 {
		t.Fatalf("envois : %d (dont %d refusés), un seul réussi attendu", len(bodies), n)
	}
	for _, want := range []string{"vérifications arrêtées", "updates.toml", "sudo dockbump init"} {
		if !strings.Contains(bodies[n], want) {
			t.Errorf("%q absent de %s", want, bodies[n])
		}
	}
	r.mustNot("secret-jeton")
	// une autre erreur : une autre annonce, par le nouveau webhook s'il existe
	os.WriteFile(filepath.Join(r.cfgDir, "webhook"), []byte(url+"\n"), 0o600)
	os.WriteFile(filepath.Join(r.cfgDir, "webhook.format"), []byte("json\n"), 0o600)
	r.writeCfg("[edge]\nmode = \"rapide\"\n")
	r.run("check")
	r.run("check")
	if len(bodies) != n+2 || !strings.Contains(bodies[n+1], "[edge]") {
		t.Fatalf("seconde erreur : %d envois %v", len(bodies), bodies)
	}
	// réparé puis cassé de nouveau : annoncé de nouveau
	r.record()
	r.writeCfg("[edge]\n")
	r.run("check")
	if _, there := exists(filepath.Join(r.stateDir, "config-error")); there {
		t.Fatal("configuration réparée : l'annonce est oubliée")
	}
	r.writeCfg("[edge]\nmode = \"rapide\"\n")
	r.run("check")
	if len(bodies) != n+3 {
		t.Fatalf("erreur revenue : %d envois", len(bodies))
	}
}

const oldFile = `config_version = 2
[settings]
default_cooldown = "7d"
window = "02:00-05:00"
[[service]]
name = "edge"
compose_dir = "/srv/edge"
service = "traefik"
mode = "auto"
[[service]]
name = "web"
compose_dir = "/srv/app/"
service = "web"
mode = "manual"
cooldown = "1d"
window = ""
smoke_url = "https://exemple.fr/"
[[service]]
name = "parti"
compose_dir = "/srv/parti"
service = "x"
mode = "auto"
`

// Une installation 0.1 est reprise : piles, modes, délais, fenêtres et webhook ; « other », que l'ancien fichier ne suivait pas,
// ne l'est toujours pas. L'ancien fichier n'est pas touché.
func TestInitTakesOverAVersion01Installation(t *testing.T) {
	for _, args := range [][]string{{"init", "--yes"}, {"init"}} {
		r := newInitRig(t)
		old := filepath.Join(r.cfgDir, "updates.toml")
		os.WriteFile(old, []byte(oldFile), 0o644)
		const url = "https://discord.com/api/webhooks/123456789012345678/AbCdEfGhIjKlMnOpQrStUvWxYz0123456789_-abcDEF"
		os.WriteFile(filepath.Join(r.cfgDir, "discord_webhook"), []byte(url+"\n"), 0o600)
		r.env.Stdin = lines("", "", "", "") // Entrée partout : les choix de la 0.1
		if code := r.run(args...); code != 0 {
			t.Fatalf("%v : code %d\n%s", args, code, r.out)
		}
		got := r.read()
		if !strings.Contains(got, "delai = \"7d\"\n") || !strings.Contains(got, "\nfenetre = \"02:00-05:00\"\n") ||
			!strings.HasSuffix(got, "\n[app]\nmode = \"manual\"\n\n[app.web]\ndelai = \"1d\"\nfenetre = \"\"\n\n[edge]\nmode = \"auto\"\n") {
			t.Fatalf("%v : fichier\n%s", args, got)
		}
		b, _ := os.ReadFile(filepath.Join(r.cfgDir, "webhook"))
		fi, _ := os.Stat(filepath.Join(r.cfgDir, "webhook"))
		if string(b) != url+"\n" || fi.Mode().Perm() != 0o600 {
			t.Fatal("webhook non repris en 600")
		}
		r.must("à revoir avec sudo dockbump edit : smoke_url")
		r.must("Adresse de notification de la version 0.1 reprise")
		r.mustNot("AbCdEf")
		r.mustNot("Activer les notifications")
		if b, _ := os.ReadFile(old); string(b) != oldFile {
			t.Fatal("ancien fichier modifié")
		}
	}
	r := newInitRig(t) // ancien fichier illisible, ou d'un autre serveur : init repart de zéro
	os.WriteFile(filepath.Join(r.cfgDir, "updates.toml"), []byte("[[service]]\nname = \"x\"\ncompose_dir = \"/ailleurs\"\nservice = \"x\"\nmode = \"auto\"\n"), 0o644)
	if code := r.run("init", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.mustNot("repris de")
	if strings.Contains(r.read(), "mode = \"auto\"") {
		t.Fatal("rien à reprendre : jamais auto")
	}
}

// Le dossier du verrou est recréé s'il manque, et n'est pas dans /run (systemd l'y effacerait après chaque passage).
func TestTheLockFolderIsCreatedWhenMissing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "etat", "lock")
	unlock, err := lock(p)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if strings.HasPrefix(toolPaths(&Env{Getenv: func(string) string { return "" }}, globals{}).Lock, "/run") {
		t.Fatal("verrou dans /run")
	}
}

// À toute largeur, l'écran de init tient dans le terminal, sauf les commandes, jamais coupées.
func TestInitScreensFitTheTerminal(t *testing.T) {
	for _, w := range []int{60, 80, 100, 120} {
		var out []string
		log := func(s string) { out = append(out, strings.Split(s, "\n")...) }
		pal := palette{width: w, flat: true}
		problemLines(pal, check{label: "Lecture des registres", detail: strings.Repeat("détail assez long ", 9), fix: ""}, log)
		r := newBareRig(t)
		pths := toolPaths(r.env, globals{})
		st := &setup{env: r.env, pal: pal, run: r.docker, p: pths, ck: &checker{run: r.docker, paths: pths, getenv: r.env.Getenv, dial: r.env.Dial,
			trusted: r.env.CheckTrusted}, log: log, pr: newPrompter(r.env), started: true, page: true}
		st.steps, _ = installPlan(r.env, pths)
		for i := range st.steps { // les vrais chemins, pas ceux du dossier de test
			st.steps[i].path = strings.Replace(st.steps[i].path, r.dir, "", 1)
		}
		cands := pickCands()
		cands[0].chosen, cands[2].chosen, cands[2].mode, cands[2].delay = true, true, "auto", "14d"
		stacksTable(pal, cands, log)
		r.env.IsTerminal = func(io.Reader) bool { return true }
		r.env.ReadHidden = func(string) (string, error) { return "", nil }
		if err := st.alertQuestion(); err != nil {
			t.Fatal(err)
		}
		_ = st.agree("Récapitulatif", "Installer ?", st.recap([]*candidate{cands[0], cands[2]}, "3d", "02:00-05:00", true))
		st.done("Installation terminée")
		for _, l := range out {
			if visible(l) >= w && !strings.Contains(l, "sudo ") {
				t.Errorf("%d colonnes : ligne de %d : %q", w, visible(l), l)
			}
		}
		l := newPickList(groupedCands(), defaultDelay)
		keys(l, " ") // le délai ne se règle qu'en automatique
		screen := strings.Join(l.lines(palette{}, w), "\n")
		for _, k := range pickKeys {
			if !strings.Contains(screen, k) {
				t.Errorf("%d colonnes : touche %q absente\n%s", w, k, screen)
			}
		}
		l.cur = -1
		if strings.Contains(strings.Join(l.lines(palette{}, w), "\n"), "Entrée valider") {
			t.Error("écran final : plus de touches")
		}
		c := &choice{title: "2/4  Quand une nouvelle version sort", text: []string{strings.Repeat("un texte ", 20)}, opts: []reply{
			{"Prévenir, sans installer", "recommandé"}, {"Installer automatiquement", "après un délai de sécurité"}}}
		for _, s := range c.lines(palette{flat: true}, w) {
			if visible(s) >= w {
				t.Errorf("question, %d colonnes : %q", w, s)
			}
		}
	}
}

// Un service que l'ancien fichier ne suivait pas reste de côté ; sans mode écrit, c'est notify (le défaut de la 0.1), jamais auto.
func TestLegacyChoicesNeverFollowOrInstallMore(t *testing.T) {
	f := filepath.Join(t.TempDir(), "updates.toml")
	os.WriteFile(f, []byte("[[service]]\nname = \"w\"\ncompose_dir = \"/srv/duo\"\nservice = \"web\"\n"), 0o644)
	cands := describeCandidates([]*stacks.Stack{{Name: "duo", Services: []*stacks.Service{stackSvc("duo", "web", "a:1"), stackSvc("duo", "api", "b:1")}}})
	if legacyChoices(f, cands) == nil {
		t.Fatal("ancien fichier non reconnu")
	}
	if got := initText(cands, "2026-12-22", "3d", "", ""); !strings.HasSuffix(got, "\n[duo]\nmode = \"notify\"\nignorer = [\"api\"]\n") {
		t.Fatalf("fichier :\n%s", got)
	}
}

// Seul le minuteur peut attendre la fin de l'heure de GitHub : à la main, la commande répond tout de suite.
func TestOnlyTheTimerMayWaitForGitHub(t *testing.T) {
	r := newRig(t, "[app]\n")
	_, deps := r.record()
	for _, id := range []string{"", "abc"} {
		for _, cmd := range []string{"run", "check"} {
			r.vars["INVOCATION_ID"] = id
			if rc := r.run(cmd); rc != 0 {
				t.Fatalf("%s : code %d", cmd, rc)
			}
			if deps.Patient != (id != "") {
				t.Errorf("%s, INVOCATION_ID=%q : patient %v", cmd, id, deps.Patient)
			}
		}
	}
}
