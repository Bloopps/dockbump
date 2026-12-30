package cli

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/stacks"
)

func pickCands() []*candidate {
	db := stackSvc("app", "db", "postgres")
	db.Excluded = "base de données sans version précise : avec le tag « latest »"
	only := stackSvc("dbonly", "db", "postgres")
	only.Excluded = "base de données sans version précise : avec le tag « latest »"
	return describeCandidates([]*stacks.Stack{
		{Name: "app", Services: []*stacks.Service{db, stackSvc("app", "web", "ghcr.io/acme/app:1")}},
		{Name: "dbonly", Services: []*stacks.Service{only}},
		{Name: "edge", Services: []*stacks.Service{stackSvc("edge", "traefik", "traefik:v3.6")}},
	})
}

func keys(l *pickList, ks ...string) int {
	r := keyContinue
	for _, k := range ks {
		if r = l.key(k); r != keyContinue {
			return r
		}
	}
	return r
}

// wait appuie sur d, qui demande un délai pour la ligne, et y répond.
func wait(t *testing.T, l *pickList, d string) {
	t.Helper()
	if r := l.key("d"); r != keyAside {
		t.Fatalf("d doit demander le délai (%d)", r)
	}
	l.visibleItems()[l.cur].setDelay(d, l.def)
}

// eachList : la liste détaillée comme init la montre, avec les applications suivies seulement.
func eachList(cands []*candidate, def string) *pickList {
	return &pickList{rows: newPickList(cands, def).rows, def: def, title: "Réglages par application", label: "Réglages"}
}

// Par défaut : tout ce qui a un service à suivre est coché, en notify ; le reste n'est pas dans la liste.
func TestPickListDefaultsAndKeys(t *testing.T) {
	l := newPickList(pickCands(), defaultDelay)
	l.simple = true
	if len(l.rows) != 2 || len(l.other) != 1 || l.other[0].st.Name != "dbonly" {
		t.Fatalf("lignes : %d cochables, %d autres", len(l.rows), len(l.other))
	}
	for _, c := range l.rows {
		if !c.chosen || c.mode != "notify" {
			t.Fatalf("%s : coché %v, mode %s", c.st.Name, c.chosen, c.mode)
		}
	}
	if keys(l, "\r") != keyDone {
		t.Fatal("Entrée valide")
	}
	// flèches (avec retour au début), Espace, a (tout / rien) ; ni mode ni délai dans cette liste
	keys(l, "\x1b[B", " ")
	if l.cur != 1 || l.rows[1].chosen {
		t.Fatalf("Espace sur edge : cur %d, coché %v", l.cur, l.rows[1].chosen)
	}
	keys(l, "m", "M", "d", "D")
	if l.rows[1].chosen || l.rows[1].mode != "notify" || l.rows[1].delay != "" {
		t.Fatalf("m et d sont pour l'autre liste : %+v", *l.rows[1])
	}
	keys(l, "\x1b[B")
	if l.cur != 0 {
		t.Fatal("après la dernière ligne, retour à la première")
	}
	keys(l, "\x1b[A")
	if l.cur != 1 {
		t.Fatal("flèche haut depuis la première : la dernière")
	}
	keys(l, "a", "a")
	if l.rows[0].chosen || l.rows[1].chosen {
		t.Fatal("a : tout est coché, puis tout est décoché")
	}
	keys(l, "a")
	if !l.rows[0].chosen || !l.rows[1].chosen {
		t.Fatal("a : tout coché")
	}
	for _, q := range []string{"q", "\x03"} {
		if newPickList(pickCands(), defaultDelay).key(q) != keyQuit {
			t.Fatalf("%q quitte", q)
		}
	}
	if (&pickList{}).key("\r") != keyQuit {
		t.Fatal("rien à cocher : Entrée quitte")
	}
}

// La liste détaillée ne répète pas la première question : Espace passe de « Prévenir » à « Installer » et revient, rien ne s'y décoche.
func TestPickListModes(t *testing.T) {
	l := eachList(pickCands(), defaultDelay)
	app, edge := l.rows[0], l.rows[1]
	if keys(l, "\x1b[B", " "); edge.mode != "auto" || app.mode != "notify" {
		t.Fatalf("Espace : app %s, edge %s", app.mode, edge.mode)
	}
	if keys(l, "m"); edge.mode != "notify" { // m, comme dans edit
		t.Fatalf("de nouveau : %s", edge.mode)
	}
	keys(l, "x", "a", "A", "\x1b[C")
	for _, c := range l.rows {
		if !c.chosen || c.mode != "notify" || c.open {
			t.Fatalf("x, a et → ne font rien ici : %+v", *c)
		}
	}
	edge.mode = "manual" // repris de la version 0.1 : montré tel quel, puis « Prévenir »
	if screen := strings.Join(l.lines(palette{}, 0), "\n"); !strings.Contains(screen, "> edge     Ignorer") {
		t.Fatalf("liste :\n%s", screen)
	}
	if keys(l, " "); edge.mode != "notify" || keys(l, "\r") != keyDone {
		t.Fatalf("mode %s", edge.mode)
	}
}

func TestPickListScreen(t *testing.T) {
	l := eachList(pickCands(), defaultDelay)
	l.back = true
	keys(l, "\x1b[B", " ")
	got := strings.Join(l.lines(palette{flat: true}, 0), "\n")
	want := " ◆ Réglages par application\n\n     app      Prévenir\n   > edge     Installer   3 j\n\n   2 applications, dont 1 en installation automatique\n" +
		"   ↑↓ naviguer · Espace changer · d délai · Entrée valider · Échap retour · q quitter"
	if got != want { // rien de ce que la première liste a déjà dit : ni cases, ni services, ni ce qui n'est pas suivi
		t.Errorf("liste détaillée :\n%s\nattendu :\n%s", got, want)
	}
	simple := newPickList(pickCands(), defaultDelay) // d'abord : suivre ou non, rien d'autre
	simple.simple, simple.title = true, "1/4  Applications à suivre"
	keys(simple, "\x1b[C", "\x1b[B", " ")
	got = strings.Join(simple.lines(palette{flat: true}, 0), "\n")
	want = " ◆ 1/4  Applications à suivre\n\n     [x] app        non suivi : db (base sans version précise)\n   > [ ] edge\n\n   Ne peuvent pas être suivies :\n         dbonly     base sans version précise\n\n" +
		"   1 application sélectionnée\n   ↑↓ naviguer · Espace cocher · a tout cocher · Entrée valider · q quitter"
	if got != want {
		t.Errorf("liste simple :\n%s\nattendu :\n%s", got, want)
	}
	if simple.cur = -1; strings.Join(simple.lines(palette{flat: true}, 0), "\n") != " ◆ 1/4  Applications à suivre\n   ✓ app" {
		t.Errorf("écran final :\n%s", strings.Join(simple.lines(palette{flat: true}, 0), "\n"))
	}
	for _, line := range l.lines(palette{on: true}, 30) {
		if visible(line) >= 30 {
			t.Errorf("ligne plus large que le terminal (%d) : %q", visible(line), line)
		}
	}
}

// screens joue init au terminal : simple, puis détaillée pour les listes ; replies : la réponse à chaque question, dans l'ordre.
func (r *rig) screens(simple, detail func(l *pickList), replies ...int) *[]string {
	var asked []string
	r.env.PickStacks = func(p palette, l *pickList) error {
		if l.simple {
			simple(l)
		} else {
			detail(l)
		}
		return nil
	}
	r.env.Choose = func(p palette, c *choice) error {
		asked = append(asked, c.title)
		if len(replies) == 0 {
			return errQuit
		}
		c.cur, replies = replies[0], replies[1:]
		return nil
	}
	return &asked
}

// init au terminal : ce qui est coché est écrit, avec le mode choisi pour chaque application.
func TestInitWithTheChecklist(t *testing.T) {
	r := newInitRig(t)
	asked := r.screens(func(l *pickList) { keys(l, "\x1b[B", "\x1b[B", " ") }, // other décochée
		func(l *pickList) {
			if len(l.rows) != 2 || len(l.other) != 0 {
				t.Errorf("la liste détaillée ne montre que les applications choisies : %d", len(l.rows))
			}
			keys(l, "\x1b[B", " ") // edge en auto
		}, 2, 0, byNothing)
	r.env.Stdin = lines("", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.HasSuffix(got, initMid+"[app]\nmode = \"notify\"\n\n[edge]\nmode = \"auto\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	if len(*asked) != 3 { // le délai se règle dans la liste détaillée ; mode, heures, comment être prévenu
		t.Fatalf("questions : %q", *asked)
	}
	r.must("Installer            après 3 jours : edge")

	r = newInitRig(t)
	r.env.PickStacks = func(p palette, l *pickList) error { return errQuit }
	if code := r.run("init"); code != 1 {
		t.Fatalf("q : code %d", code)
	}
	r.must("Installation annulée")
	r = newInitRig(t)
	r.screens(func(l *pickList) { keys(l, "a") }, nil)
	if code := r.run("init"); code != 1 {
		t.Fatalf("tout décoché : code %d", code)
	}
	r.must("Aucune application n'est sélectionnée")
}

func TestChoice(t *testing.T) {
	c := yesNo("4/4  La page ?", 1, "Texte.")
	want := " ◆ 4/4  La page ?\n\n   Texte.\n\n     Oui\n   > Non\n\n   ↑↓ choisir · Entrée valider · q quitter"
	if got := strings.Join(c.lines(palette{flat: true}, 0), "\n"); got != want {
		t.Errorf("écran :\n%s", got)
	}
	noted := (&choice{title: "T", opts: []reply{{"Une réponse longue", "a"}, {"Courte", "b"}, {"Sans remarque", ""}}}).lines(palette{flat: true}, 80)
	if got := strings.Join(noted[2:5], "\n"); got != "   > Une réponse longue   a\n     Courte               b\n     Sans remarque" {
		t.Errorf("remarques alignées attendues :\n%s", got)
	}
	for _, k := range []string{"\x1b[A", "\x1b[A", "j", "1", "9", "x"} { // Oui, Non, Oui, Oui, inconnu, inconnu
		if c.key(k) != keyContinue {
			t.Fatalf("touche %q", k)
		}
	}
	if c.cur != 0 || c.key("q") != keyQuit || c.key("\r") != keyDone {
		t.Fatalf("réponse %d", c.cur)
	}
	if got := strings.Join(c.lines(palette{flat: true}, 0), "\n"); got != " ◆ 4/4  La page ?\n   ✓ Oui" {
		t.Errorf("écran final :\n%s", got)
	}
}

// Dès la première question, → ouvre une application de plusieurs services et Espace en laisse de côté ; le fichier le retient.
func TestInitLeavesAServiceOutFromTheFirstList(t *testing.T) {
	r := newInitRig(t)
	r.env.Detect = func(dockerx.Runner, map[string]bool) ([]*stacks.Stack, error) {
		return []*stacks.Stack{{Name: "edge", Services: []*stacks.Service{stackSvc("edge", "traefik", "traefik:v3.6")}},
			{Name: "boutique", Services: []*stacks.Service{stackSvc("boutique", "migrate", "ghcr.io/x/m:1"), stackSvc("boutique", "web", "ghcr.io/x/t:1")}}}, nil
	}
	r.screens(func(l *pickList) {
		screen := func() string { return strings.Join(l.lines(palette{flat: true}, 0), "\n") }
		mustHave(t, screen(), "[x] boutique ▸   2 services", "→ services")
		keys(l, "\x1b[B", "\x1b[C", "\x1b[B", "m", "d", " ") // m et d : seulement dans la liste détaillée
		mustHave(t, screen(), "[x] boutique ▾   1 service sur 2", "   >     [ ] migrate", "         [x] web", "2 applications sélectionnées")
		if got := l.answer(); got != "edge, boutique (hors migrate)" {
			t.Errorf("réponse : %q", got)
		}
	}, nil, 0, byNothing)
	r.env.Stdin = lines("", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.HasSuffix(got, "[boutique]\nmode = \"notify\"\nignorer = [\"migrate\"]\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	r.must("Services non suivis  boutique/migrate")

	// le dernier service décoché décoche l'application ; la recocher reprend tous ses services
	l := newPickList(groupedCands(), defaultDelay)
	l.simple = true
	keys(l, "\x1b[B", "\x1b[C", "\x1b[B", " ", "\x1b[B", " ")
	if b := l.rows[1]; b.chosen || b.following() {
		t.Fatal("plus aucun service : l'application est décochée")
	}
	keys(l, "\x1b[D", " ")
	if b := l.rows[1]; !b.chosen || !b.subs[0].follow || !b.subs[1].follow {
		t.Fatal("recochée : tous ses services")
	}
	if one := newPickList(pickCands(), defaultDelay); true { // rien à ouvrir : pas de touche inutile
		one.simple = true
		if strings.Contains(strings.Join(one.lines(palette{}, 0), "\n"), "→ services") {
			t.Error("→ n'a rien à ouvrir")
		}
	}
}

// boutique : web et admin partagent l'image (groupe), migrate est seul ; db est écartée d'office.
func groupedCands() []*candidate {
	web, admin, migrate := stackSvc("boutique", "web", "ghcr.io/x/t:main"), stackSvc("boutique", "admin", "ghcr.io/x/t:main"), stackSvc("boutique", "migrate", "ghcr.io/x/m:1")
	web.Group, admin.Group = "g1", "g1"
	db := stackSvc("boutique", "db", "postgres:18")
	db.Excluded = "base de données sans version précise : avec le tag « latest »"
	return describeCandidates([]*stacks.Stack{
		{Name: "edge", Services: []*stacks.Service{stackSvc("edge", "traefik", "traefik:v3.6")}},
		{Name: "boutique", Services: []*stacks.Service{db, migrate, web, admin}},
	})
}

// → ouvre une pile de plusieurs services ; les services liés (même image) sont une seule sous-ligne ; ← referme et ramène le curseur sur la
// pile. Espace suit ou non un service dans la première liste, change son mode dans l'autre, qui ne montre que ce qui est suivi.
func TestPickListServices(t *testing.T) {
	cands := groupedCands()
	edge, tl := cands[0], cands[1]
	if len(tl.subs) != 2 || strings.Join(tl.subs[0].names, "+") != "migrate" || strings.Join(tl.subs[1].names, "+") != "web+admin" {
		t.Fatalf("sous-lignes : %+v", tl.subs)
	}
	screen := func(l *pickList) string { return strings.Join(l.lines(palette{flat: true}, 0), "\n") }
	first, each := newPickList(cands, defaultDelay), eachList(cands, defaultDelay)
	first.simple = true
	for _, l := range []*pickList{first, each} {
		keys(l, "\x1b[C")
		if edge.open {
			t.Fatal("une pile d'un seul service ne s'ouvre pas")
		}
		keys(l, "\x1b[B", "\x1b[C")
		if !tl.open || len(l.visibleItems()) != 4 {
			t.Fatalf("ouverte : %v, %d lignes", tl.open, len(l.visibleItems()))
		}
		keys(l, "\x1b[B", "\x1b[D")
		if tl.open || l.visibleItems()[l.cur].c != tl || l.visibleItems()[l.cur].sub != nil {
			t.Fatal("← referme et revient sur la pile")
		}
	}
	keys(each, "\x1b[C", "\x1b[B", "\x1b[B", " ") // web+admin en auto
	if tl.subs[1].mode != "auto" || tl.subs[0].mode != "" || tl.mode != "notify" {
		t.Fatalf("réglages : %+v %+v", *tl.subs[0], *tl.subs[1])
	}
	mustHave(t, screen(each), "     boutique ▾      Prévenir\n       migrate       Prévenir\n   >   web + admin   Installer   3 j     même image : mis à jour ensemble\n")
	keys(each, "\x1b[D")
	mustHave(t, screen(each), "   > boutique ▸      Prévenir            réglages par service (→)\n", "dont 1 en installation automatique")
	keys(each, " ") // la pile aussi : le service n'a plus rien de différent
	mustHave(t, screen(each), "   > boutique ▸      Installer   3 j\n")
	keys(each, " ", "\x1b[C", "\x1b[B", "\x1b[B", " ") // revenu au mode de la pile : plus de réglage à part
	if tl.subs[1].mode != "" || tl.mode != "notify" {
		t.Fatalf("pile %q, service %q", tl.mode, tl.subs[1].mode)
	}
	keys(each, "\x1b[D")
	keys(first, "\x1b[C", "\x1b[B", " ") // migrate laissé de côté : l'autre liste ne le montre plus, et n'a rien à ouvrir
	if got := screen(each); strings.Contains(got, "migrate") || strings.Contains(got, "▸") || strings.Contains(got, "→") || len(each.visibleItems()) != 2 {
		t.Fatalf("un seul service suivi :\n%s", got)
	}
	if mustHave(t, screen(first), "   >     [ ] migrate"); tl.subs[0].follow {
		t.Fatal("migrate n'est plus suivi")
	}
	// tout décoché dans une pile cochée : elle ne suit rien, elle n'est pas écrite
	tl.subs[1].follow = false
	if tl.following() {
		t.Fatal("aucun service suivi")
	}
	// suivre un service d'une pile décochée : la pile est cochée, avec ce seul service
	l := newPickList(groupedCands(), defaultDelay)
	l.simple, tl = true, l.rows[1]
	keys(l, "\x1b[B", " ", "\x1b[C", "\x1b[B", " ")
	if !tl.chosen || !tl.subs[0].follow || tl.subs[1].follow {
		t.Fatalf("pile %v, %+v %+v", tl.chosen, *tl.subs[0], *tl.subs[1])
	}
}

// Ce qui est réglé par service arrive dans le fichier : ignorer, et une table par service lié (même valeur pour chacun).
func TestInitWritesPerServiceChoices(t *testing.T) {
	r := newInitRig(t)
	r.world = nil
	for _, c := range groupedCands() {
		r.world = append(r.world, c.st)
	}
	r.world[1].Services = append(r.world[1].Services, stackSvc("boutique", "cron", "ghcr.io/x/c:1"))
	r.screens(func(l *pickList) { keys(l, "\x1b[B", "\x1b[C", "\x1b[B", " ") }, // migrate laissé de côté
		func(l *pickList) { keys(l, "\x1b[B", "\x1b[C", "\x1b[B", " ") }, 2, 0, byNothing) // web + admin en auto
	r.env.Stdin = lines("", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	want := "[edge]\nmode = \"notify\"\n\n[boutique]\nmode = \"notify\"\nignorer = [\"migrate\"]\n\n[boutique.web]\nmode = \"auto\"\n\n[boutique.admin]\nmode = \"auto\"\n"
	if got := r.read(); !strings.HasSuffix(got, want) {
		t.Fatalf("fichier :\n%s", got)
	}
	if _, err := r.env.LoadChoices(r.cfg); err != nil {
		t.Fatalf("le fichier écrit doit se relire : %v", err)
	}
	r.must("✓ Réglages enregistrés")
	r.must("   Prévenir             edge, boutique\n   Installer            après 3 jours : boutique/web, boutique/admin\n")
	r.must("Services non suivis  boutique/migrate\n")
}

// Plusieurs touches dans une seule lecture (flèche maintenue, frappe rapide) : chacune compte ; une séquence coupée par la
// fin de la lecture attend la suite.
func TestSplitKeys(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[B\x1b[B\x1b[C \r": "\x1b[B|\x1b[B|\x1b[C| |\r",
		"\x1bOAj":               "\x1bOA|j",
		"\x1b[1;5Aq":            "\x1b[1;5A|q",
		"\x1bq":                 "\x1b|q",
		"é ":                    "é| ",
		"j\x1b":                 "j + \x1b",
		"j\x1b[":                "j + \x1b[",
		"j\x1b[1;":              "j + \x1b[1;",
		"j\x1bO":                "j + \x1bO",
		"j\xc3":                 "j + \xc3",
	} {
		keys, rest := splitKeys([]byte(in))
		got := strings.Join(keys, "|")
		if rest != nil {
			got += " + " + string(rest)
		}
		if got != want {
			t.Errorf("%q : %q, attendu %q", in, got, want)
		}
	}
	// 10 flèches lues en deux fois, coupées au milieu d'une séquence : 10 touches
	all := []byte(strings.Repeat("\x1b[B", 10))
	k1, rest := splitKeys(all[:16])
	k2, rest := splitKeys(append(rest, all[16:]...))
	if len(k1)+len(k2) != 10 || rest != nil {
		t.Fatalf("%q + %q, reste %q", k1, k2, rest)
	}
}

// d fait tourner le délai de la ligne (3 j → 7 j → 14 j → 1 j) ; revenu à celui du dessus, plus de réglage à part.
// Sans installation automatique, le délai n'est ni montré ni réglable, et celui qui avait été choisi est oublié.
func TestPickListDelay(t *testing.T) {
	cands := groupedCands()
	edge, tl := cands[0], cands[1]
	l := eachList(cands, "3d")
	screen := func() string { return strings.Join(l.lines(palette{}, 100), "\n") }
	if s := screen(); l.key("d") != keyContinue || edge.delay != "" || strings.Contains(s, "3 j") || strings.Contains(s, "d délai") {
		t.Fatalf("« Prévenir » : aucun délai (%q)\n%s", edge.delay, s)
	}
	keys(l, " ")
	if s := screen(); strings.Count(s, "3 j") != 1 || !strings.Contains(s, "d délai") {
		t.Fatalf("en automatique :\n%s", s)
	}
	wait(t, l, "7d")
	if edge.delay != "7d" || !strings.Contains(screen(), "7 j") {
		t.Fatalf("7 jours : %q", edge.delay)
	}
	wait(t, l, "12h")
	if edge.delay != "12h" || !strings.Contains(screen(), "12 h") {
		t.Fatalf("12 heures : %q", edge.delay)
	}
	wait(t, l, "3d")
	if edge.delay != "" {
		t.Fatalf("revenu au délai commun : %q", edge.delay)
	}
	wait(t, l, "7d")
	keys(l, " ")
	if edge.delay != "" || strings.Contains(initText(cands, "2026-01-01", "3d", "", ""), "7d") {
		t.Fatalf("« Prévenir » de nouveau : le délai est oublié, à l'écran comme dans le fichier : %q", edge.delay)
	}
	keys(l, "\x1b[B", " ")
	wait(t, l, "7d")
	keys(l, "\x1b[C", "\x1b[B")
	wait(t, l, "14d")
	if tl.delay != "7d" || tl.subs[0].delay != "14d" {
		t.Fatalf("pile %q, service %q", tl.delay, tl.subs[0].delay)
	}
	mustHave(t, screen(), "boutique ▾      Installer   7 j", "  migrate       Installer   14 j", "  web + admin   Installer   7 j")
	wait(t, l, "7d")
	if tl.subs[0].delay != "" {
		t.Fatalf("service revenu au délai de la pile : %q", tl.subs[0].delay)
	}
	// un service reste en automatique quand sa pile revient à « Prévenir » : il garde le délai de la pile, montré sur sa seule ligne
	wait(t, l, "14d")
	keys(l, "\x1b[B", " ", " ")
	tl.subs[1].mode = "auto"
	keys(l, "\x1b[A", "\x1b[A", " ")
	if tl.mode != "notify" || tl.delay != "7d" || tl.subs[0].delay != "" {
		t.Fatalf("pile %q %q, migrate %q", tl.mode, tl.delay, tl.subs[0].delay)
	}
	if s := screen(); strings.Count(s, "7 j") != 1 || strings.Contains(s, "d délai") {
		t.Fatalf("le délai est à côté du service seulement :\n%s", s)
	}
}

// Le délai commun choisi au départ et ceux réglés par d arrivent dans le fichier : à la racine, dans la pile, dans
// chaque service lié (même valeur) ; un délai égal à celui du dessus n'est pas répété.
func TestInitWritesDelays(t *testing.T) {
	r := newInitRig(t)
	r.world = nil
	for _, c := range groupedCands() {
		r.world = append(r.world, c.st)
	}
	r.env.Stdin = lines("", "")
	// edge : 14 j ; boutique ouverte : migrate 14 j, web + admin 1 j
	r.screens(func(*pickList) {}, func(l *pickList) {
		if l.def != "7d" {
			t.Errorf("délai commun de la liste : %q", l.def)
		}
		keys(l, " ")
		wait(t, l, "14d")
		keys(l, "\x1b[B", " ", "\x1b[C", "\x1b[B")
		wait(t, l, "14d")
		keys(l, "\x1b[B")
		wait(t, l, "1d")
	}, 2, 0, byNothing)
	if code := r.run("init", "--delai", "7d"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	got := r.read()
	want := "[edge]\nmode = \"auto\"\ndelai = \"14d\"\n\n[boutique]\nmode = \"auto\"\n\n[boutique.migrate]\ndelai = \"14d\"\n\n[boutique.web]\ndelai = \"1d\"\n\n[boutique.admin]\ndelai = \"1d\"\n"
	if !strings.Contains(got, "\ndelai = \"7d\"\n") || !strings.HasSuffix(got, want) {
		t.Fatalf("fichier :\n%s", got)
	}
	if _, err := r.env.LoadChoices(r.cfg); err != nil {
		t.Fatalf("le fichier écrit doit se relire : %v", err)
	}
	r.must("   Installer            après 1 jour : boutique/web, boutique/admin\n                        après 7 jours : boutique\n                        après 14 jours : edge, boutique/migrate\n")

	r = newInitRig(t) // tout en auto : le délai est demandé, et peut être changé
	asked := r.screens(func(*pickList) {}, nil, 1, 0, 0, byNothing)
	r.env.Stdin = lines("", "")
	r.run("init")
	if got := r.read(); !strings.Contains(got, "\ndelai = \"1d\"\n") || strings.Count(got, "mode = \"auto\"") != 3 {
		t.Fatalf("questions %q, fichier :\n%s", *asked, got)
	}
	r = newInitRig(t)
	r.screens(func(*pickList) {}, nil, 1) // q au délai
	if code := r.run("init"); code != 1 {
		t.Fatalf("q au délai : code %d", code)
	}
	r.must("Installation annulée")
	if _, err := os.Stat(r.cfg); err == nil {
		t.Fatal("q au délai : rien n'est écrit")
	}
}

// --delai remplace la question ; une durée illisible est refusée avant tout.
func TestInitDelayFlag(t *testing.T) {
	r := newInitRig(t)
	asked := r.screens(func(*pickList) {}, nil, 1, 0, byNothing) // mode, heures, comment être prévenu : pas de question sur le délai
	r.env.Stdin = lines("", "")
	if code := r.run("init", "--delai", "1d"); code != 0 || len(*asked) != 3 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.Contains(got, "\ndelai = \"1d\"\n") || strings.Contains(got, "\"3d\"") {
		t.Fatalf("fichier :\n%s", got)
	}
	r = newInitRig(t)
	if code := r.run("init", "--yes", "--delai", "bientôt"); code == 0 {
		t.Fatalf("--delai illisible : code %d", code)
	}
	if _, err := os.Stat(r.cfg); err == nil {
		t.Fatal("--delai illisible : rien n'est écrit")
	}
	if !strings.Contains(r.errOut.String(), "--delai attend une durée") {
		t.Fatalf("message :\n%s%s", r.out, r.errOut)
	}
}

// Plus haute que le terminal, la liste défile autour du curseur (sinon le redessin se décale) ; l'écran final ne
// garde que la réponse.
func TestPickListScrollsWhenTallerThanTheTerminal(t *testing.T) {
	var sts []*stacks.Stack
	for i := range 20 {
		name := fmt.Sprintf("pile%02d", i)
		sts = append(sts, &stacks.Stack{Name: name, Services: []*stacks.Service{stackSvc(name, "web", "nginx:1")}})
	}
	first, each := newPickList(describeCandidates(sts), defaultDelay), eachList(describeCandidates(sts), defaultDelay)
	first.simple = true
	for _, c := range []struct {
		l                      *pickList
		title, row, total, end string
	}{
		{first, "◆ Applications à suivre", "> [x] pile%02d", "20 applications sélectionnées", "✓ pile00, pile01, "},
		{each, "◆ Réglages par application", "> pile%02d", "20 applications, aucune en installation automatique", "✓ 20 applications, aucune en installation automatique"},
	} {
		l := c.l
		l.height = 12
		for _, down := range []int{0, 10, 19} {
			l.cur = down
			got := l.lines(palette{}, 0)
			text := strings.Join(got, "\n")
			if len(got) > l.height-1 {
				t.Errorf("curseur %d : %d lignes pour un terminal de %d", down, len(got), l.height)
			}
			mustHave(t, text, fmt.Sprintf(c.row, down), c.title, c.total)
			if (down > 0) != strings.Contains(text, "│  ↑ ") || (down < 19) != strings.Contains(text, "│  ↓ ") {
				t.Errorf("curseur %d : repères ↑ ↓ :\n%s", down, text)
			}
		}
		l.cur = -1
		if got := strings.Join(l.lines(palette{}, 0), "\n"); !strings.HasPrefix(got, " "+c.title+"\n │  "+c.end) {
			t.Fatalf("écran final :\n%s", got)
		}
		l.height, l.cur = 0, 10
		if len(l.lines(palette{}, 0)) < 20 {
			t.Fatal("hauteur inconnue : pas de défilement")
		}
	}
}
