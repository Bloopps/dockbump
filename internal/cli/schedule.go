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
// est en auto), « check » observe seulement (ni message ni installation). L'unité fournie observe ; `init` pose la question.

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
		return "observation seulement, ni message ni installation"
	case mode == passRun && auto:
		return "il prévient, et installe ce qui est en auto après le délai"
	case mode == passRun:
		return "il prévient, n'installe rien : aucune application n'est en auto"
	}
	return "commande de l'unité non reconnue"
}

// scheduleStep règle le passage automatique pendant init. wanted : --passage ("" : non donné). fresh : init vient d'écrire
// l'unité. Une unité déjà là n'est changée que sur une réponse ou une option explicite.
func scheduleStep(env *Env, pal palette, pr *prompter, run dockerx.Runner, wanted string, yes, fresh, auto bool, log func(string)) (int, error) {
	mode, override := schedule(env)
	if override {
		if wanted != "" && wanted != mode {
			log("refusé : une surcharge systemd règle déjà le passage automatique ; la changer avec « sudo systemctl edit dockbump.service »")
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
	switch {
	case wanted != "":
	case yes && fresh:
		wanted = passRun
	case mode == passRun:
		return 0, nil
	case yes: // unité déjà là, en observation : on ne la change pas sans le demander
		log(" " + pal.warn("⚠") + " passage automatique : " + passText(mode, auto) + ". Pour qu'il suive vos choix :")
		log("     " + pal.cyan(runModeCmd))
		return 0, nil
	default:
		log("")
		log(pal.title("Passage automatique, toutes les heures", ""))
		log(pal.bar(""))
		first := "suivre vos choix : prévenir, et installer ce qui est en auto après le délai"
		if !auto {
			first = "suivre vos choix : prévenir (aucune application n'est en auto, rien ne s'installe seul)"
		}
		pal.para(pal.wrap("1", "1")+"  ", first, nil, log)
		pal.para(pal.wrap("1", "2")+"  ", "observer seulement : ni message, ni installation", nil, log)
		log(pal.end(""))
		for wanted == "" {
			a, err := pr.ask("Votre choix (Entrée : 1) : ")
			if err != nil {
				return 0, nil // pas de réponse : l'unité reste telle quelle
			}
			switch a {
			case "", "1":
				wanted = passRun
			case "2":
				wanted = passCheck
			default:
				log("réponse non comprise : 1 ou 2")
			}
		}
	}
	if err := setSchedule(env, run, wanted); err != nil {
		return 0, fmt.Errorf("réglage du passage automatique impossible : %w", err)
	}
	for i, l := range pal.wrapped("passage automatique : "+passText(wanted, auto), 0) {
		log(" " + map[bool]string{true: pal.ok("✓"), false: " "}[i == 0] + " " + l)
	}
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
		log(pal.warn("⚠") + " le passage automatique observe seulement : ni message, ni installation. Pour qu'il suive vos choix :")
		log("    " + pal.cyan(fix))
	}
	if !timerActive(run) {
		log(pal.warn("⚠") + " le passage automatique n'est pas en marche. Pour le lancer toutes les heures :")
		log("    " + pal.cyan(timerOnCmd))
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
	return "", usagef("init : --passage attend run (suivre vos choix) ou check (observer seulement)")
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
