package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/deploy"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/pagesrv"
	"github.com/Bloopps/dockbump/internal/paths"
)

var unitMarker = regexp.MustCompile(`(?m)^# dockbump-unit-version: (\d+)[ \t]*\n?`)

// pageUnit : l'unité de la page de suivi. Facultative : `init` et `migrate` la proposent, jamais activée sans une réponse.
const pageUnit = "dockbump-page.service"

type providedUnit struct{ name, body string }

// providedUnits : les unités fournies par ce binaire.
func providedUnits() []providedUnit {
	return []providedUnit{{"dockbump.service", deploy.Service}, {"dockbump.timer", deploy.Timer}, {pageUnit, deploy.PageService}}
}

// unitChange est une unité installée dont la version est plus ancienne que celle fournie par ce binaire, ou (create) une
// unité facultative absente que l'on propose de poser.
type unitChange struct {
	name, path string
	old, new   string
	create     bool
}

func withoutMarker(s string) string { return unitMarker.ReplaceAllString(s, "") }

func unitVersion(s string) int {
	m := unitMarker.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// outdatedUnits liste les unités installées qui ne sont pas à la version fournie. Une unité absente n'est pas listée (c'est
// `init` qui la pose). Une unité sans marqueur mais identique à la fournie (hors marqueur) est à jour ; une unité qui porte déjà
// le marqueur courant est à jour même si l'utilisateur l'a adaptée.
func outdatedUnits(env *Env, _ string) []unitChange {
	var out []unitChange
	for _, u := range providedUnits() {
		path := filepath.Join(env.UnitDir, u.name)
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		cur := string(b)
		want := renderUnit(env, u.body)
		if m := execLine.FindString(cur); m != "" && strings.HasSuffix(strings.TrimSpace(m), " run") {
			// le propriétaire a déjà passé le service en « run » : la nouvelle unité le garde
			want = strings.Replace(want, env.InstallBin+" check\n", env.InstallBin+" run\n", 1)
		}
		if u.name == pageUnit {
			want = keepPagePort(env, cur, want)
		}
		if unitVersion(cur) >= deploy.UnitVersion || withoutMarker(cur) == withoutMarker(want) {
			continue
		}
		out = append(out, unitChange{name: u.name, path: path, old: cur, new: want})
	}
	return out
}

var pageExec = regexp.MustCompile(`(?m)^ExecStart=(\S+) page --port ([0-9]{1,5})[ \t]*$`)

// pagePort : le port de la page dans l'unité installée.
func pagePort(env *Env) string {
	if b, err := os.ReadFile(filepath.Join(env.UnitDir, pageUnit)); err == nil {
		if m := pageExec.FindStringSubmatch(string(b)); m != nil {
			return m[2]
		}
	}
	return strconv.Itoa(pagesrv.DefaultPort)
}

// keepPagePort : le propriétaire a choisi un autre port dans l'unité installée (« page --port 9000 ») : la nouvelle unité le garde.
func keepPagePort(env *Env, installed, want string) string {
	m := pageExec.FindStringSubmatch(installed)
	if m == nil || m[1] != env.InstallBin {
		return want
	}
	return strings.Replace(want, "ExecStart="+env.InstallBin+" page\n", "ExecStart="+env.InstallBin+" page --port "+m[2]+"\n", 1)
}

// missingPageUnit : la page de suivi n'est pas installée ; on la propose (elle n'est jamais activée par l'outil).
func missingPageUnit(env *Env) []unitChange {
	path := filepath.Join(env.UnitDir, pageUnit)
	if _, ok := exists(path); ok {
		return nil
	}
	return []unitChange{{name: pageUnit, path: path, new: renderUnit(env, deploy.PageService), create: true}}
}

// replaceUnit sauvegarde l'unité installée (.bak-DATE, mêmes droits) puis écrit la version fournie ; renvoie la sauvegarde.
func replaceUnit(env *Env, c unitChange) (string, error) {
	info, err := os.Stat(c.path)
	if err != nil {
		return "", err
	}
	backup := c.path + ".bak-" + env.Now().Format("20060102-150405")
	for i := 2; ; i++ {
		if _, err := os.Lstat(backup); errors.Is(err, os.ErrNotExist) {
			break
		}
		backup = fmt.Sprintf("%s.bak-%s-%d", c.path, env.Now().Format("20060102-150405"), i)
	}
	if err := writeFileAtomic(backup, []byte(c.old), info.Mode().Perm()); err != nil {
		return "", fmt.Errorf("Copie de l'ancien fichier impossible, rien n'a été modifié : %w", err)
	}
	if err := writeFileAtomic(c.path, []byte(c.new), info.Mode().Perm()); err != nil {
		return "", fmt.Errorf("Écriture impossible, l'ancienne unité est conservée : %w", err)
	}
	return backup, nil
}

// offerPageUnit propose de poser la page de suivi (absente) : aperçu, confirmation, dossier page/ puis unité. Elle n'est ni
// activée ni démarrée : c'est au propriétaire de le décider. Renvoie vrai si l'unité a été écrite.
func offerPageUnit(env *Env, g globals, p *prompter, yes bool, c unitChange, log func(string)) (bool, error) {
	log("Page web (facultative) : l'unité systemd " + c.path + " n'est pas installée. Contenu proposé :")
	fmt.Fprint(env.Stdout, newPalette(env).indented(unifiedDiff(c.path, "", c.new)))
	if g.dryRun {
		log("Simulation : rien n'a été modifié.")
		return false, nil
	}
	if !yes && !p.yes("Installer cette unité sans l'activer ?") {
		log("La page web n'a pas été installée.")
		return false, nil
	}
	if err := installPageUnit(env, g, c); err != nil {
		return false, err
	}
	log("✓ Unité installée : " + c.path + "\nPour activer la page web :\n  sudo systemctl enable --now " + pageUnit)
	return true, nil
}

// installPageUnit crée le dossier page/ (monté en lecture seule par l'unité, qui doit le trouver au démarrage) puis écrit l'unité.
func installPageUnit(env *Env, g globals, c unitChange) error {
	if err := ensurePageDir(toolPaths(env, g)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(c.path, []byte(c.new), 0o644)
}

// ensurePageDir : le dossier de l'instantané, lisible par l'utilisateur éphémère de la page (le dossier d'état reste en 0700).
func ensurePageDir(p paths.Paths) error {
	d := filepath.Join(p.StateDir, page.Dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	return os.Chmod(d, 0o755)
}

// migrateUnits propose, unité par unité, de remplacer l'unité installée par la version fournie : aperçu des différences,
// confirmation, sauvegarde de l'ancienne, écriture atomique, puis `systemctl daemon-reload`. Renvoie le code de sortie.
func migrateUnits(env *Env, g globals, p *prompter, yes bool, changes []unitChange, log func(string)) (int, error) {
	log = newPalette(env).styled(log)
	changed := false
	for _, c := range changes {
		if c.create {
			ok, err := offerPageUnit(env, g, p, yes, c, log)
			if err != nil {
				return 0, err
			}
			changed = changed || ok
			continue
		}
		log("L'unité systemd " + c.path + " vient d'une version précédente de dockbump. Changements proposés :")
		fmt.Fprint(env.Stdout, newPalette(env).indented(unifiedDiff(c.path, c.old, c.new)))
		if g.dryRun {
			log("Simulation : rien n'a été modifié.")
			continue
		}
		if !yes && !p.yes("Remplacer cette unité ? Vos adaptations seront perdues, l'ancien fichier sera copié.") {
			log("L'unité n'a pas été modifiée : " + c.path)
			continue
		}
		backup, err := replaceUnit(env, c)
		if err != nil {
			return 0, err
		}
		log(fmt.Sprintf("✓ Unité remplacée : %s\nCopie de l'ancien fichier : %s", c.path, backup))
		changed = true
	}
	if changed {
		run := env.NewRunner(false, log)
		if r := run.Run([]string{"systemctl", "daemon-reload"}, true, 60*time.Second); r.RC != 0 {
			log("✗ systemd n'a pas pu être rechargé (" + shortErr(r) + ").\nPour le recharger :\n  sudo systemctl daemon-reload")
			return 1, nil
		}
		log("✓ systemd est rechargé. Aucun service n'a été redémarré.")
	}
	return 0, nil
}
