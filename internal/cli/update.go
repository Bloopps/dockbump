package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/selfupdate"
	"github.com/Bloopps/dockbump/internal/updater"
)

// updateCmd met le binaire à jour depuis la dernière release. Rien d'autre n'est touché : ni configuration, ni état, ni conteneur.
// --check et --dry-run se contentent de comparer les versions.
func updateCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	log = newPalette(env).styled(log)
	res, err := selfupdate.Run(env.UpdateDeps(), sub.flags["--check"] || g.dryRun, log)
	if err != nil {
		return 0, fmt.Errorf("dockbump n'a pas pu être mis à jour : %w.\nLe programme installé n'a pas été modifié.", err)
	}
	if res.Updated {
		restartPage(env, log)
	}
	return 0, nil
}

// restartPage relance la page de suivi si elle tourne : sinon elle garderait l'ancien programme en mémoire. Sans effet si elle est arrêtée.
func restartPage(env *Env, log func(string)) {
	if _, there := exists(filepath.Join(env.UnitDir, pageUnit)); !there {
		return
	}
	if r := env.NewRunner(false, func(string) {}).Run([]string{"systemctl", "try-restart", pageUnit}, true, 60*time.Second); r.RC != 0 {
		log("⚠ La page web n'a pas pu être redémarrée (" + shortErr(r) + ").\nPour la redémarrer :\n  sudo systemctl restart " + pageUnit)
	}
}

// toolOf : ce que le passage fait d'une nouvelle version de l'outil. Il n'installe que s'il est lui-même le programme installé : un
// binaire lancé d'ailleurs (essai, téléchargement) se contente d'annoncer.
func toolOf(env *Env, ch *config.Choices) *updater.Tool {
	d, root := env.UpdateDeps(), ch.Resolve("", "")
	t := &updater.Tool{Current: d.Current, Arch: d.GOARCH, Mode: ch.Tool, Cooldown: root.Delai, Window: root.Fenetre}
	if d.Target == env.InstallBin {
		t.Install = func(tag string) error {
			if err := selfupdate.Install(d, tag); err != nil {
				return err
			}
			restartPage(env, func(string) {})
			return nil
		}
	}
	return t
}

// runsAs lance le binaire téléchargé (« version ») et vérifie qu'il répond la version attendue : un fichier intact mais qui ne démarre
// pas sur ce serveur n'est pas installé.
func (e *Env) runsAs(path, tag string) error {
	r := e.NewRunner(false, func(string) {}).Run([]string{path, "version"}, false, 20*time.Second)
	if r.RC != 0 {
		return errors.New("le binaire téléchargé ne démarre pas sur ce serveur")
	}
	if f := strings.Fields(r.Out); len(f) < 2 || f[0] != "dockbump" || f[1] != tag {
		return errors.New("le binaire téléchargé n'annonce pas la version attendue")
	}
	return nil
}
