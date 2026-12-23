package pagesrv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/page"
)

func TestDownFor(t *testing.T) {
	const now = int64(1797854400 + 3*3600)
	// un instantané fini il y a `ago` secondes, avec (next != 0) ou sans heure de prochain passage
	snap := func(ago int64, timer *page.Timer, exit int) *page.Snapshot {
		return &page.Snapshot{Start: now - ago - 60, End: now - ago, Exit: exit, Cmd: "run", Timer: timer}
	}
	next := func(in int64) *page.Timer { return &page.Timer{Active: "active", Next: now + in} }
	cases := []struct {
		name string
		snap *page.Snapshot
		want bool // l'outil ne tourne plus
	}{
		{"tout va bien : le prochain passage est dans 50 min", snap(600, next(50*60), 0), false},
		{"passage prévu il y a 29 min : en cours", snap(3600, next(-29*60), 0), false},
		{"passage prévu il y a 30 min pile", snap(3600, next(-30*60), 0), false},
		{"passage prévu il y a 31 min, aucun instantané depuis", snap(3600+31*60, next(-31*60), 0), true},
		{"passage manquant depuis deux jours", snap(48*3600, next(-47*3600), 0), true},
		{"le code 1 est un service en erreur, jamais un arrêt", snap(600, next(50*60), 1), false},
		{"sans heure prévue, instantané de 1 h 59", snap(7140, nil, 0), false},
		{"sans heure prévue, instantané de 2 h 01", snap(7260, nil, 0), true},
		{"minuteur arrêté à la fin du passage (aucune heure), instantané frais", snap(600, &page.Timer{Active: "inactive"}, 0), false},
		{"minuteur arrêté à la fin du passage, instantané de 3 h", snap(3*3600, &page.Timer{Active: "inactive"}, 0), true},
		{"aucun instantané", nil, false},
	}
	for _, c := range cases {
		got := downFor(now, c.snap)
		if (got != nil) != c.want {
			t.Errorf("%s : %+v, attendu %v", c.name, got, c.want)
		}
		if got != nil && (len(got.Cmds) != 1 || got.Cmds[0] != cmdStatus || got.Label == "") {
			t.Errorf("%s : commande %+v", c.name, got)
		}
	}
}

// Le serveur de la page ne lance aucune commande (ni systemctl, ni autre) et ne lit pas D-Bus.
func TestPageServerRunsNothing(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("sources : %v %v", files, err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"os/exec", "exec.Command", "dockerx", "systemctl show", "dbus"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s contient %q", f, bad)
			}
		}
	}
}
