package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// freeCommands : utilisables sans les droits de l'outil. Les autres lisent son état (dossier en 700) ou écrivent sa configuration.
var freeCommands = map[string]bool{"init": true, "page": true, "update": true, "version": true}

// needsRoot : la commande à relancer avec sudo quand l'état de l'outil n'est pas accessible à ce compte ("" : rien à redire).
func needsRoot(env *Env, g globals, cmd string, sub subArgs) string {
	if env.Euid() == 0 || freeCommands[cmd] {
		return ""
	}
	dir := toolPaths(env, g).StateDir
	if _, there := exists(dir); cmd != "uninstall" && (!there || syscall.Access(dir, 7) == nil) { // 7 : lecture, écriture, entrée
		return ""
	}
	argv := []string{"sudo dockbump"}
	if g.dryRun {
		argv = append(argv, "--dry-run")
	}
	argv = append(argv, cmd)
	for _, n := range sub.names {
		argv = append(argv, textutil.CleanText(n, 64))
	}
	if sub.flags["--keep-data"] { // sans elle, la commande à recopier supprimerait les réglages
		argv = append(argv, "--keep-data")
	}
	if sub.flags["--yes"] {
		argv = append(argv, "--yes")
	}
	return strings.Join(argv, " ")
}

// brokenConfig : un passage automatique qui échoue avant d'avoir commencé (fichier absent, invalide, d'une ancienne version) ne
// dirait rien à personne : il s'arrêterait à chaque heure, en silence. Une notification part, une seule par message ; le
// fichier config-error du dossier d'état retient lequel. Il est écrit AVANT l'envoi : sans lui, rien ne part (sinon ce
// serait un message par heure).
func brokenConfig(env *Env, g globals, cmd string, ce *config.Error, log func(string)) {
	if g.dryRun || !scheduled(env, cmd) {
		return
	}
	p := toolPaths(env, g)
	mark := errorMark(p)
	msg := textutil.CleanText(ce.Msg, 600)
	if b, err := os.ReadFile(mark); err == nil && string(b) == msg {
		return
	}
	url, format := p.Webhook, webhookFormat(p)
	if _, there := exists(url); !there {
		b, err := os.ReadFile(p.OldWebhook)
		if err != nil {
			return
		}
		url, format = p.OldWebhook, notify.DetectFormat(string(b), env.Probe)
	}
	if err := writeFileAtomic(mark, []byte(msg), 0o600); err != nil {
		return
	}
	n := notify.New(url, format, log, false)
	if !n.Send("dockbump : vérifications arrêtées", msg+"\nAucune version n'est vérifiée ni installée tant que le problème n'est pas corrigé.", "error") {
		_ = os.Remove(mark) // pas parti : le prochain passage réessaie
	}
}

// configOK oublie l'erreur annoncée : si elle revient, elle sera annoncée de nouveau.
func configOK(env *Env, p paths.Paths, cmd string) {
	if scheduled(env, cmd) {
		if err := os.Remove(errorMark(p)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return // sans conséquence : au pire, une même erreur ne serait pas annoncée deux fois
		}
	}
}

func errorMark(p paths.Paths) string { return filepath.Join(p.StateDir, "config-error") }

// scheduled : lancé par systemd (qui donne INVOCATION_ID), pas à la main.
func scheduled(env *Env, cmd string) bool {
	return (cmd == passCheck || cmd == passRun) && env.Getenv("INVOCATION_ID") != ""
}
