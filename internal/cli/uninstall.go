package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/selfupdate"
)

// `uninstall` retire tout ce que l'outil a posé : minuteur, page, unités systemd, binaire, réglages, état. Il ne supprime que
// ce qu'il reconnaît, nom par nom : un fichier inconnu dans l'un de ses dossiers est laissé en place et cité. Les conteneurs,
// les images et les fichiers compose ne sont jamais touchés.

// ownDir est le nom des dossiers de l'outil dans /etc et /var/lib.
const ownDir = "dockbump"

// Ce que l'outil écrit dans ses dossiers (motifs de filepath.Match). Tout nouveau fichier écrit par l'outil a sa ligne ici.
var (
	configFiles = []string{"config.toml", "config.toml.bak-*", "webhook", "webhook.format", "github_token",
		"updates.toml", "updates.toml.bak-*", "discord_webhook", ".init-*", ".edit-*", ".secret-*", ".install-*"}
	stateFiles = []string{"state.json", "state.json.*", "lock", "config-error", ".state-*", ".install-*", ".secret-*"}
	stateDirs  = []string{page.Dir, "docker", "plugins"}
)

// removal est un groupe de l'aperçu : ce qu'il contient et les chemins à supprimer, les dossiers après leur contenu.
type removal struct {
	what  string
	paths []string // fichiers, liens, ou dossiers entiers de l'outil
	dirs  []string // dossiers supprimés seulement s'ils sont vides à la fin
}

type uninstallPlan struct {
	units  []string // unités présentes, à arrêter et désactiver
	cache  []string // dossier du certificat de la page : effacé par systemd (stopUnits), cité dans l'aperçu
	groups []removal
	binary []string
	kept   []string // laissé en place, avec la raison
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ownFiles sépare le contenu d'un dossier de l'outil : ce qu'il a écrit, et le reste. Un dossier absent n'a rien ; un lien
// symbolique à la place du dossier n'est pas suivi.
func ownFiles(dir string, files, dirs []string) (own, other []string, err error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !fi.IsDir() {
		return nil, []string{dir}, nil
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range list {
		patterns := files
		if e.IsDir() {
			patterns = dirs
		}
		path := filepath.Join(dir, e.Name())
		if matchAny(patterns, e.Name()) {
			own = append(own, path)
		} else {
			other = append(other, path)
		}
	}
	return own, other, nil
}

func matchAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}

// planUninstall relève ce qui est installé. Rien n'est modifié ici.
func planUninstall(env *Env, p paths.Paths, keepData bool) (uninstallPlan, error) {
	var pl uninstallPlan
	units := removal{what: "unités systemd"}
	for _, u := range providedUnits() {
		path := filepath.Join(env.UnitDir, u.name)
		if present(path) {
			pl.units = append(pl.units, u.name)
			units.paths = append(units.paths, path)
		}
		baks, _ := filepath.Glob(path + ".bak-*")
		units.paths = append(units.paths, baks...)
		drop := path + ".d" // surcharge de « systemctl edit » : elle ne sert à rien sans l'unité
		own, other, err := ownFiles(drop, []string{"*.conf"}, nil)
		if err != nil {
			return pl, err
		}
		units.paths = append(units.paths, own...)
		pl.kept = append(pl.kept, other...)
		if present(drop) && len(other) == 0 {
			units.dirs = append(units.dirs, drop)
		}
	}
	pl.add(units)
	if dir := filepath.Join(env.CacheDir, "dockbump-page"); slices.Contains(pl.units, pageUnit) && present(dir) {
		pl.cache = []string{dir}
	}
	for _, d := range []struct {
		what, dir   string
		files, dirs []string
	}{
		{"réglages, adresse de notification, jeton GitHub", p.ConfigDir, configFiles, nil},
		{"historique, identifiants de registre, copies de sauvegarde", p.StateDir, stateFiles, stateDirs},
	} {
		if keepData {
			if present(d.dir) {
				pl.kept = append(pl.kept, d.dir)
			}
			continue
		}
		own, other, err := ownFiles(d.dir, d.files, d.dirs)
		if err != nil {
			return pl, err
		}
		grp := removal{what: d.what, paths: own}
		if present(d.dir) && len(other) == 0 {
			grp.dirs = []string{d.dir}
		}
		pl.add(grp)
		pl.kept = append(pl.kept, other...)
	}
	if present(env.InstallBin) {
		pl.binary = append(pl.binary, env.InstallBin)
	}
	temps, _ := filepath.Glob(filepath.Join(filepath.Dir(env.InstallBin), ".dockbump-*.new"))
	pl.binary = append(pl.binary, temps...)
	return pl, nil
}

func (pl *uninstallPlan) add(r removal) {
	if len(r.paths)+len(r.dirs) > 0 {
		pl.groups = append(pl.groups, r)
	}
}

func (pl *uninstallPlan) empty() bool { return len(pl.groups)+len(pl.binary) == 0 }

func (pl *uninstallPlan) show(pal palette, log func(string)) {
	pal = pal.screen(pal.width, wideFrame)
	log(pal.titled(pal.amber(), "À supprimer", ""))
	log(pal.bar(""))
	section := func(what string, paths, dirs []string) {
		log(pal.bar(what))
		for _, l := range append(append([]string{}, paths...), dirs...) {
			log(pal.bar("  " + pal.dim(l)))
		}
	}
	if len(pl.binary) > 0 {
		section("le programme dockbump lui-même", pl.binary, nil)
	}
	for _, g := range pl.groups {
		section(g.what, g.paths, g.dirs)
	}
	if len(pl.cache) > 0 {
		section("certificat de la page de suivi", pl.cache, nil)
	}
	log(pal.end(""))
	if len(pl.kept) > 0 {
		log(pal.title("Laissé en place", ""))
		for _, k := range pl.kept {
			log(pal.bar(pal.dim(k)))
		}
		log(pal.end(""))
	}
	margin := ""
	if pal.frame {
		margin = " " // aligné sur les cadres
	}
	for _, l := range wrapWords("Vos conteneurs, vos images et vos fichiers compose ne sont pas touchés.", less(pal.width, 2)) {
		log(margin + l)
	}
	if len(pl.binary) > 0 {
		first := pal.warn("⚠") + " "
		for _, l := range wrapWords("Le programme est supprimé aussi : la commande « dockbump » n'existera plus. Pour la retrouver, il faudra réinstaller.", less(pal.width, 4)) {
			log(margin + first + l)
			first = "  "
		}
	}
}

// stopUnits arrête et désactive ce qui tourne, puis fait effacer par systemd ce qu'il garde pour ces unités : le certificat de la
// page (dossier de cache d'un utilisateur éphémère) et l'heure du dernier passage. Une unité qui ne s'arrête pas est une erreur :
// supprimer ses fichiers la laisserait tourner.
func stopUnits(run dockerx.Runner, units []string, log func(string)) error {
	sys := func(args ...string) dockerx.Result {
		return run.Run(append([]string{"systemctl"}, args...), true, 60*time.Second)
	}
	for _, u := range units {
		if u == serviceUnit { // lancée par le minuteur ; le verrou garantit qu'aucun passage n'est en cours
			sys("reset-failed", u) // sinon une unité dont le dernier passage a échoué resterait listée ; sans effet si elle n'a pas échoué
			continue
		}
		if r := sys("disable", "--now", u); r.RC != 0 {
			return fmt.Errorf("systemctl disable --now %s a échoué (%s) : rien n'est supprimé", u, shortErr(r))
		}
		log("✓ arrêt de " + u)
		what := "state"
		if u == pageUnit {
			what = "cache"
		}
		if r := sys("clean", "--what="+what, u); r.RC != 0 {
			log("⚠ à faire à la main : sudo systemctl clean --what=" + what + " " + u + " (" + shortErr(r) + ")")
		}
	}
	return nil
}

func uninstallCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	if g.config != "" {
		return 0, usagef("uninstall : --config n'est pas accepté (seuls les dossiers de l'outil sont supprimés)")
	}
	p := toolPaths(env, g)
	for _, d := range []string{p.ConfigDir, p.StateDir} {
		// Ces dossiers peuvent venir de l'environnement. Avec STATE_DIRECTORY=/var/lib, « docker » serait celui de Docker lui-même.
		if filepath.Base(d) != ownDir {
			return 0, fmt.Errorf("%s n'est pas un dossier de dockbump (son nom doit être « %s ») : rien n'est supprimé", d, ownDir)
		}
	}
	keepData := sub.flags["--keep-data"]
	pl, err := planUninstall(env, p, keepData)
	if err != nil {
		return 0, err
	}
	if pl.empty() {
		log("dockbump n'est pas installé : rien à supprimer")
		return 0, nil
	}
	pl.show(newPalette(env), log)
	if g.dryRun {
		log("[simulation] rien n'est supprimé")
		return 0, nil
	}
	question := "Supprimer dockbump, ses réglages et son historique ? C'est définitif."
	if keepData {
		question = "Supprimer dockbump ? Les réglages et l'historique sont gardés."
	}
	if !sub.flags["--yes"] && !newPrompter(env).yes(question) {
		log("rien n'est supprimé")
		return 0, nil
	}
	if present(p.StateDir) {
		unlock, err := lock(p.Lock) // une mise à jour en cours ne doit pas être coupée
		if errors.Is(err, errBusy) {
			log("un passage est en cours : rien n'est supprimé, réessayer dans quelques minutes")
			return 1, nil
		}
		if err != nil {
			return 0, err
		}
		defer unlock()
		if pl, err = planUninstall(env, p, keepData); err != nil { // le verrou vient peut-être d'être créé
			return 0, err
		}
	}
	run := env.NewRunner(false, func(string) {})
	if err := stopUnits(run, pl.units, log); err != nil {
		return 0, err
	}
	failed := 0
	remove := func(del func(string) error, path string) {
		if err := del(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed++
			log("✗ " + path + " : " + err.Error())
		}
	}
	for _, grp := range pl.groups {
		for _, f := range grp.paths {
			remove(os.RemoveAll, f) // ne suit pas les liens symboliques
		}
		for _, d := range grp.dirs {
			remove(os.Remove, d) // vide seulement
		}
		log("✓ " + grp.what)
	}
	if len(pl.units) > 0 {
		if r := run.Run([]string{"systemctl", "daemon-reload"}, true, 60*time.Second); r.RC != 0 {
			log("⚠ à faire à la main : sudo systemctl daemon-reload (" + shortErr(r) + ")")
		}
	}
	if failed > 0 { // le binaire reste : la commande peut être relancée
		log(fmt.Sprintf("%d élément(s) non supprimé(s) ; le programme est gardé pour pouvoir relancer la commande", failed))
		return 1, nil
	}
	for _, b := range pl.binary {
		remove(os.Remove, b)
	}
	if failed > 0 {
		return 1, nil
	}
	if len(pl.binary) > 0 {
		log("✓ le programme dockbump lui-même")
	}
	if env.Binary != "" && env.Binary != env.InstallBin && present(env.Binary) {
		log("le fichier que vous venez de lancer reste à supprimer : " + env.Binary)
	}
	done := "dockbump est désinstallé : plus rien ne surveille ni ne met à jour vos applications"
	if len(pl.kept) > 0 {
		done += " (laissé en place : " + strings.Join(pl.kept, ", ") + ")"
	}
	log(done)
	log("pour le réinstaller : https://github.com/" + selfupdate.Repo + "#installation")
	return 0, nil
}
