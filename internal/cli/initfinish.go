package cli

import (
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Les dernières questions d'init : où envoyer les alertes, faut-il lancer le passage toutes les heures, et la page de suivi.
// Toutes peuvent attendre : relancer init repose celles qui restent. Jamais posées avec --yes, qui n'active rien.

// finishSetup pose les questions utiles ; vrai si quelque chose a été réglé. passage : --passage. auto : une pile est en auto.
func finishSetup(env *Env, pal palette, pr *prompter, run dockerx.Runner, p paths.Paths, passage string, auto bool, log func(string)) bool {
	mode, override := schedule(env)
	t := timerState{on: timerOn(run), auto: auto, observes: mode == passCheck}
	// une unité en observation que personne n'a choisie : la réponse la fera suivre les choix
	t.follow = t.observes && !override && passage != passCheck
	done := false
	if !t.observes || t.follow { // en observation, aucun message ne part : pas d'adresse à demander
		done = webhookStep(env, pal, pr, p, log)
	}
	started := timerStep(env, pal, pr, run, t, log)
	done = pageStep(env, pal, pr, run, log) || started || done
	if started {
		firstPass(pal, run, p, log)
	}
	return done
}

// firstPass lance le premier passage sans attendre l'heure suivante : sinon la page reste vide jusque-là. Seulement sans
// historique : rien n'a encore été observé, donc le délai commence et rien ne peut être installé par ce passage.
func firstPass(pal palette, run dockerx.Runner, p paths.Paths, log func(string)) {
	if _, there := exists(p.State); there {
		return
	}
	if r := run.Run([]string{"systemctl", "start", "--no-block", serviceUnit}, true, 60*time.Second); r.RC != 0 {
		return // le minuteur le lancera dans l'heure
	}
	log("")
	log(" " + pal.ok("✓") + " premier passage lancé : son résultat arrive dans quelques minutes")
}

// pageStep propose d'activer la page de suivi et donne son adresse. Sans « oui », rien n'est activé : la page n'a pas de mot de
// passe. Rien n'est proposé sur une machine où elle refuserait de démarrer (adresse publique seulement).
func pageStep(env *Env, pal palette, pr *prompter, run dockerx.Runner, log func(string)) bool {
	if _, there := exists(filepath.Join(env.UnitDir, pageUnit)); !there {
		return false
	}
	ip, err := env.PageIP()
	if err != nil || run.Run([]string{"systemctl", "is-active", pageUnit}, false, 30*time.Second).RC == 0 {
		return false
	}
	log("")
	log(pal.title("Page de suivi", "facultative"))
	log(pal.bar(""))
	pal.para("", "Une page web, en lecture seule : ce qui est à jour, les nouvelles versions, les failles connues.", nil, log)
	log(pal.end("sans mot de passe : tout votre réseau local pourra la voir"))
	if !pr.yes("Activer la page de suivi ?") {
		log(" " + pal.dim("page de suivi : plus tard, en relançant sudo dockbump init"))
		return false
	}
	if r := run.Run([]string{"systemctl", "enable", "--now", pageUnit}, true, 60*time.Second); r.RC != 0 {
		log(" " + pal.warn("⚠") + " page de suivi non activée : " + shortErr(r))
		return false
	}
	addr := net.JoinHostPort(ip.String(), pagePort(env))
	for range 20 { // systemd rend la main avant que la page écoute (certificat à créer)
		if env.Dial(addr) == nil {
			log(" " + pal.ok("✓") + " page de suivi activée, à ouvrir : " + pal.strong("https://"+addr+"/"))
			log("   " + pal.dim("à la première visite, le navigateur avertit : le certificat est propre à cette page"))
			return true
		}
		env.Pause(300 * time.Millisecond)
	}
	log(" " + pal.warn("⚠") + " page de suivi activée, mais elle ne répond pas. Pour voir pourquoi :")
	log("     " + pal.strong("sudo journalctl -u dockbump-page -n 20 --no-pager"))
	return true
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

// timerState : où en est le passage automatique. observes : il ne fait qu'observer ; follow : et init peut changer cela.
type timerState struct{ on, auto, observes, follow bool }

// timerOn dit si le minuteur tourne, et tournera encore après un redémarrage.
func timerOn(run dockerx.Runner) bool {
	return timerActive(run) && run.Run([]string{"systemctl", "is-enabled", timerUnit}, false, 30*time.Second).RC == 0
}

// timerStep propose, en une question, le passage de chaque heure. Sans réponse, rien n'est changé.
func timerStep(env *Env, pal palette, pr *prompter, run dockerx.Runner, t timerState, log func(string)) bool {
	if _, there := exists(filepath.Join(env.UnitDir, timerUnit)); !there || (t.on && !t.follow) {
		return false
	}
	what, question := "Toutes les heures, dockbump cherche les nouvelles versions et vous prévient. Il n'installe rien.", "L'activer ? [O/n] "
	switch {
	case t.on:
		what, question = "Il tourne déjà, mais observe seulement : ni message, ni installation.", "Lui faire suivre vos choix ? [O/n] "
	case t.observes && !t.follow:
		what = "Toutes les heures, dockbump cherche les nouvelles versions, sans message ni installation."
	case t.auto:
		what = "Toutes les heures, dockbump cherche les nouvelles versions, vous prévient, et installe celles des piles en auto après leur délai."
	}
	log("")
	log(pal.title("Passage automatique", ""))
	log(pal.bar(""))
	pal.para("", what, nil, log)
	log(pal.end(""))
	for {
		a, err := pr.ask(question)
		if err != nil {
			return false
		}
		switch strings.ToLower(a) {
		case "", "o", "oui", "y", "yes":
			if t.follow {
				if err := setSchedule(env, run, passRun); err != nil {
					log(" " + pal.warn("⚠") + " passage automatique non réglé : " + textutil.CleanText(err.Error(), 200))
					return false
				}
			}
			if r := run.Run([]string{"systemctl", "enable", "--now", timerUnit}, true, 60*time.Second); r.RC != 0 {
				log(" " + pal.warn("⚠") + " passage automatique non activé : " + shortErr(r))
				return false
			}
			log(" " + pal.ok("✓") + " passage automatique activé")
			return true
		case "n", "non", "no":
			log(" " + pal.dim("passage automatique : plus tard, en relançant sudo dockbump init"))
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
