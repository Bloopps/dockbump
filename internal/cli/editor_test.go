package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// L'éditeur : $VISUAL, puis $EDITOR, puis le premier installé parmi nano, editor et vi (sudo retire souvent les
// variables, et vi manque sur certains serveurs).
func TestEditorIsTheUsersChoiceThenNano(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	install := func(name string) {
		script := "#!/bin/sh\necho " + name + " \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vars := map[string]string{}
	run := func() (string, error) {
		var out bytes.Buffer
		e := &Env{Stdout: &out, Stderr: &out, Getenv: func(k string) string { return vars[k] }}
		err := e.runEditor("/x/config.toml")
		return strings.TrimSpace(out.String()), err
	}
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "aucun éditeur trouvé (nano, editor, vi)") {
		t.Fatalf("sans éditeur : %v", err)
	}
	for _, s := range []struct{ install, visual, editor, want string }{
		{"vi", "", "", "vi /x/config.toml"},
		{"editor", "", "", "editor /x/config.toml"},
		{"nano", "", "", "nano /x/config.toml"},
		{"mine", "", "mine -w", "mine -w /x/config.toml"},
		{"visual", "visual", "mine", "visual /x/config.toml"},
	} {
		install(s.install)
		vars["VISUAL"], vars["EDITOR"] = s.visual, s.editor
		if got, err := run(); err != nil || got != s.want {
			t.Errorf("après %s : obtenu %q (%v), attendu %q", s.install, got, err, s.want)
		}
	}
}
