package updater

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// RevertPluginCmd remet la version d'avant la dernière installation automatique d'un plugin Traefik, par le même
// mécanisme que l'installation (copie, modification de la seule version, redémarrage, vérification, configuration
// remise si Traefik ne fonctionne plus comme avant). La version quittée est marquée en échec : jamais réinstallée
// automatiquement. ask pose la question de confirmation (nil : --yes).
func (u *Updater) RevertPluginCmd(service, plugin string, ask func(question string) bool) (int, error) {
	var svc *config.Service
	for _, s := range u.cfg.Services {
		if s.Name == service {
			svc = s
		}
	}
	shown := textutil.CleanText(plugin, 64)
	switch {
	case svc == nil:
		return 0, u.unknown(service)
	case svc.TraefikConfig == "":
		return 0, errf("%s : fichier de configuration de Traefik introuvable", svc.Name)
	case u.held(svc):
		return 0, errf("%s est en pause.\nPour la reprendre :\n  sudo dockbump unhold %s", svc.Name, svc.Name)
	}
	plugins, err := traefik.ReadPlugins(svc.TraefikConfig)
	if err != nil {
		return 0, errf("%s : fichier de configuration de Traefik illisible (%s)", svc.Name, textutil.CleanText(err.Error(), 200))
	}
	i := slices.IndexFunc(plugins, func(p traefik.Plugin) bool { return p.Name == plugin })
	if i < 0 {
		return 0, errf("%s : le plugin %s n'est pas déclaré dans %s", svc.Name, shown, textutil.CleanText(svc.TraefikConfig, 200))
	}
	p := plugins[i]
	done, why := u.pluginToRevert(svc, p)
	if why != "" {
		return 0, errf("%s : plugin %s : %s", svc.Name, shown, why)
	}
	for _, q := range plugins { // Traefik retélécharge tous les plugins au démarrage
		if q.Name == p.Name {
			q.Version = done.From
		}
		if c := u.catalogCheck(q); c != nil {
			return 0, errf("%s : %s. Rien n'a été modifié.", svc.Name, c.Why)
		}
	}
	move := fmt.Sprintf("plugin %s %s → %s", shown, done.To, done.From)
	u.log(svc.Name + " : " + move)
	if u.run.DryRun() {
		u.log("Simulation : rien n'a été modifié.")
		return 0, nil
	}
	if ask != nil && !ask("Revenir à "+shown+" "+done.From+" ?") {
		u.log("Rien n'a été modifié.")
		return 1, nil
	}
	e := &Eval{Svc: svc}
	before, err := u.traefikState(e)
	if err != nil {
		return 0, errf("%s : l'API de Traefik ne répond pas (%v). Rien n'a été modifié.", svc.Name, err)
	}
	if why := u.pluginMountProblem(e, svc.TraefikConfig); why != "" {
		return 0, errf("%s : %s. Rien n'a été modifié.", svc.Name, why)
	}
	edit, err := u.setPluginVersion(svc.Name, svc.TraefikConfig, p.Name, done.From)
	if err != nil {
		return 0, errf("%s : %s. Rien n'a été modifié.", svc.Name, textutil.CleanText(err.Error(), 300))
	}
	now := u.now()
	// la version quittée n'est plus proposée : dès le fichier changé, le retour est voulu
	u.state.AddPluginFail(state.PluginFail{At: now, Name: svc.Name, Plugin: p.Name, Version: done.To})
	ok, reason, verified := u.restartAndVerify(e, before, p.Name)
	code := 0
	if ok {
		u.state.AddPluginEvent(state.PluginEvent{At: now, Backup: edit.Backup, From: done.To, Hash: edit.Hash, Name: svc.Name,
			Plugin: shown, Repo: done.Repo, Text: textutil.CleanText("vérifié : "+verified, 300), To: done.From, Type: state.JournalBack}, now)
		u.log(fmt.Sprintf("✓ %s : retour à %s %s réussi, vérifié (%s)", svc.Name, shown, done.From, verified))
		u.report.Add("retour", svc.Name+" : plugin "+shown+" retour à "+done.From,
			"Vérifié : "+verified+".\nLa version "+done.To+" ne sera plus installée automatiquement.", "ok")
	} else {
		code = 1
		restored, back := u.pluginRollback(e, edit, before)
		u.state.AddPluginEvent(state.PluginEvent{At: now, Back: textutil.CleanText(back, 300), Backup: edit.Backup, Failed: true, From: done.To, Hash: edit.Hash, Name: svc.Name,
			Plugin: shown, Repo: done.Repo, Restored: restored, Text: textutil.CleanText(reason, 300), To: done.From, Type: state.JournalBack}, now)
		title := "Retour impossible : plugin " + shown + " (" + svc.Name + ")"
		lines := []string{fmt.Sprintf("Traefik ne fonctionne pas comme avant avec %s %s : %s.", shown, done.From, reason)}
		if restored {
			lines = append(lines, "Version "+done.To+" rétablie, Traefik vérifié ("+back+").")
		} else {
			title = "Urgent : " + title
			lines = append(lines, "La version "+done.To+" n'a pas pu être rétablie : "+back+". Pour la rétablir :",
				"`sudo cp "+shownArg(edit.Backup)+" "+shownArg(svc.TraefikConfig)+"`",
				"`sudo "+shownCmd(with(base(svc), "restart", svc.Service))+"`")
		}
		u.log("✗ " + svc.Name + " : " + strings.ReplaceAll(strings.Join(lines, "\n"), "`", ""))
		u.report.Add("echec", title, strings.Join(lines, "\n"), "error")
	}
	u.flush()
	if err := u.saveState(); err != nil {
		return 0, err
	}
	return code, nil
}

// pluginToRevert : la dernière installation réussie du plugin par l'outil, si on peut encore la défaire (sinon la
// raison du refus). La version déclarée doit être celle que l'outil a installée.
func (u *Updater) pluginToRevert(svc *config.Service, p traefik.Plugin) (*state.PluginEvent, string) {
	name := textutil.CleanText(p.Name, 64)
	var done *state.PluginEvent
	var after []state.PluginEvent
	for _, ev := range u.state.PluginJournal {
		if ev.Name != svc.Name || ev.Plugin != name {
			continue
		}
		if ev.Type == state.JournalDone {
			d := ev
			done, after = &d, nil
		} else if done != nil {
			after = append(after, ev)
		}
	}
	if done == nil {
		return nil, "aucune installation par dockbump dans les 30 derniers jours"
	}
	for _, ev := range after {
		if ev.Type == state.JournalBack && !ev.Failed {
			return nil, fmt.Sprintf("déjà revenu à %s le %s", ev.To, dayMonth(ev.At))
		}
	}
	if cur := textutil.CleanText(p.Version, 40); cur != done.To {
		return nil, fmt.Sprintf("la version déclarée (%s) n'est plus celle installée par dockbump le %s (%s). Changez-la à la main",
			cur, dayMonth(done.At), done.To)
	}
	if !traefik.VersionRE.MatchString(done.From) {
		return nil, "version précédente illisible (" + done.From + "). Changez-la à la main"
	}
	return done, ""
}

var issueRefRE = regexp.MustCompile(`^([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#([1-9][0-9]{0,8})$`)

// IgnoreIssue écarte (on) ou remet (off) une issue d'un dépôt de plugin Traefik : écartée, elle ne bloque plus une
// installation automatique et la surveillance ne la signale plus, pour toutes les versions.
func (u *Updater) IgnoreIssue(ref string, on bool) (int, error) {
	m := issueRefRE.FindStringSubmatch(strings.TrimSpace(ref))
	if m == nil {
		return 0, errf("Issue non valide : %s\nExemple : sudo dockbump ignore-issue proprietaire/depot#444", textutil.CleanText(ref, 80))
	}
	repo := m[1]
	n, _ := strconv.Atoi(m[2])
	if on && !u.pluginRepo(repo) {
		return 0, errf("Aucun plugin Traefik suivi ne vient du dépôt %s.", repo)
	}
	key := state.IssueKey(repo, n)
	changed := u.state.IgnoreIssue(repo, n, on)
	if err := u.saveState(); err != nil {
		return 0, err
	}
	switch {
	case on && changed:
		u.log("✓ " + key + " est ignorée : elle ne bloque plus aucune version de ce plugin.")
	case on:
		u.log(key + " est déjà ignorée.")
	case changed:
		u.log("✓ " + key + " est de nouveau prise en compte.")
	default:
		u.log(key + " n'est pas ignorée.")
	}
	if len(u.state.IgnoredIssues) > 0 {
		u.log("Issues ignorées : " + strings.Join(u.state.IgnoredIssues, ", "))
	}
	return 0, nil
}

// pluginRepo dit si un plugin déclaré dans une configuration Traefik suivie vient de ce dépôt GitHub.
func (u *Updater) pluginRepo(repo string) bool {
	for _, s := range u.cfg.Services {
		if s.TraefikConfig == "" {
			continue
		}
		plugins, err := traefik.ReadPlugins(s.TraefikConfig)
		if err != nil {
			continue
		}
		for _, p := range plugins {
			if r, ok := traefik.GitHubRepo(p.ModuleName); ok && strings.EqualFold(r, repo) {
				return true
			}
		}
	}
	return false
}
