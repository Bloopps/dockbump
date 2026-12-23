package cli

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Les deux dernières questions d'init : où envoyer les alertes, et faut-il lancer le passage toutes les heures. Les deux
// peuvent attendre : « Reste à faire » donne alors la commande. Jamais posées avec --yes, qui n'active rien.

// finishSetup pose les questions utiles ; vrai si quelque chose a été réglé.
func finishSetup(env *Env, pal palette, pr *prompter, run dockerx.Runner, p paths.Paths, log func(string)) bool {
	done := false
	if mode, _ := schedule(env); mode != passCheck { // en observation, aucun message ne part : rien à demander
		done = webhookStep(env, pal, pr, p, log)
	}
	return timerStep(env, pal, pr, run, log) || done
}

// webhookStep demande l'adresse des alertes. Entrée : plus tard. L'adresse n'est jamais affichée.
func webhookStep(env *Env, pal palette, pr *prompter, p paths.Paths, log func(string)) bool {
	if _, there := exists(p.Webhook); there {
		return false
	}
	log("")
	log(pal.title("Alertes", ""))
	log(pal.bar(""))
	pal.para("", "Pour être prévenu des nouvelles versions et des échecs, collez l'adresse d'un webhook (Discord, ntfy…). Un message de test part aussitôt.", nil, log)
	log(pal.end("Entrée : plus tard, avec sudo dockbump set-webhook"))
	saved := false
	question := "Adresse (la saisie reste invisible) : "
	for {
		raw, err := pr.hidden(env, question)
		if err != nil || strings.TrimSpace(raw) == "" {
			if !saved {
				log(" " + pal.dim("alertes : plus tard"))
			}
			return saved
		}
		_, sent, err := saveWebhook(env, p, false, func() (string, error) { return raw, nil }, func(string) {}, log)
		switch {
		case err != nil:
			log(" " + pal.warn("⚠") + " " + textutil.CleanText(err.Error(), 300))
			question = "Adresse (Entrée : plus tard) : "
		case !sent:
			saved = true
			log(" " + pal.warn("⚠") + " adresse enregistrée, mais le message de test n'est pas parti")
			question = "Une autre adresse (Entrée : garder celle-ci) : "
		default:
			log(" " + pal.ok("✓") + " adresse enregistrée, message de test envoyé")
			return true
		}
	}
}

// timerStep propose de lancer le passage toutes les heures. Sans réponse, rien n'est activé.
func timerStep(env *Env, pal palette, pr *prompter, run dockerx.Runner, log func(string)) bool {
	if _, there := exists(filepath.Join(env.UnitDir, timerUnit)); !there {
		return false
	}
	if timerActive(run) && run.Run([]string{"systemctl", "is-enabled", timerUnit}, false, 30*time.Second).RC == 0 {
		return false
	}
	log("")
	for {
		a, err := pr.ask("Vérifier automatiquement toutes les heures, dès maintenant ? [O/n] ")
		if err != nil {
			return false
		}
		switch strings.ToLower(a) {
		case "", "o", "oui", "y", "yes":
			if r := run.Run([]string{"systemctl", "enable", "--now", timerUnit}, true, 60*time.Second); r.RC != 0 {
				log(" " + pal.warn("⚠") + " passage automatique non activé : " + shortErr(r))
				return false
			}
			log(" " + pal.ok("✓") + " passage automatique activé, toutes les heures")
			return true
		case "n", "non", "no":
			return false
		}
		log("réponse non comprise : o ou n")
	}
}

// hidden lit une réponse sans l'afficher au terminal ; hors terminal, la ligne suivante de l'entrée standard.
func (p *prompter) hidden(env *Env, question string) (string, error) {
	if !env.IsTerminal(env.Stdin) {
		return p.ask(question)
	}
	if p.drop != nil && p.drop() {
		_, _ = p.r.Discard(p.r.Buffered()) // ne peut pas échouer : on ne jette que ce qui est déjà en mémoire
	}
	return env.ReadHidden(question)
}
