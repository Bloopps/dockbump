package cli

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
)

func ttyPalette(width int) palette { return palette{on: true, tty: true, flat: true, width: width} }

// Tous les écrans, à toute largeur, avec ou sans couleurs, sur un terminal haut ou bas : les bords sont alignés, rien ne dépasse, et
// un écran que l'on parcourt ne dépasse jamais la hauteur (le redessin remonterait trop haut).
func TestFramesAreAligned(t *testing.T) {
	const long = "un texte assez long pour être replié plusieurs fois, même sur un terminal large, sans jamais toucher le bord droit du cadre"
	for _, on := range []bool{true, false} {
		for _, w := range []int{0, 40, 60, 80, 100, 140} {
			for _, h := range []int{0, 16, 24, 50} {
				p := ttyPalette(w)
				p.on = on
				low := h > 0 && h < lowScreen
				alerts := &secretInput{step: progress{3, 4}, title: "Notifications", text: []string{long}, warn: long, buf: strings.Repeat("x", 300), low: low}
				ask := &choice{step: progress{2, 4}, title: "Quand une nouvelle version sort", opts: []reply{{"Me prévenir", "recommandé"}, {"Installer", long}}, low: low}
				simple, detail := newPickList(pickCands(), defaultDelay), newPickList(groupedCands(), defaultDelay)
				simple.simple, simple.step, simple.height, detail.height = true, progress{1, 4}, h, h
				keys(detail, "\x1b[B", "\x1b[C", "\x1b[B", " ")
				open := newPickList(groupedCands(), defaultDelay)
				open.simple, open.step, open.height = true, progress{1, 4}, h
				keys(open, "\x1b[B", "\x1b[C", "\x1b[B", " ")
				m := testMenu(t, menuFile, "réponse illisible")
				m.height = h
				openRow(t, m, "edge")
				goTo(t, m, "Plugins")
				var view, gone []string
				renderView(p, sampleView(), "check", time.Date(2026, 12, 19, 10, 42, 0, 0, time.UTC), "/x", w, func(s string) { view = append(view, s) })
				(&uninstallPlan{binary: []string{"/usr/local/sbin/dockbump"}, kept: []string{"/etc/dockbump"},
					groups: []removal{{what: "historique, identifiants de registre et copies de sauvegarde", dirs: []string{"/var/lib/dockbump"}, data: true}}}).show(p, true, func(s string) { gone = append(gone, strings.Split(s, "\n")...) })
				moving := map[string][]string{"adresse": alerts.lines(p, w), "question": ask.lines(p, w), "liste": simple.lines(p, w), "détail": detail.lines(p, w), "services": open.lines(p, w), "menu": m.lines(p, w)}
				fixed := map[string][]string{"check": view, "changements": m.summary(p), "uninstall": gone}
				for name, ls := range moving {
					if h > 0 && w >= 80 && len(ls) >= h {
						t.Errorf("%s : %d lignes sur un terminal de %d", name, len(ls), h)
					}
					fixed[name] = ls
				}
				for name, ls := range fixed {
					edge := 0
					for _, l := range ls {
						plain := ansi.ReplaceAllString(l, "")
						if strings.Contains(l, "\x1b") && !on {
							t.Fatalf("%s : couleur malgré NO_COLOR : %q", name, l)
						}
						if strings.Contains(plain, "sudo ") || strings.Contains(plain, "https://") { // jamais coupés
							continue
						}
						if w > 0 && visible(l) >= w {
							t.Errorf("%s, %d colonnes : ligne de %d : %q", name, w, visible(l), plain)
						}
						if !strings.HasPrefix(plain, " │") && !strings.HasPrefix(plain, " ╭") && !strings.HasPrefix(plain, " ╰") {
							continue
						}
						if edge == 0 {
							edge = visible(l)
						}
						if visible(l) != edge || !strings.ContainsAny(plain[len(plain)-3:], "│╮╯") {
							t.Errorf("%s, %d colonnes : bord droit décalé : %q", name, w, plain)
						}
					}
					if edge == 0 {
						t.Errorf("%s : pas de cadre", name)
					}
				}
			}
		}
	}
}

// Sans couleurs, la ligne choisie se voit quand même ; une réponse donnée tient en une ligne.
func TestFramedChoice(t *testing.T) {
	c := yesNo("Voir la page ?", 1, "Texte.")
	c.label, c.step = "Page web", progress{4, 4}
	p := palette{tty: true, flat: true, width: 60}
	got := strings.Join(c.lines(p, 60), "\n")
	mustHave(t, got, "╭─ dockbump installation ", " 4 sur 4 ─╮", "│  ━━━", "│  Voir la page ?", "│    Oui ", "│  ▌ Non ", "[↑↓] choisir  [Entrée] valider  [q] quitter")
	c.key("\r")
	if got := strings.Join(c.lines(p, 60), "\n"); got != " ✓ Page web             Non" {
		t.Errorf("réponse : %q", got)
	}
	l := newPickList(pickCands(), defaultDelay)
	l.simple, l.label, l.cur = true, "Applications", -1
	if got := strings.Join(l.lines(p, 60), "\n"); got != " ✓ Applications         app, edge" {
		t.Errorf("réponse : %q", got)
	}
	long := "sudo " + strings.Repeat("x", 80) // une commande trop longue passe par-dessus le bord, sans rien derrière : elle se copie entière
	if got := p.screen(60, 60).bar(long); got != " │  "+long {
		t.Errorf("commande : %q", got)
	}
	p.on = true // le surlignage tient jusqu'au bout de la ligne, même après un texte coloré
	if got := p.screen(60, 60).row(true, p.dim("gris")+" suite"); strings.Count(got, "48;5;237") != 3 {
		t.Errorf("surlignage : %q", got)
	}
}

// Sur un terminal trop bas, le récapitulatif est écrit en entier avant la question : rien n'est accepté sans avoir pu être lu.
func TestARecapTallerThanTheTerminalIsShownFirst(t *testing.T) {
	recap := func() *choice {
		c := &choice{title: "Récapitulatif", opts: []reply{{label: "Installer"}, {label: "Annuler"}}}
		for range 15 {
			c.body = append(c.body, "une ligne")
		}
		return c
	}
	p := ttyPalette(80)
	var out []string
	log := func(s string) { out = append(out, s) }
	c := recap()
	if c.spill(p, 80, 50, log); len(out) != 0 || len(c.body) != 15 {
		t.Fatalf("assez haut : rien n'est écrit avant : %q", out)
	}
	c.spill(p, 80, 20, log)
	if got := strings.Join(out, "\n"); strings.Count(got, "une ligne") != 15 || !strings.Contains(got, "╯") {
		t.Fatalf("récapitulatif incomplet :\n%s", got)
	}
	ls := c.lines(p, 80)
	mustHave(t, strings.Join(ls, "\n"), "Installer ?", "Annuler")
	if len(ls) >= 20 {
		t.Fatalf("%d lignes sur un terminal de 20", len(ls))
	}
}

// L'adresse des alertes contient un secret : l'écran n'en montre que la longueur.
func TestSecretInputNeverShowsItsContent(t *testing.T) {
	in := &secretInput{label: "Notifications", title: "Notifications", hint: "adresse du webhook", empty: "configurer plus tard"}
	p := ttyPalette(80)
	mustHave(t, ansi.ReplaceAllString(strings.Join(in.lines(p, 80), "\n"), ""), "adresse du webhook", "Entrée  configurer plus tard")
	for _, k := range strings.Split("https://hôte/SECRET", "") {
		if in.key(k) != keyContinue {
			t.Fatalf("touche %q", k)
		}
	}
	in.key("\x1b[A") // une flèche n'est pas du texte
	if in.buf != "https://hôte/SECRET" {
		t.Fatalf("saisie : %q", in.buf)
	}
	in.key("\x7f")
	screen := strings.Join(in.lines(p, 80), "\n")
	mustHave(t, screen, strings.Repeat("•", 18), "valider")
	if in.key("\r") != keyDone {
		t.Fatal("Entrée valide")
	}
	screen += strings.Join(in.lines(p, 80), "\n")
	for _, no := range []string{"SECRE", "hôte", "https", strings.Repeat("•", 19)} {
		if strings.Contains(screen, no) {
			t.Errorf("%q ne doit pas être montré :\n%s", no, screen)
		}
	}
	if in.key("\x15"); in.buf != "" || in.key("\x7f") != keyContinue || in.key("\x03") != keyQuit {
		t.Fatal("Ctrl-U efface, Ctrl-C quitte")
	}
	for range secretMax + 10 {
		in.key("a")
	}
	if len(in.buf) != secretMax {
		t.Fatalf("saisie bornée : %d", len(in.buf))
	}
}

// atTerminal : un rig dont la sortie passe pour un terminal ; les réponses aux questions, puis aux demandes d'adresse.
func atTerminal(t *testing.T, r *rig, replies []int, addresses ...string) (asked *[]string, output func() string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tty")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	r.env.Stdout = f
	r.env.IsTerminal = func(io.Reader) bool { return true }
	asked = r.screens(func(*pickList) {}, nil, replies...)
	r.env.AskSecret = func(p palette, in *secretInput) error {
		*asked = append(*asked, in.title+in.warn)
		if len(addresses) == 0 {
			return errQuit
		}
		in.buf, addresses, in.done = addresses[0], addresses[1:], true
		return nil
	}
	return asked, func() string { b, _ := os.ReadFile(path); return ansi.ReplaceAllString(string(b), "") }
}

// Au terminal, l'accord se donne dans le cadre du récapitulatif : « Annuler », ou quitter, n'installe et n'écrit rien.
func TestInitAtTheTerminalNeedsTheAgreement(t *testing.T) {
	for name, c := range map[string]struct {
		replies []int
		want    bool
	}{"installer": {[]int{0, byMessage, 0}, true}, "annuler": {[]int{0, byMessage, 1}, false}, "quitter": {[]int{0, byMessage}, false}} {
		r := newBareRig(t)
		url, hits := hookServer(t)
		asked, output := atTerminal(t, r, c.replies, "pas une adresse SECRET-TOKEN", url)
		code := r.run("init")
		_, there := exists(r.env.InstallBin)
		if (code == 0) != c.want || there != c.want || (r.webhook() == url+"\n") != c.want || slices.Contains(r.docker.mutated, enableTimer) != c.want {
			t.Fatalf("%s : code %d, installé %v, adresse %q, %v\n%s", name, code, there, r.webhook(), r.docker.mutated, output())
		}
		if len(*asked) != 5 || (*asked)[4] != "Récapitulatif" || !strings.Contains((*asked)[3], "non valide") || len(*hits) != 1 {
			t.Fatalf("%s : écrans %q, messages %v", name, *asked, *hits)
		}
		mustHave(t, output(), "✓ Notifications        webhook, message de test envoyé")
		if strings.Contains(output(), "SECRET") {
			t.Fatal("adresse affichée")
		}
		if c.want {
			mustHave(t, output(), "╭─ ✓ Installation terminée ")
		} else {
			mustHave(t, output(), "Installation annulée. Rien n'a été modifié.")
		}
	}
	r := newBareRig(t) // simulation : la question est montrée, l'accord n'écrit rien
	_, output := atTerminal(t, r, []int{0, byMessage, 0}, "")
	if code := r.run("--dry-run", "init"); code != 0 || len(r.docker.mutated) != 0 {
		t.Fatalf("simulation : code %d, %v", code, r.docker.mutated)
	}
	if _, there := exists(r.env.InstallBin); there {
		t.Fatal("simulation : rien n'est installé")
	}
	mustHave(t, output(), "✓ Notifications        à configurer plus tard", "Simulation : rien n'a été modifié.")
	r = newBareRig(t) // réglages gardés : l'accord aussi
	os.MkdirAll(r.cfgDir, 0o755)
	r.writeCfg("[edge]\n")
	_, output = atTerminal(t, r, []int{1})
	if code := r.run("init"); code != 1 || len(r.docker.mutated) != 0 {
		t.Fatalf("refus : code %d, %v\n%s", code, r.docker.mutated, output())
	}
}

// Un message de test qui ne part pas : l'écran revient, dit pourquoi, et Entrée garde l'adresse.
func TestInitAtTheTerminalKeepsAnUnreachableAddress(t *testing.T) {
	r := newInitRig(t)
	asked, output := atTerminal(t, r, []int{0, byMessage, 0}, "http://127.0.0.1:1/hook/x", "")
	if code := r.run("init"); code != 0 || r.webhook() != "http://127.0.0.1:1/hook/x\n" {
		t.Fatalf("code %d, adresse %q\n%s", code, r.webhook(), output())
	}
	if !strings.Contains((*asked)[3], "Le message de test n'a pas pu être envoyé") {
		t.Fatalf("écrans : %q", *asked)
	}
	mustHave(t, output(), "⚠ Notifications        adresse conservée, message de test non envoyé")
}

// Ce qui demande l'attention a son propre cadre.
func TestInitAtTheTerminalFramesTheWarnings(t *testing.T) {
	r := newInitRig(t)
	installEverything(r)
	r.docker.reply["docker ps -q --no-trunc"] = dockerx.Result{Out: "a1\n"}
	r.docker.reply["docker inspect --format {{.Name}} {{.Config.Image}} a1"] = dockerx.Result{Out: "/tower ghcr.io/nicholas-fedor/watchtower:latest\n"}
	_, output := atTerminal(t, r, nil)
	if code := r.run("init", "--yes", "--mode", "auto"); code != 0 {
		t.Fatalf("code %d\n%s", code, output())
	}
	mustHave(t, output(), "╭─ Applications détectées ", "╭─ Récapitulatif ", "╭─ Points d'attention ", "│    sudo docker stop tower ")
}

func TestPaletteFollowsTheTerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, c := range []struct {
		vars           map[string]string
		tty            bool
		on, box, light bool
	}{
		{nil, true, true, true, false},
		{map[string]string{"COLORFGBG": "0;15"}, true, true, true, true},
		{map[string]string{"COLORFGBG": "15;default;0"}, true, true, true, false},
		{map[string]string{"COLORFGBG": "n'importe quoi"}, true, true, true, false},
		{map[string]string{"NO_COLOR": "1"}, true, false, true, false},
		{map[string]string{"TERM": "dumb"}, true, false, false, false},
		{nil, false, false, false, false},
	} {
		p := newPalette(&Env{Stdout: f, Getenv: func(k string) string { return c.vars[k] }, IsTerminal: func(io.Reader) bool { return c.tty }})
		if p.on != c.on || p.tty != c.box || p.light != c.light || p.screen(80, 80).frame != c.box {
			t.Errorf("%v, terminal %v : %+v", c.vars, c.tty, p)
		}
	}
	for s, want := range map[string]int{"abc": 3, "é✓⚠│": 4, "🔒": 2, "⏳": 2, "\x1b[1mx\x1b[0m": 1, "e\u0301": 1, "漢字": 4} {
		if visible(s) != want {
			t.Errorf("%q : %d colonnes, attendu %d", s, visible(s), want)
		}
	}
	if got := cut("\x1b[2mabcdef\x1b[0m", 4); got != "\x1b[2mabc\x1b[0m…" || cut("a🔒b", 3) != "a…" || cut("abc", 3) != "abc" {
		t.Errorf("coupé : %q", got)
	}
}

// Au terminal, tout commence dans la même colonne que les cadres : aucune ligne n'est collée au bord gauche.
func TestEveryLineAtTheTerminalHasTheMarginOfTheFrames(t *testing.T) {
	const cfg = "[app]\nmode = \"notify\"\n"
	for _, c := range []struct {
		name    string
		rig     func(*testing.T) *rig
		replies []int
		in      string
		args    []string
	}{
		{"list", nil, nil, "", []string{"list"}},
		{"list --details", nil, nil, "", []string{"list", "--details"}},
		{"list --all", nil, nil, "", []string{"list", "--all"}},
		{"validate", nil, nil, "", []string{"validate"}},
		{"add", nil, nil, "", []string{"add", "edge", "--yes"}},
		{"add, question", nil, nil, "n\n", []string{"add", "edge"}},
		{"add, déjà suivie", nil, nil, "", []string{"add", "app", "--yes"}},
		{"add, inconnue", nil, nil, "", []string{"add", "absente"}},
		{"add, simulation", nil, nil, "", []string{"--dry-run", "add", "edge"}},
		{"delete", nil, nil, "", []string{"delete", "app", "--yes"}},
		{"edit, quitter", nil, nil, "", []string{"edit"}},
		{"hold", nil, nil, "", []string{"hold", "app"}},
		{"unhold", nil, nil, "", []string{"unhold", "app"}},
		{"check", nil, nil, "", []string{"check"}},
		{"now, simulation", nil, nil, "", []string{"--dry-run", "now", "app"}},
		{"revert", nil, nil, "", []string{"revert", "app", "--yes"}},
		{"notify-test", nil, nil, "", []string{"notify-test"}},
		{"migrate", nil, nil, "", []string{"migrate", "--yes"}},
		{"init --check", nil, nil, "", []string{"init", "--check"}},
		{"init, déjà installé", nil, nil, "", []string{"init"}},
		{"login, rien à lire", nil, nil, "", []string{"login", "registry.example"}},
		{"uninstall, tout", uninstallRig, []int{0}, "", []string{"uninstall"}},
		{"uninstall, garder", uninstallRig, []int{1}, "", []string{"uninstall"}},
		{"uninstall, annuler", uninstallRig, []int{2}, "", []string{"uninstall"}},
		{"uninstall, simulation", uninstallRig, nil, "", []string{"--dry-run", "uninstall"}},
		{"commande inconnue", nil, nil, "", []string{"chekc"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var r *rig
			if c.rig != nil {
				r = c.rig(t)
			} else {
				r = newRig(t, cfg)
			}
			_, output := atTerminal(t, r, c.replies)
			r.env.Stderr = r.env.Stdout
			r.env.EditMenu = func(palette, *menu) error { return errQuit }
			r.env.Stdin = strings.NewReader(c.in)
			r.run(c.args...)
			out := output()
			if strings.TrimSpace(out) == "" {
				t.Fatal("rien d'écrit")
			}
			for _, l := range strings.Split(out, "\n") {
				l = strings.TrimPrefix(l, "\r") // la ligne d'attente effacée
				text := strings.TrimLeft(l, " ")
				if margin := len(l) - len(text); l != "" && margin == 0 || margin != 1 && strings.ContainsAny(string([]rune(text + " ")[0]), "╭│╰✓✗⚠·") {
					t.Errorf("marge de %d : %q", margin, l)
				}
			}
		})
	}
}
