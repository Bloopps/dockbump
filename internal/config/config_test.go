package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustedFile(t *testing.T) {
	const p = "/etc/dockbump/updates.toml"
	if err := CheckTrusted(p, 0, 1000, fs.FileMode(0o644)); err == nil || !strings.Contains(err.Error(), "sudo chown root:root "+p) {
		t.Errorf("pas à root : %v", err)
	}
	if err := CheckTrusted(p, 0, 0, fs.FileMode(0o666)); err == nil {
		t.Error("modifiable par tous")
	}
	if err := CheckTrusted(p, 0, 0, fs.FileMode(0o664)); err == nil {
		t.Error("modifiable par le groupe")
	}
	if err := CheckTrusted(p, 0, 0, fs.FileMode(0o602)); err == nil {
		t.Error("modifiable par les autres")
	}
	for _, mode := range []fs.FileMode{0o644, 0o600, 0o640, 0o444} {
		if err := CheckTrusted(p, 0, 0, mode); err != nil {
			t.Errorf("%o : %v", mode, err)
		}
	}
	if err := CheckTrusted(p, 1000, 1000, fs.FileMode(0o666)); err != nil {
		t.Errorf("pas root : pas de contrainte : %v", err)
	}
	if err := CheckTrustedFile(filepath.Join(t.TempDir(), "x")); err != nil && os.Geteuid() != 0 {
		t.Errorf("hors root : %v", err)
	}
}

// L'exemple fourni est valide, ne met aucune pile en auto (règle du projet) et montre les tables de pile et de service.
func TestExampleIsValid(t *testing.T) {
	c, err := LoadChoices(filepath.Join("..", "..", "examples", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Stacks) < 3 {
		t.Fatalf("%d piles", len(c.Stacks))
	}
	services := 0
	for _, s := range c.Stacks {
		if e := c.Resolve(s.Name, "x"); e.Mode != "notify" {
			t.Errorf("%s : mode %q (aucune pile en auto dans un exemple)", s.Name, e.Mode)
		}
		for _, name := range s.SvcOrder {
			services++
			if e := c.Resolve(s.Name, name); e.Mode != "notify" {
				t.Errorf("%s/%s : mode %q", s.Name, name, e.Mode)
			}
		}
	}
	if services == 0 {
		t.Error("l'exemple montre une table [pile.service]")
	}
}
