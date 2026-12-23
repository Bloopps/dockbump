package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/paths"
)

// installStep est une étape d'installation que `init` sait faire lui-même. kind : "dir", "bin" ou "unit" (ce qu'elle
// règle : un contrôle en échec que l'installation corrige n'est pas affiché comme un problème). path : le dossier créé.
type installStep struct {
	what, kind, path string
	cmd              string // commande citée par l'étape, seule sur sa ligne
	do               func() error
}

func sameContent(a, b string) bool {
	fa, err := os.Open(a)
	if err != nil {
		return false
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false
	}
	defer fb.Close()
	ia, _ := fa.Stat()
	ib, _ := fb.Stat()
	if ia.Size() != ib.Size() {
		return false
	}
	x, _ := io.ReadAll(fa)
	y, _ := io.ReadAll(fb)
	return bytes.Equal(x, y)
}

// installPlan liste ce qui manque : dossiers, binaire à sa place, unités systemd absentes ou d'une version plus
// ancienne (remplacées après sauvegarde). Rien n'est modifié ici.
func installPlan(env *Env, p paths.Paths) (steps []installStep, reload bool) {
	var dirs []string
	var mk []func() error
	for _, d := range []struct {
		path string
		mode os.FileMode
	}{
		{p.ConfigDir, 0o755}, {p.StateDir, 0o700}, {p.DockerConfig, 0o700},
		{filepath.Join(p.StateDir, page.Dir), 0o755}, // l'instantané de la page : lisible par l'utilisateur éphémère de la page
	} {
		d := d
		if fi, ok := exists(d.path); ok && fi.IsDir() {
			continue
		}
		dirs = append(dirs, d.path)
		mk = append(mk, func() error {
			if err := os.MkdirAll(d.path, d.mode); err != nil {
				return err
			}
			return os.Chmod(d.path, d.mode)
		})
	}
	for i, d := range dirs {
		steps = append(steps, installStep{what: "créer " + d, kind: "dir", path: d, do: mk[i]})
	}
	if self, target := env.Binary, env.InstallBin; self != "" {
		a, errA := os.Stat(self)
		b, errB := os.Stat(target)
		if errA == nil && (errB != nil || (!os.SameFile(a, b) && !sameContent(self, target))) {
			what := "installer le binaire dans " + filepath.Dir(target)
			if errB == nil {
				what += " (remplace la version en place)"
			}
			steps = append(steps, installStep{what: what, kind: "bin", do: func() error { return copyExecutable(self, target) }})
		}
	}
	for _, u := range providedUnits() {
		u := u
		path := filepath.Join(env.UnitDir, u.name)
		if _, ok := exists(path); ok {
			continue // une unité déjà là peut avoir été adaptée : remplacée seulement si elle est d'une version plus ancienne
		}
		reload = true
		what := "installer l'unité systemd " + u.name
		cmd := ""
		if u.name == pageUnit {
			what += " (page de suivi, facultative ; pas activée, à faire ensuite si elle vous sert) :"
			cmd = "sudo systemctl enable --now " + pageUnit
		}
		steps = append(steps, installStep{what: what, cmd: cmd, kind: "unit", do: func() error {
			if err := os.MkdirAll(env.UnitDir, 0o755); err != nil {
				return err
			}
			// l'unité fournie vise les chemins par défaut : on y met ceux de cette installation
			return writeFileAtomic(path, []byte(renderUnit(env, u.body)), 0o644)
		}})
	}
	for _, c := range outdatedUnits(env, "") {
		c := c
		reload = true
		steps = append(steps, installStep{what: "mettre à jour l'unité systemd " + c.name + " (ancienne version, sauvegardée)",
			kind: "unit", do: func() error {
				_, err := replaceUnit(env, c)
				return err
			}})
	}
	return steps, reload
}

// renderUnit met dans l'unité fournie le chemin du binaire de cette installation.
func renderUnit(env *Env, body string) string {
	body = strings.ReplaceAll(body, "/usr/local/sbin/dockbump", env.InstallBin)
	return strings.ReplaceAll(body, "ReadWritePaths=/usr/local/sbin\n", "ReadWritePaths="+filepath.Dir(env.InstallBin)+"\n")
}

// writeFileAtomic écrit un fichier de façon atomique avec les droits donnés.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".install-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func copyExecutable(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(to, data, 0o755)
}

// runInstall exécute les étapes, puis recharge systemd si des unités ont été écrites. Renvoie la première erreur.
func runInstall(run dockerx.Runner, steps []installStep, reload bool, log func(string)) error {
	for _, s := range steps {
		if err := s.do(); err != nil {
			return fmt.Errorf("%s : %w", s.what, err)
		}
		log("✓ " + s.what)
	}
	if reload {
		if r := run.Run([]string{"systemctl", "daemon-reload"}, true, 60*time.Second); r.RC != 0 {
			return fmt.Errorf("systemctl daemon-reload a échoué : %s", shortErr(r))
		}
		log("✓ systemctl daemon-reload")
	}
	return nil
}
