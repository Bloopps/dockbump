package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Revenir en arrière dans init : Échap ramène à la question précédente, sa réponse proposée d'avance.

// turn : un écran attendu, par son titre, et ce qu'on y fait : un int (le choix), enter ou enterText (Entrée, sur la réponse attendue), une
// string (la saisie), une func(*pickList), ou goBack (Échap).
type turn struct {
	title string
	do    any
}

type (
	enter     int
	enterText string
	goBack    struct{}
)

// plays joue ces écrans dans l'ordre, au terminal, et rend de quoi lire l'écran à la fin.
func (r *rig) plays(turns ...turn) (screen func() string) {
	t := r.t
	t.Helper()
	path := filepath.Join(t.TempDir(), "tty")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.Close()
		if len(turns) > 0 {
			t.Errorf("écrans jamais montrés : %v", turns)
		}
	})
	r.env.Stdout = f
	r.env.IsTerminal = func(io.Reader) bool { return true }
	var last progress
	dropped := 0 // l'adresse des messages, annoncée avec la question d'avant, que la réponse a pu retirer
	next := func(title string, step progress, back bool) any {
		if r.steps = append(r.steps, title+" "+step.String()); title == qRecap {
			if left := last.total - last.n; left != 0 && left != dropped { // toutes les questions annoncées ont été posées
				t.Errorf("dernière question avant le récapitulatif : %v", last)
			}
		} else if last = step; step.total > 0 && (step.n < 1 || step.n > step.total) {
			t.Errorf("%q : numéro %v", title, step)
		}
		if len(turns) == 0 {
			t.Errorf("écran en trop : %q", title)
			return nil
		}
		x := turns[0]
		turns = turns[1:]
		if x.title != title {
			t.Errorf("écran %q, attendu %q", title, x.title)
			return nil
		}
		if _, ok := x.do.(goBack); ok && !back {
			t.Errorf("%q : Échap n'y est pas proposé", title)
		}
		if title != qRecap {
			dropped = 0
		}
		if title == qTell && (x.do == byPage || x.do == byNothing) {
			dropped = 1
		}
		return x.do
	}
	left := func(ls []string) error { // ce qu'un écran laisse derrière lui
		for _, l := range ls {
			fmt.Fprintln(f, l)
			r.env.shown++
		}
		return nil
	}
	r.env.PickStacks = func(p palette, l *pickList) error {
		switch do := next(l.title, l.step, l.back).(type) {
		case goBack:
			return errBack
		case func(*pickList) int:
			if do(l) == keyAside {
				return errAside
			}
			l.cur = -1
			return left(l.lines(p, 100))
		case func(*pickList):
			do(l)
			l.cur = -1
			return left(l.lines(p, 100))
		}
		return errQuit
	}
	r.env.Choose = func(p palette, c *choice) error {
		switch do := next(c.title, c.step, c.back).(type) {
		case goBack:
			return errBack
		case int:
			c.cur = do
		case enter:
			if c.cur != int(do) {
				t.Errorf("%q : réponse %d proposée, attendue %d", c.title, c.cur, do)
			}
		default:
			return errQuit
		}
		c.done = true
		return left(c.lines(p, 100))
	}
	r.env.AskSecret = func(p palette, in *secretInput) error {
		switch do := next(in.title, in.step, in.back).(type) {
		case goBack:
			return errBack
		case enterText:
			if in.buf != string(do) {
				t.Errorf("%q : %q proposé, attendu %q", in.title, in.buf, do)
			}
			in.done = true
			return left(in.lines(p, 100))
		case string:
			if in.dial == nil {
				in.buf = do
			} else {
				dialed(in.dial, do)
				in.buf = in.dial.text()
			}
			in.done = true
			return left(in.lines(p, 100))
		}
		return errQuit
	}
	return func() string { b, _ := os.ReadFile(path); return screenOf(string(b)) }
}

// screenOf : ce qu'un terminal montrerait à la fin de ce texte (lignes sautées, effacées, remontées).
func screenOf(raw string) string {
	rows, y, x := [][]rune{nil}, 0, 0
	for len(raw) > 0 {
		if loc := ansi.FindStringIndex(raw); loc != nil && loc[0] == 0 {
			seq := raw[2:loc[1]]
			switch raw = raw[loc[1]:]; seq[len(seq)-1] {
			case 'A':
				n, _ := strconv.Atoi(seq[:len(seq)-1])
				y = max(0, y-n)
			case 'J':
				rows = append(rows[:y], rows[y][:min(x, len(rows[y]))])
			case 'K':
				rows[y] = nil
			}
			continue
		}
		r := []rune(raw[:min(len(raw), 4)])[0]
		switch raw = raw[len(string(r)):]; r {
		case '\n':
			if x, y = 0, y+1; y == len(rows) {
				rows = append(rows, nil)
			}
		case '\r':
			x = 0
		default:
			for len(rows[y]) <= x {
				rows[y] = append(rows[y], ' ')
			}
			rows[y][x], x = r, x+1
		}
	}
	var out []string
	for _, l := range rows {
		out = append(out, strings.TrimRight(string(l), " "))
	}
	return strings.Join(out, "\n")
}

const (
	qApps    = "Applications à suivre"
	qMode    = "Quand une nouvelle version sort"
	qEach    = "Réglages par application"
	qDelay   = "Délai avant l'installation automatique"
	qHours   = "À quel moment installer ?"
	qTell    = "Comment vous prévenir ?"
	qAlert   = "Notifications"
	qPage    = "Activer la page web ?"
	qRecap   = "Récapitulatif"
	qConnect = "Connexion à ghcr.io"
)

func TestInitGoesBackToEachQuestion(t *testing.T) {
	r := newInitRig(t)
	url, hits := hookServer(t)
	screen := r.plays(
		turn{qApps, func(l *pickList) {
			if l.back {
				t.Error("rien avant la première question")
			}
			keys(l, "\x1b[B", "\x1b[B", " ") // other décochée
		}},
		turn{qMode, 1}, turn{qDelay, 3}, turn{qHours, 1}, turn{qTell, byMessage}, turn{qAlert, url}, turn{qRecap, goBack{}},
		turn{qAlert, ""}, turn{qRecap, goBack{}}, turn{qAlert, goBack{}}, turn{qTell, goBack{}}, turn{qHours, goBack{}}, turn{qDelay, goBack{}}, turn{qMode, goBack{}}, // jusqu'au début
		turn{qApps, func(l *pickList) {
			if got := l.answer(); got != "app, edge" || l.back {
				t.Errorf("le premier choix est gardé : %q", got)
			}
			keys(l, "\x1b[B", "\x1b[B", " ")
		}},
		turn{qMode, enter(1)}, turn{qDelay, enter(3)}, turn{qHours, enter(1)}, // chaque réponse est proposée d'avance
		turn{qTell, goBack{}}, turn{qHours, goBack{}}, turn{qDelay, goBack{}},
		turn{qMode, 0}, turn{qTell, goBack{}}, turn{qMode, enter(0)}, // sans installation automatique, ni délai ni heures
		turn{qTell, enter(byMessage)}, turn{qAlert, goBack{}}, turn{qTell, byBoth}, turn{qAlert, ""}, turn{qRecap, goBack{}}, turn{qAlert, goBack{}},
		turn{qTell, enter(byBoth)}, turn{qAlert, ""}, turn{qRecap, 0})
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, screen())
	}
	// rien ne reste des réponses abandonnées : ni auto, ni 14 jours, ni plage horaire
	if got := r.read(); !strings.HasSuffix(got, initMid+"[app]\nmode = \"notify\"\n\n[edge]\nmode = \"notify\"\n\n[other]\nmode = \"notify\"\n") || strings.Contains(got, "fenetre") {
		t.Fatalf("fichier :\n%s", got)
	}
	if len(*hits) != 1 || r.webhook() != url+"\n" {
		t.Fatalf("un seul message de test, adresse gardée : %v, %q", *hits, r.webhook())
	}
	if !slices.Contains(r.docker.mutated, enablePage) {
		t.Fatal("page demandée")
	}
	got := screen()
	for _, l := range []string{"✓ Applications  ", "✓ Nouvelles versions  ", "✓ Pour vous prévenir  ", "✓ Notifications  "} {
		if strings.Count(got, l) != 1 {
			t.Errorf("%q : %d fois\n%s", l, strings.Count(got, l), got)
		}
	}
	for _, l := range []string{"✓ Délai", "✓ Heures", "message de test envoyé"} {
		if strings.Contains(got, l) {
			t.Errorf("%q devait être effacé\n%s", l, got)
		}
	}
	mustHave(t, got, "✓ Applications         app, edge, other", "✓ Pour vous prévenir   Par un message et sur une page web\n", "✓ Notifications        adresse conservée")
}

// « auto » ne vient que d'un choix : une réponse abandonnée n'en laisse rien, mais ce qui a été réglé application par application se retrouve.
func TestInitGoingBackKeepsThePerApplicationSettings(t *testing.T) {
	r := newInitRig(t)
	modes := func(want string) func(*pickList) {
		return func(l *pickList) {
			var got []string
			for _, c := range l.rows {
				got = append(got, c.mode+c.delay)
			}
			if s := strings.Join(got, " "); s != want || !l.back {
				t.Errorf("réglages %q, attendu %q", s, want)
			}
		}
	}
	screen := r.plays(turn{qApps, func(*pickList) {}}, turn{qMode, 1}, turn{qDelay, goBack{}}, turn{qMode, 2},
		turn{qEach, func(l *pickList) {
			modes("notify notify notify")(l)
			keys(l, "\x1b[B", " ") // edge en auto, 7 jours
			wait(t, l, "7d")
		}},
		turn{qHours, goBack{}}, turn{qEach, modes("notify auto7d notify")}, turn{qHours, goBack{}}, turn{qEach, goBack{}},
		turn{qMode, 0}, turn{qTell, goBack{}}, turn{qMode, 1}, turn{qDelay, 0}, turn{qHours, goBack{}}, turn{qDelay, goBack{}},
		turn{qMode, 2}, turn{qEach, modes("notify auto7d notify")}, turn{qHours, 1}, turn{qTell, byNothing}, turn{qRecap, 0})
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, screen())
	}
	if got := r.read(); !strings.HasSuffix(got, "[app]\nmode = \"notify\"\n\n[edge]\nmode = \"auto\"\ndelai = \"7d\"\n\n[other]\nmode = \"notify\"\n") ||
		!strings.Contains(got, "\ndelai = \"3d\"\n") || !strings.Contains(got, "fenetre = \"02:00-05:00\"") {
		t.Fatalf("fichier :\n%s", got)
	}
}

// Un délai réglé pour une application, puis abandonné, ne vaut plus quand tout s'installe automatiquement.
func TestInitGoingBackDropsAnAbandonedDelay(t *testing.T) {
	r := newInitRig(t)
	screen := r.plays(turn{qApps, func(*pickList) {}}, turn{qMode, 2}, turn{qEach, func(l *pickList) { keys(l, " "); wait(t, l, "1d") }}, // app : 1 jour
		turn{qHours, goBack{}}, turn{qEach, goBack{}}, turn{qMode, 1}, turn{qDelay, 2}, turn{qHours, 0}, turn{qTell, byNothing}, turn{qRecap, 0})
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, screen())
	}
	if got := r.read(); strings.Count(got, "\ndelai = ") != 1 || !strings.Contains(got, "\ndelai = \"7d\"\n") || strings.Count(got, "mode = \"auto\"\n") != 3 {
		t.Fatalf("fichier :\n%s", got)
	}
}

// Une adresse saisie puis abandonnée n'est pas enregistrée ; elle est reprise si l'on choisit de nouveau un message.
func TestInitGoingBackDropsAnAbandonedAddress(t *testing.T) {
	url, hits := hookServer(t)
	back := []turn{{qApps, nothing}, {qMode, 0}, {qTell, byMessage}, {qAlert, url}, {qRecap, goBack{}}, {qAlert, goBack{}}, {qTell, byPage}}
	r := newInitRig(t)
	screen := r.plays(append(slices.Clone(back), turn{qRecap, 0})...)
	if code := r.run("init"); code != 0 || r.webhook() != "" || !slices.Contains(r.docker.mutated, enablePage) || strings.Contains(screen(), "✓ Notifications") {
		t.Fatalf("code %d, adresse %q, %v\n%s", code, r.webhook(), r.docker.mutated, screen())
	}
	r = newInitRig(t)
	screen = r.plays(append(slices.Clone(back), turn{qRecap, goBack{}}, turn{qTell, byMessage}, turn{qAlert, ""}, turn{qRecap, 0})...)
	if code := r.run("init"); code != 0 || r.webhook() != url+"\n" || slices.Contains(r.docker.mutated, enablePage) {
		t.Fatalf("code %d, adresse %q, %v\n%s", code, r.webhook(), r.docker.mutated, screen())
	}
	if len(*hits) != 2 {
		t.Fatalf("un seul message de test à chaque fois : %v", *hits)
	}
}

func TestInitGoesBackToARegistryConnection(t *testing.T) {
	r := privateRig(t)
	screen := r.plays(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byNothing}, turn{qConnect, 0}, turn{qRecap, goBack{}}, turn{qConnect, enter(0)}, turn{qRecap, goBack{}},
		turn{qConnect, 2}, turn{qRecap, goBack{}}, turn{qConnect, enter(2)}, turn{qRecap, goBack{}}, turn{qConnect, goBack{}}, turn{qTell, goBack{}}, turn{qMode, goBack{}},
		turn{qApps, func(l *pickList) { keys(l, " ") }}, // app décochée : plus de connexion à demander
		turn{qMode, 0}, turn{qTell, byNothing}, turn{qRecap, 0})
	if code := r.run("init"); code != 0 || r.logged("ghcr.io") != "" || strings.Contains(screen(), "ghcr.io") {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), screen())
	}

	r = privateRig(t)
	r.vars["SUDO_USER"] = "" // aucune connexion sur le serveur : le jeton est saisi
	account, token := "Compte pour ghcr.io", "Jeton d'accès à ghcr.io"
	screen = r.plays(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byNothing}, turn{qConnect, 0}, turn{account, "moi"}, turn{token, goBack{}},
		turn{account, "moi"}, turn{token, "SECRET-bon"}, turn{qRecap, goBack{}},
		turn{qConnect, enter(0)}, // la connexion saisie n'est pas redemandée
		turn{qRecap, 0})
	if code := r.run("init"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), screen())
	}
	if got := screen(); strings.Contains(got, "✓ Compte ") || strings.Contains(got, "SECRET") || strings.Count(got, "✓ Connexion            ghcr.io, compte moi, vérifiée\n") != 1 {
		t.Fatalf("écran :\n%s", got)
	}

	r = privateRig(t)
	r.vars["SUDO_USER"] = "" // une saisie abandonnée ne laisse rien à l'écran
	screen = r.plays(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byNothing}, turn{qConnect, 0}, turn{account, "moi"}, turn{token, goBack{}}, turn{account, goBack{}},
		turn{qConnect, 1}, turn{qRecap, 0})
	if code := r.run("init"); code != 0 || r.logged("ghcr.io") != "" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), screen())
	}
	if got := screen(); strings.Contains(got, "✓ Compte ") || strings.Count(got, "✓ Connexion            ghcr.io, à configurer plus tard\n") != 1 {
		t.Fatalf("écran :\n%s", got)
	}

	r = privateRig(t)
	r.vars["SUDO_USER"] = "" // un jeton refusé, ou oublié, se corrige sur place ; le nom du compte est gardé
	screen = r.plays(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byNothing}, turn{qConnect, 0}, turn{account, ""}, turn{account, "moi"}, turn{token, "SECRET-faux"},
		turn{token, ""}, turn{token, goBack{}}, turn{account, enterText("moi")}, turn{token, "SECRET-bon"}, turn{qRecap, 0})
	var warned []string
	secret := r.env.AskSecret
	r.env.AskSecret = func(p palette, in *secretInput) error {
		warned = append(warned, in.label+" : "+in.warn)
		if got := screen(); strings.Contains(got, "Ajouter un compte") || in.label == "Jeton" && strings.Count(got, "✓ Compte               moi\n") != 1 || strings.Contains(got, "vérification…") {
			t.Errorf("au-dessus de la saisie :\n%s", got)
		}
		return secret(p, in)
	}
	if code := r.run("init"); code != 0 || r.logged("ghcr.io") != "moi:SECRET-bon" {
		t.Fatalf("code %d, enregistré %q\n%s", code, r.logged("ghcr.io"), screen())
	}
	refused := "Connexion refusée par ghcr.io, ou ce compte n'a pas accès à ces images. Rien n'a été enregistré."
	if want := []string{"Compte : ", "Compte : Saisissez le nom du compte. Échap revient au choix précédent.", "Jeton : ", "Jeton : " + refused,
		"Jeton : Saisissez le jeton. Échap revient au nom du compte.", "Compte : ", "Jeton : "}; !slices.Equal(warned, want) {
		t.Fatalf("messages :\n%s", strings.Join(warned, "\n"))
	}
	if got := screen(); strings.Contains(got, "refusée") || strings.Contains(got, "✓ Compte ") {
		t.Fatalf("à la fin :\n%s", got)
	}
}

// Les comptes proposés : une simple liste de noms ; d'où vient la connexion, seulement si deux ont le même nom.
func TestOffers(t *testing.T) {
	for _, c := range []struct {
		saved []login
		want  []reply
	}{
		{[]login{{user: "moi", from: "ubuntu"}}, []reply{{"moi", ""}}},
		{[]login{{user: "moi", from: "ubuntu"}, {user: "lui", from: "root"}}, []reply{{"moi", ""}, {"lui", ""}}},
		{[]login{{user: "moi", from: "ubuntu"}, {user: "moi", from: "root"}}, []reply{{"moi", "connexion de ubuntu"}, {"moi", "connexion de root"}}},
		{[]login{{user: "moi"}, {user: "moi", from: "root"}}, []reply{{"moi", "connexion saisie"}, {"moi", "connexion de root"}}},
		{[]login{{user: "ghp_x", from: "root"}}, []reply{{"Compte enregistré", ""}}},
	} {
		if got := offers(c.saved); !slices.Equal(got, c.want) {
			t.Errorf("%+v : %q", c.saved, got)
		}
	}
}

// init relancé : les questions qui restaient se parcourent aussi dans les deux sens.
func TestInitAgainGoesBack(t *testing.T) {
	r := newInitRig(t)
	r.writeCfg("[edge]\n")
	url, hits := hookServer(t)
	const timer = "Activer la vérification automatique ?"
	screen := r.plays(turn{timer, 1}, turn{qTell, goBack{}}, turn{timer, enter(1)}, turn{qTell, byMessage}, turn{qAlert, goBack{}}, turn{qTell, goBack{}},
		turn{timer, 0}, turn{qTell, enter(byMessage)}, turn{qAlert, url})
	if code := r.run("init"); code != 0 || !slices.Contains(r.docker.mutated, enableTimer) || r.webhook() != url+"\n" || len(*hits) != 1 {
		t.Fatalf("code %d, %v, messages %v\n%s", code, r.docker.mutated, *hits, screen())
	}
}

func TestBackKeyOnlyWhereThereIsAPreviousQuestion(t *testing.T) {
	p := palette{flat: true}
	for name, c := range map[string]struct {
		key   func(back bool) int
		lines func(back bool) []string
	}{
		"choix": {func(b bool) int { return (&choice{opts: []reply{{}, {}}, back: b}).key(keyEsc) },
			func(b bool) []string { return (&choice{opts: []reply{{}, {}}, back: b}).lines(p, 0) }},
		"saisie": {func(b bool) int { return (&secretInput{back: b}).key(keyEsc) },
			func(b bool) []string { return (&secretInput{back: b}).lines(ttyPalette(100), 100) }},
		"liste": {func(b bool) int { return (&pickList{rows: pickCands()[:1], back: b}).key(keyEsc) },
			func(b bool) []string { return (&pickList{rows: pickCands()[:1], back: b}).lines(p, 0) }},
	} {
		if c.key(true) != keyPrev || c.key(false) != keyContinue {
			t.Errorf("%s : Échap", name)
		}
		with, without := screenOf(strings.Join(c.lines(true), "\n")), screenOf(strings.Join(c.lines(false), "\n"))
		if !strings.Contains(strings.Join(strings.Fields(with), " "), "Échap retour") || strings.Contains(without, "Échap") {
			t.Errorf("%s : la touche n'est montrée que si elle sert\n%s\n%s", name, with, without)
		}
	}
}

// openTerminal ouvre un vrai terminal (pty) de 100 colonnes sur 40 lignes.
func openTerminal(t *testing.T) (master, tty *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("pas de pseudo-terminal ici")
	}
	var n, unlock uint32
	size := struct{ row, col, x, y uint16 }{40, 100, 0, 0}
	for req, arg := range map[uintptr]unsafe.Pointer{syscall.TIOCSPTLCK: unsafe.Pointer(&unlock), syscall.TIOCGPTN: unsafe.Pointer(&n)} {
		if err := ioctl(int(master.Fd()), req, arg); err != nil {
			t.Fatal(err)
		}
	}
	tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip("pas de pseudo-terminal ici")
	}
	if err := ioctl(int(tty.Fd()), syscall.TIOCSWINSZ, unsafe.Pointer(&size)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tty.Close(); master.Close() })
	return master, tty
}

// touch : ce qui doit être à l'écran, puis la touche.
type touch struct{ wait, key string }

// atTerminal lance « init --dry-run » dans un vrai terminal et y joue ces touches ; seen reçoit l'écran avant chacune. Rend l'écran final.
func (r *rig) atTerminal(touches []touch, seen func(i int, screen string)) string {
	t := r.t
	t.Helper()
	master, tty := openTerminal(t)
	r.env.Stdin, r.env.Stdout, r.env.IsTerminal = tty, tty, isTerminal
	var mu sync.Mutex
	var raw strings.Builder
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			mu.Lock()
			raw.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	screen := func() string { mu.Lock(); defer mu.Unlock(); return screenOf(raw.String()) }
	done := make(chan int, 1)
	go func() { done <- r.run("--dry-run", "init") }()
	for i, s := range touches {
		limit := time.Now().Add(10 * time.Second)
		for !strings.Contains(screen(), s.wait) {
			if time.Now().After(limit) {
				t.Fatalf("étape %d, %q attendu :\n%s", i, s.wait, screen())
			}
			time.Sleep(5 * time.Millisecond)
		}
		seen(i, screen())
		time.Sleep(20 * time.Millisecond) // ce qui est tapé avant la question est oublié
		if _, err := master.WriteString(s.key); err != nil {
			t.Fatal(err)
		}
	}
	if code := <-done; code != 0 {
		t.Fatalf("code %d\n%s", code, screen())
	}
	return screen()
}

// Avec un vrai terminal : l'écran quitté et la réponse précédente s'effacent, la question revient à la même place.
func TestInitGoesBackAtARealTerminal(t *testing.T) {
	first := ""
	got := newInitRig(t).atTerminal([]touch{
		{"3 applications sélectionnées", "\r"}, {qMode, "\x1b[B"}, {"▌ L'installer", "\r"}, {qDelay, "\r"}, {qHours, "\x1b"}, {qDelay, "\x1b"}, {qMode, "\x1b"},
		{"3 applications sélectionnées", "\r"}, {"▌ L'installer", "\x1b[A"}, {"▌ Me prévenir", "\r"}, {qTell, "\x1b"}, {"▌ Me prévenir", "\r"}, {qTell, "\r"}, {qAlert, "\x1b"},
		{qTell, "\r"}, {qAlert, "\r"}, {"▌ Enregistrer", "\r"},
	}, func(i int, got string) {
		switch i {
		case 0:
			first = got
		case 7: // au total près : « installer automatiquement » est encore proposé, et ajoute des questions
			if count := regexp.MustCompile(`1 sur \d|[━─]+`); count.ReplaceAllString(got, "") != count.ReplaceAllString(first, "") {
				t.Fatalf("la première question revient telle quelle :\n%s\n--- au lieu de\n%s", got, first)
			}
		}
	})
	if strings.Contains(got, "✓ Délai") || strings.Count(got, "✓ Nouvelles versions ") != 1 || strings.Count(got, "✓ Applications ") != 1 ||
		strings.Count(got, "✓ Pour vous prévenir ") != 1 {
		t.Fatalf("écran :\n%s", got)
	}
}
