package cli

import (
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/stacks"
)

// notes : une application et sa base ; seule : une base sans rien d'autre.
func withDatabases() []*stacks.Stack {
	db, alone := stackSvc("notes", "db", "postgres:17"), stackSvc("seule", "db", "postgres:17")
	db.Database, alone.Database = true, true
	return []*stacks.Stack{{Name: "notes", Services: []*stacks.Service{db, stackSvc("notes", "web", "ghcr.io/acme/notes:1")}},
		{Name: "seule", Services: []*stacks.Service{alone}}}
}

// « Tout installer automatiquement » ne vaut pas pour les bases : init le dit, et ne l'écrit pas.
func TestInitAutomaticLeavesTheDatabasesInNotify(t *testing.T) {
	r := newInitRig(t)
	r.env.Detect = func(dockerx.Runner, map[string]bool) ([]*stacks.Stack, error) { return withDatabases(), nil }
	r.screens(func(l *pickList) {
		keys(l, "\x1b[C")
		mustHave(t, strings.Join(l.lines(palette{}, 0), "\n"), "[x] db", "base de données")
	}, nil, 1, 1, 0, byNothing) // tout automatique, 3 jours, à toute heure
	r.env.Stdin = lines("", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	r.must("   Applications         notes, seule\n   Nouvelles versions   installées automatiquement après 3 jours\n   Bases de données     jamais installées automatiquement : notes/db, seule\n")
	if got := r.read(); strings.Contains(got, "[notes.db]") || !strings.HasSuffix(got, "[notes]\nmode = \"auto\"\n\n[seule]\nmode = \"notify\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	r = newInitRig(t) // sans question : pareil
	r.env.Detect = func(dockerx.Runner, map[string]bool) ([]*stacks.Stack, error) { return withDatabases(), nil }
	if r.run("init", "--yes", "--mode", "auto"); !strings.HasSuffix(r.read(), "[notes]\nmode = \"auto\"\n\n[seule]\nmode = \"notify\"\n") {
		t.Fatalf("fichier :\n%s", r.read())
	}
}

// Dans la liste détaillée, Espace met une base en auto, à son nom ; et l'en retire.
func TestPickListPutsADatabaseInAutoByName(t *testing.T) {
	l := newPickList(describeCandidates(withDatabases()), defaultDelay)
	notes, alone := l.rows[0], l.rows[1]
	keys(l, " ", "\x1b[C", "\x1b[B") // la pile en auto, ouverte, sur la base
	if effective(notes, notes.subs[0]) != "notify" || !notes.hasAuto() {
		t.Fatal("la base n'hérite pas de l'auto de sa pile")
	}
	keys(l, " ")
	if effective(notes, notes.subs[0]) != "auto" {
		t.Fatal("Espace sur la base")
	}
	if got := initText(l.rows, "2026-01-01", "3d", "", ""); !strings.Contains(got, "[notes.db]\nmode = \"auto\"\n") {
		t.Fatalf("à son nom :\n%s", got)
	}
	keys(l, " ") // prévenir : comme sans réglage
	if notes.subs[0].mode != "" {
		t.Fatalf("mode %q", notes.subs[0].mode)
	}
	if alone.hasAuto() {
		t.Fatal("rien en auto")
	}
	keys(l, "\x1b[B", "\x1b[B", " ") // une pile faite d'une seule base
	if !alone.hasAuto() || !strings.Contains(initText(l.rows, "2026-01-01", "3d", "", ""), "[seule.db]\nmode = \"auto\"\n") {
		t.Fatalf("Espace vaut pour la base, à son nom : %+v", *alone.subs[0])
	}
	keys(l, " ")
	if alone.hasAuto() || alone.subs[0].mode != "" {
		t.Fatal("Espace l'en retire")
	}
	notes.subs[1].follow = false // de notes, seule la base est suivie : le réglage de la pile vaut donc pour elle
	keys(l, "\x1b[A", "\x1b[A", "\x1b[A", " ", " ")
	if notes.setMode("auto", false); notes.hasAuto() || notes.mode != "notify" {
		t.Fatalf("« tout automatique » ne vaut pas pour elle : %q, %+v", notes.mode, *notes.subs[0])
	}
	if notes.setMode("auto", true); !notes.hasAuto() {
		t.Fatal("choisi pour elle : elle s'installe automatiquement")
	}
}

// Dans edit, une base n'hérite pas de l'auto, et passe en auto dans « Services » seulement.
func TestMenuPutsADatabaseInAutoByName(t *testing.T) {
	text := "[notes]\nmode = \"auto\"\n\n[seule]\n"
	m, err := newMenu(text, withDatabases(), nil)
	if err != nil {
		t.Fatal(err)
	}
	mode := settingOf(keyMode)
	if v := m.value(m.cur, scope{"notes", "db"}, mode)[0]; v != "notify" {
		t.Fatalf("base : %s", v)
	}
	if v := m.value(m.cur, scope{"notes", "web"}, mode)[0]; v != "auto" {
		t.Fatalf("application : %s", v)
	}
	if auto := m.autoServices(keyMode, false); len(auto) != 1 || auto["notes/web"] == "" {
		t.Fatalf("en auto : %v", auto)
	}
	m.step(target{stack: "seule"}, mode, 1, true)
	if v := m.value(m.cur, scope{stack: "seule"}, mode)[0]; v == "auto" || !m.showServices(m.stackOf("seule")) {
		t.Fatalf("pile faite d'une base : %s", v)
	}
	mustHave(t, m.msg, "dans « Services »")
	m.set(target{"notes", []string{"db"}}, mode, []string{"auto"})
	mustHave(t, strings.Join(m.summary(palette{}), "\n"), "Seront désormais installés automatiquement", "notes/db")
	out, err := m.apply(text)
	if err != nil || !strings.Contains(out, "[notes.db]\nmode = \"auto\"\n") {
		t.Fatalf("%v\n%s", err, out)
	}
}
