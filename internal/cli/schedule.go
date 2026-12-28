package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
)

// Ce que fait le passage automatique, réglé dans l'unité systemd : « run » suit les choix du fichier (prévient, installe ce qui
// est en auto), « check » observe seulement (ni message ni installation). L'unité fournie observe ; `init` la fait suivre les choix.

const (
	passRun   = "run"
	passCheck = "check"

	serviceUnit = "dockbump.service"
	timerUnit   = "dockbump.timer"
	timerOnCmd  = "sudo systemctl enable --now " + timerUnit
	runModeCmd  = "sudo dockbump init --passage run"
)

// execMode : une ligne ExecStart de l'outil qui se termine par sa commande (« …/dockbump [options] check »).
var execMode = regexp.MustCompile(`(?m)^(\s*ExecStart=\S*dockbump\b[^\n]*?[ \t])(check|run)[ \t]*$`)

// modeOf : la commande de la dernière ligne ExecStart d'un texte d'unité ("" : aucune, ou autre chose que check et run).
// has : le texte a une ligne ExecStart non vide.
func modeOf(unit string) (mode string, has bool) {
	for _, l := range strings.Split(unit, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart=")
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		mode, has = "", true
		if m := execMode.FindStringSubmatch(l); m != nil && !strings.Contains(l, "--dry-run") {
			mode = m[2]
		}
	}
	return mode, has
}

// schedule : ce que lance le minuteur ("" : unité absente ou commande inconnue). override : c'est une surcharge du
// propriétaire (« systemctl edit ») qui le décide, elle n'est jamais modifiée ici.
func schedule(env *Env) (mode string, override bool) {
	b, err := os.ReadFile(filepath.Join(env.UnitDir, serviceUnit))
	if err != nil {
		return "", false
	}
	mode, _ = modeOf(string(b))
	drops, _ := filepath.Glob(filepath.Join(env.UnitDir, serviceUnit+".d", "*.conf")) // triés, comme systemd les lit
	for _, d := range drops {
		if b, err := os.ReadFile(d); err == nil {
			if m, has := modeOf(string(b)); has {
				mode, override = m, true
			}
		}
	}
	return mode, override
}

// setSchedule écrit la commande dans l'unité installée, puis recharge systemd. Le minuteur garde son état.
func setSchedule(env *Env, run dockerx.Runner, mode string) error {
	path := filepath.Join(env.UnitDir, serviceUnit)
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	next := execMode.ReplaceAllString(string(b), "${1}"+mode)
	if next == string(b) {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, []byte(next), fi.Mode().Perm()); err != nil {
		return err
	}
	if r := run.Run([]string{"systemctl", "daemon-reload"}, true, 60*time.Second); r.RC != 0 {
		return fmt.Errorf("systemctl daemon-reload a échoué : %s", shortErr(r))
	}
	return nil
}

// passText : ce que fait un passage automatique, en une phrase.
func passText(mode string, auto bool) string {
	switch {
	case mode == passCheck:
		return "observation seule, sans message ni installation"
	case mode == passRun && auto:
		return "notification, puis installation après le délai pour les applications en auto"
	case mode == passRun:
		return "notification seule, aucune application n'est en auto"
	}
	return "commande de l'unité non reconnue"
}

// scheduleStep règle ce que lance le passage automatique pendant init. wanted : --passage ("" : non donné). fresh : init vient
// d'écrire l'unité, elle suit alors les choix. Une unité déjà là n'est changée que sur une réponse (timerStep) ou une option.
func scheduleStep(env *Env, pal palette, run dockerx.Runner, wanted string, yes, fresh, auto bool, log func(string)) (int, error) {
	mode, override := schedule(env)
	if override {
		if wanted != "" && wanted != mode {
			log("refusé : une surcharge systemd règle déjà la vérification automatique ; pour la modifier : sudo systemctl edit dockbump.service")
			return 1, nil
		}
		return 0, nil
	}
	if mode == "" {
		if wanted != "" {
			log("refusé : unité " + filepath.Join(env.UnitDir, serviceUnit) + " absente ou modifiée, rien n'est changé")
			return 1, nil
		}
		return 0, nil
	}
	quiet := false
	switch {
	case wanted != "":
	case fresh:
		wanted, quiet = passRun, !yes // au terminal, la question qui suit le dit
	case mode == passRun || !yes:
		return 0, nil
	default: // unité déjà là, en observation : on ne la change pas sans le demander
		pal.para(pal.warn("⚠")+" ", "Vérification automatique : "+passText(mode, auto)+". Pour appliquer vos choix :", nil, log)
		log(pal.bar("  " + pal.strong(runModeCmd)))
		return 0, nil
	}
	if err := setSchedule(env, run, wanted); err != nil {
		return 0, fmt.Errorf("réglage de la vérification automatique impossible : %w", err)
	}
	if quiet {
		return 0, nil
	}
	pal.para(pal.ok("✓")+" ", "Vérification automatique : "+passText(wanted, auto), nil, log)
	return 0, nil
}

// timerActive dit si le minuteur tourne.
func timerActive(run dockerx.Runner) bool {
	return run.Run([]string{"systemctl", "is-active", timerUnit}, false, 30*time.Second).RC == 0
}

// scheduleHint : après un changement de choix, ce qui les empêche d'agir (observation seulement, minuteur arrêté). Rien si
// l'outil n'est pas installé avec systemd.
func scheduleHint(env *Env, run dockerx.Runner, pal palette, log func(string)) {
	if _, there := exists(filepath.Join(env.UnitDir, timerUnit)); !there {
		return
	}
	mode, override := schedule(env)
	if mode == passCheck {
		fix := runModeCmd
		if override {
			fix = "sudo systemctl edit " + serviceUnit
		}
		log(pal.warn("⚠") + " La vérification automatique est en observation seule, sans message ni installation. Pour appliquer vos choix :")
		log("    " + pal.strong(fix))
	}
	if !timerActive(run) {
		log(pal.warn("⚠") + " La vérification automatique n'est pas active. Pour l'activer :")
		log("    " + pal.strong(timerOnCmd))
	}
}

// passages : valeurs de --passage.
var passages = []string{passRun, passCheck}

func passageFlag(sub subArgs) (string, error) {
	v := sub.values["--passage"]
	if len(v) == 0 {
		return "", nil
	}
	if last := v[len(v)-1]; slices.Contains(passages, last) {
		return last, nil
	}
	return "", usagef("L'option --passage attend run (appliquer les réglages) ou check (observer seulement)")
}

// anyAuto : au moins une pile ou un service en auto.
func anyAuto(ch *config.Choices) bool {
	for _, s := range ch.Stacks {
		if ch.Resolve(s.Name, "").Mode == "auto" {
			return true
		}
		for n := range s.Services {
			if ch.Resolve(s.Name, n).Mode == "auto" {
				return true
			}
		}
	}
	return false
}

// withHint : après un fichier vraiment changé, ce qui empêche ses choix d'agir (scheduleHint).
func withHint(env *Env, g globals, before []byte, path string, log func(string)) func(int, error) (int, error) {
	return func(code int, err error) (int, error) {
		if now, rerr := os.ReadFile(path); err == nil && code == 0 && !g.dryRun && rerr == nil && string(now) != string(before) {
			scheduleHint(env, env.NewRunner(false, func(string) {}), newPalette(env), log)
		}
		return code, err
	}
}

// timerOn dit si le minuteur tourne, et tournera encore après un redémarrage.
func timerOn(run dockerx.Runner) bool {
	return timerActive(run) && run.Run([]string{"systemctl", "is-enabled", timerUnit}, false, 30*time.Second).RC == 0
}
