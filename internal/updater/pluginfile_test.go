package updater

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/traefik"
)

const staticYAML = `# configuration statique
experimental:
  plugins:
    bouncer: # pare-feu
      moduleName: github.com/example/bouncer
      version: v1.8.1 # suivi
    geo:
      moduleName: github.com/example/geo
      version: "v0.3.0"
`

// fileWorld : un Updater réduit à ce que les fichiers demandent (dossier d'état, horloge).
func fileWorld(t *testing.T) (*Updater, string, string) {
	t.Helper()
	tmp := t.TempDir()
	cfg := &config.Config{Settings: config.DefaultSettings()}
	cfg.Settings.StateFile = filepath.Join(tmp, "state", "state.json")
	u := &Updater{cfg: cfg, now: func() int64 { return 1_797_000_000 }}
	conf := filepath.Join(tmp, "conf_traefik")
	if err := os.Mkdir(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(conf, "traefik.yml")
	if err := os.WriteFile(path, []byte(staticYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil { // hors umask
		t.Fatal(err)
	}
	return u, path, filepath.Join(tmp, "state", "plugins")
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func ownerOf(t *testing.T, path string) (int, int) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	return int(st.Uid), int(st.Gid)
}

// noTemp : aucun fichier temporaire laissé à côté de la configuration.
func noTemp(t *testing.T, dir string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".dockbump-") {
			t.Fatalf("fichier temporaire laissé : %s", e.Name())
		}
	}
}

func TestSetPluginVersionChangesOneLineAndKeepsACopy(t *testing.T) {
	u, path, backups := fileWorld(t)
	uid, gid := ownerOf(t, path)
	e, err := u.setPluginVersion("traefik", path, "bouncer", "v1.8.5")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want := strings.Replace(staticYAML, "version: v1.8.1 # suivi", "version: v1.8.5 # suivi", 1)
	if string(got) != want {
		t.Fatalf("fichier écrit :\n%s", got)
	}
	if m := modeOf(t, path); m != 0o640 {
		t.Fatalf("droits %o, attendu 640", m)
	}
	if u2, g2 := ownerOf(t, path); u2 != uid || g2 != gid {
		t.Fatalf("propriétaire %d:%d, attendu %d:%d", u2, g2, uid, gid)
	}
	noTemp(t, filepath.Dir(path))
	// la copie : dossier d'état, 0600, contenu d'avant, empreinte juste
	if filepath.Dir(e.Backup) != backups || !strings.HasPrefix(filepath.Base(e.Backup), "traefik-20261211T144000Z-01-") {
		t.Fatalf("copie %s", e.Backup)
	}
	if m := modeOf(t, backups); m != 0o700 {
		t.Fatalf("dossier des copies %o, attendu 700", m)
	}
	if m := modeOf(t, e.Backup); m != 0o600 {
		t.Fatalf("copie %o, attendu 600", m)
	}
	if b, _ := os.ReadFile(e.Backup); string(b) != staticYAML {
		t.Fatalf("copie :\n%s", b)
	}
	if e.Hash != hashOf([]byte(staticYAML)) || e.Path != path || e.Mode != 0o640 || e.UID != uid || e.GID != gid {
		t.Fatalf("modification %+v", e)
	}
	// remise
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := u.restoreStatic(e); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != staticYAML {
		t.Fatalf("après remise :\n%s", got)
	}
	if m := modeOf(t, path); m != 0o640 {
		t.Fatalf("droits après remise %o, attendu 640", m)
	}
	noTemp(t, filepath.Dir(path))
}

func TestRestoreStaticRefusesAModifiedCopy(t *testing.T) {
	u, path, _ := fileWorld(t)
	e, err := u.setPluginVersion("traefik", path, "bouncer", "v1.8.5")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Backup, []byte("experimental: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := u.restoreStatic(e); err == nil || !strings.Contains(err.Error(), "modifiée") {
		t.Fatalf("copie modifiée remise : %v", err)
	}
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "v1.8.5") {
		t.Fatalf("fichier touché :\n%s", got)
	}
	os.Remove(e.Backup)
	if err := u.restoreStatic(e); err == nil {
		t.Fatal("copie absente remise")
	}
}

func TestSetPluginVersionRefusesWithoutWriting(t *testing.T) {
	for _, tc := range []struct {
		why     string
		prepare func(t *testing.T, path string) string // renvoie le chemin donné à setPluginVersion
		name    string
		version string
		reason  string // le contrôle qui refuse, pas un autre
	}{
		{"lien symbolique", func(t *testing.T, path string) string {
			link := filepath.Join(filepath.Dir(path), "lien.yml")
			if err := os.Symlink(path, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, "bouncer", "v1.8.5", "lien symbolique"},
		{"lien dur", func(t *testing.T, path string) string {
			if err := os.Link(path, path+".autre"); err != nil {
				t.Fatal(err)
			}
			return path
		}, "bouncer", "v1.8.5", "plusieurs liens"},
		{"dossier", func(t *testing.T, path string) string { return filepath.Dir(path) }, "bouncer", "v1.8.5", "n'est pas un fichier"},
		{"absent", func(t *testing.T, path string) string { return path + ".absent" }, "bouncer", "v1.8.5", "illisible"},
		{"plugin absent", func(t *testing.T, path string) string { return path }, "autre", "v1.8.5", "absent de la configuration"},
		{"version refusée", func(t *testing.T, path string) string { return path }, "bouncer", "v1.8.5 # x", "refusée"},
		{"trop grand", func(t *testing.T, path string) string {
			big := staticYAML + "#" + strings.Repeat("x", traefik.MaxConfigSize) + "\n"
			if err := os.WriteFile(path, []byte(big), 0o640); err != nil {
				t.Fatal(err)
			}
			return path
		}, "bouncer", "v1.8.5", "trop grand"},
	} {
		t.Run(tc.why, func(t *testing.T) {
			u, path, backups := fileWorld(t)
			target := tc.prepare(t, path)
			before, _ := os.ReadFile(path)
			if _, err := u.setPluginVersion("traefik", target, tc.name, tc.version); err == nil {
				t.Fatal("accepté")
			} else if !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("refusé pour une autre raison : %v", err)
			}
			if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
				t.Fatal("fichier modifié")
			}
			if _, err := os.Stat(backups); err == nil {
				t.Fatal("copie écrite pour une modification refusée")
			}
			if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink == 0 && target != path && info.Mode().IsRegular() {
				t.Fatal("lien remplacé par un fichier")
			}
			noTemp(t, filepath.Dir(path))
		})
	}
}

func TestSetPluginVersionRestoresWhenTheWrittenFileReadsWrong(t *testing.T) {
	// Fichier à la taille maximale : la version plus longue le fait dépasser, la relecture échoue, la copie est remise.
	u, path, _ := fileWorld(t)
	pad := traefik.MaxConfigSize - len(staticYAML) - 2
	full := staticYAML + "#" + strings.Repeat("x", pad) + "\n"
	if len(full) != traefik.MaxConfigSize {
		t.Fatalf("taille %d", len(full))
	}
	if err := os.WriteFile(path, []byte(full), 0o640); err != nil {
		t.Fatal(err)
	}
	_, err := u.setPluginVersion("traefik", path, "bouncer", "v1.8.10")
	if err == nil || !strings.Contains(err.Error(), "copie remise") {
		t.Fatalf("erreur %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != full {
		t.Fatal("copie non remise")
	}
	if m := modeOf(t, path); m != 0o640 {
		t.Fatalf("droits %o après remise", m)
	}
}

func TestWriteAtomicRefusesAFileChangedMeanwhile(t *testing.T) {
	_, path, _ := fileWorld(t)
	err := writeAtomic(path, []byte("nouveau\n"), 0o640, -1, -1, []byte("ce qui avait été lu\n"))
	if err == nil {
		t.Fatal("fichier changé entre-temps écrasé")
	}
	if got, _ := os.ReadFile(path); string(got) != staticYAML {
		t.Fatal("fichier modifié")
	}
	noTemp(t, filepath.Dir(path))
}

func TestPluginBackupsKeepTheLastTenPerService(t *testing.T) {
	u, path, backups := fileWorld(t)
	clock := int64(1_797_000_000)
	u.now = func() int64 { return clock }
	// une copie d'un autre service au nom proche : jamais supprimée
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(backups, "traefik-dev-20200101T000000Z-01-traefik.yml")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	versions := []string{"v1.8.2", "v1.8.1"}
	kept := func() []string {
		entries, _ := os.ReadDir(backups)
		var mine []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "traefik-2") {
				mine = append(mine, e.Name())
			}
		}
		return mine
	}
	// douze à la même seconde : numéros 01 à 12, les deux plus anciennes supprimées, jamais un numéro réutilisé
	for i := range 12 {
		if _, err := u.setPluginVersion("traefik", path, "bouncer", versions[i%2]); err != nil {
			t.Fatalf("%d : %v", i, err)
		}
	}
	mine := kept()
	if len(mine) != pluginBackups || mine[0] != "traefik-20261211T144000Z-03-traefik.yml" ||
		mine[len(mine)-1] != "traefik-20261211T144000Z-12-traefik.yml" {
		t.Fatalf("copies gardées : %v", mine)
	}
	clock++
	last, err := u.setPluginVersion("traefik", path, "bouncer", "v1.8.4")
	if err != nil {
		t.Fatal(err)
	}
	mine = kept()
	if len(mine) != pluginBackups || mine[0] != "traefik-20261211T144000Z-04-traefik.yml" ||
		mine[len(mine)-1] != filepath.Base(last.Backup) || filepath.Base(last.Backup) != "traefik-20261211T144001Z-01-traefik.yml" {
		t.Fatalf("copies gardées : %v", mine)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("copie d'un autre service supprimée")
	}
	// horloge revenue en arrière : la nouvelle copie se trie en premier mais reste
	clock = 1_700_000_000
	e, err := u.setPluginVersion("traefik", path, "bouncer", "v1.8.3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.Backup); err != nil {
		t.Fatal("copie qui vient d'être écrite supprimée")
	}
	if err := u.restoreStatic(e); err != nil {
		t.Fatal(err)
	}
}

// Le propriétaire d'avant est gardé (lancé en root seulement : la suite « race » tourne en root dans Docker).
func TestSetPluginVersionKeepsTheOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("demande root (chown)")
	}
	u, path, _ := fileWorld(t)
	if err := os.Chown(path, 1234, 2345); err != nil {
		t.Fatal(err)
	}
	e, err := u.setPluginVersion("traefik", path, "bouncer", "v1.8.5")
	if err != nil {
		t.Fatal(err)
	}
	if uid, gid := ownerOf(t, path); uid != 1234 || gid != 2345 {
		t.Fatalf("propriétaire %d:%d après écriture", uid, gid)
	}
	if uid, _ := ownerOf(t, e.Backup); uid != 0 {
		t.Fatalf("copie à %d, attendu root", uid)
	}
	if err := os.Chown(path, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := u.restoreStatic(e); err != nil {
		t.Fatal(err)
	}
	if uid, gid := ownerOf(t, path); uid != 1234 || gid != 2345 {
		t.Fatalf("propriétaire %d:%d après remise", uid, gid)
	}
}

func TestCheckWrittenReadsTheFileOnDisk(t *testing.T) {
	_, path, _ := fileWorld(t)
	before, err := traefik.ReadPlugins(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkWritten(path, before, "bouncer", "v1.8.5"); err == nil {
		t.Fatal("version non écrite acceptée")
	}
	if err := checkWritten(path, before, "bouncer", "v1.8.1"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(strings.Replace(staticYAML, `"v0.3.0"`, `"v0.3.1"`, 1)), 0o640)
	if err := checkWritten(path, before, "bouncer", "v1.8.1"); err == nil {
		t.Fatal("autre plugin changé accepté")
	}
}

func TestChangedLines(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		n    int
	}{
		{"a\nb\n", "a\nb\n", 0},
		{"a\nb\n", "a\nc\n", 1},
		{"a\nb\r\n", "a\nb\n", 1},
		{"a\nb\n", "x\ny\n", 2},
		{"a\nb\n", "a\nb\nc\n", -1},
	} {
		if n := changedLines([]byte(tc.a), []byte(tc.b)); n != tc.n {
			t.Errorf("%q → %q : %d, attendu %d", tc.a, tc.b, n, tc.n)
		}
	}
}
