package updater

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// Installation automatique d'un plugin Traefik (spec plugins auto, §5) : état « avant » lu par l'API, copie et
// modification de la seule valeur `version` (pluginfile.go), redémarrage de Traefik, vérification comparée à l'état
// « avant ». En cas d'échec : configuration d'avant remise, Traefik redémarré et vérifié de nouveau ; la version visée
// n'est jamais réessayée automatiquement. Un seul plugin par passage, jamais en simulation.

// pluginJob : un plugin dont tous les contrôles passent, plugins en auto (relevé par pluginWatch).
type pluginJob struct {
	e      *Eval
	plugin traefik.Plugin // tel que déclaré dans la configuration
	target string         // étiquette de la release visée
	repo   string
}

// installPlugins installe au plus un plugin par passage : le premier prêt, dans l'ordre des services puis du fichier.
// Faux : l'installation a échoué (code de sortie du passage, comme une mise à jour d'image).
func (u *Updater) installPlugins() bool {
	for _, j := range u.pluginJobs {
		if why := u.pluginPostponed(j); why != "" {
			u.log(fmt.Sprintf("%s : plugin %s prêt, installation reportée (%s)", j.e.Svc.Name, textutil.CleanText(j.plugin.Name, 64), why))
			continue
		}
		return u.installPlugin(j)
	}
	return true
}

// pluginPostponed : raison de remettre l'installation à un prochain passage ("" : rien ne s'y oppose).
func (u *Updater) pluginPostponed(j pluginJob) string {
	e := j.e
	switch {
	case e.Applied:
		return "l'image de Traefik a été mise à jour pendant cette vérification"
	case e.Status == "pending" && e.Eligible && !e.FailedBefore && e.Svc.Mode == "auto": // celle qu'apply aurait prise
		return "une mise à jour de l'image de Traefik est prête : elle passe d'abord"
	case !textutil.InWindow(e.Svc.Window, u.minutes()):
		return "hors de la fenêtre horaire"
	}
	return ""
}

// installPlugin installe un plugin, vérifie Traefik, et revient à la version d'avant si la vérification échoue. Faux :
// installation en échec (refus avant toute modification et nouvel essai remis : vrai, rien n'a été tenté).
func (u *Updater) installPlugin(j pluginJob) bool {
	e, svc := j.e, j.e.Svc
	name := textutil.CleanText(j.plugin.Name, 64)
	from, to := textutil.CleanText(j.plugin.Version, 40), textutil.CleanText(j.target, 40)
	move := fmt.Sprintf("plugin %s %s → %s", name, from, to)
	if u.run.DryRun() {
		u.log(fmt.Sprintf("%s : simulation, %s non installé", svc.Name, move))
		return true
	}
	u.log(fmt.Sprintf("%s : installation du %s", svc.Name, move))
	before, err := u.traefikState(e)
	if err != nil {
		u.log(fmt.Sprintf("%s : %s non installé : l'API de Traefik ne répond pas (%v). Nouvel essai à la prochaine vérification", svc.Name, move, err))
		return true
	}
	if why := u.pluginMountProblem(e, svc.TraefikConfig); why != "" {
		u.pluginRefused(j, whyMount, why)
		return true
	}
	edit, err := u.setPluginVersion(svc.Name, svc.TraefikConfig, j.plugin.Name, j.target)
	if err != nil {
		u.pluginRefused(j, whyFile, "modification de "+textutil.CleanText(svc.TraefikConfig, 200)+" impossible : "+textutil.CleanText(err.Error(), 300))
		return true
	}
	u.log(fmt.Sprintf("  %s : copie de l'ancienne configuration : %s (sha256 %s)", svc.Name, edit.Backup, edit.Hash[:12]))
	ok, reason, verified := u.restartAndVerify(e, before, j.plugin.Name)
	now := u.now()
	if ok {
		u.state.AddPluginEvent(state.PluginEvent{At: now, Backup: edit.Backup, From: from, Hash: edit.Hash, Name: svc.Name,
			Plugin: name, Repo: j.repo, Text: textutil.CleanText("vérifié : "+verified, 300), To: to, Type: state.JournalDone}, now)
		u.log(fmt.Sprintf("%s : %s installé, vérifié (%s)", svc.Name, move, verified))
		u.report.Add("maj", svc.Name+" : "+move, "Vérifié : "+verified+".\nCopie de l'ancienne configuration : "+edit.Backup, "ok")
		u.done(MarkOK, svc.Name, move, []string{"vérifié : " + verified, "copie de l'ancienne configuration : " + edit.Backup})
		u.pluginInstalled(svc.Name, j.plugin.Name, j.target)
		return true
	}
	u.log(fmt.Sprintf("%s : %s : échec de la vérification (%s), retour à %s", svc.Name, move, reason, from))
	restored, back := u.pluginRollback(e, edit, before)
	u.state.AddPluginFail(state.PluginFail{At: now, Name: svc.Name, Plugin: j.plugin.Name, Version: j.target})
	u.state.AddPluginEvent(state.PluginEvent{At: now, Back: textutil.CleanText(back, 300), Backup: edit.Backup, From: from, Hash: edit.Hash, Name: svc.Name,
		Plugin: name, Repo: j.repo, Restored: restored, Text: textutil.CleanText(reason, 300), To: to, Type: state.JournalFailed}, now)
	u.pluginBlocked(svc.Name, j.plugin.Name, failedCheck(to, now))
	lines := []string{fmt.Sprintf("Traefik ne fonctionne pas comme avant avec %s %s : %s.", name, to, reason)}
	title := "Plugin Traefik : " + name
	if svc.Name != name {
		title += " (" + svc.Name + ")"
	}
	// Discord montre 5 lignes par alerte : les commandes du retour à la main, chacune sur sa ligne, passent avant le reste.
	text := move + " : échec, "
	if restored {
		lines = append(lines, "Version "+from+" rétablie, Traefik vérifié ("+back+").",
			"La version "+to+" ne sera plus installée automatiquement. Copie de l'ancienne configuration : "+edit.Backup+".")
		text += "version précédente rétablie"
	} else {
		title = "Urgent : " + title
		lines = append(lines, "Retour impossible : "+back+". Pour rétablir la version précédente :",
			"`sudo cp "+shownArg(edit.Backup)+" "+shownArg(svc.TraefikConfig)+"`",
			"`sudo "+shownCmd(with(base(svc), "restart", svc.Service))+"`",
			"La version "+to+" ne sera plus installée automatiquement.")
		text += "retour impossible, intervention manuelle nécessaire"
	}
	u.log(svc.Name + " : " + strings.Join(lines, " "))
	u.report.Add("echec", title, strings.Join(lines, "\n"), "error")
	u.done(MarkFail, svc.Name, text, lines)
	return false
}

// pluginRefused : installation refusée avant toute modification (rien n'a bougé), signalée une fois par raison.
func (u *Updater) pluginRefused(j pluginJob, key, why string) {
	svc := j.e.Svc
	name := textutil.CleanText(j.plugin.Name, 64)
	u.log(fmt.Sprintf("%s : plugin %s non installé, rien n'a été modifié : %s", svc.Name, name, why))
	title := "Plugin Traefik non installé : " + name
	if svc.Name != name {
		title += " (" + svc.Name + ")"
	}
	u.alert(false, []string{"traefik-plugin-refus:" + svc.Name + ":" + j.plugin.Name + ":" + j.target + ":" + key}, title,
		fmt.Sprintf("%s → %s : rien n'a été modifié.\nRaison : %s.", textutil.CleanText(j.plugin.Version, 40), textutil.CleanText(j.target, 40), why),
		"warn", pluginsLabel, "plugins")
	u.add(secCheck, Fact{Mark: MarkWarn, Who: svc.Name, Text: "plugin " + name + " non installé : " + why})
	u.pluginBlocked(svc.Name, j.plugin.Name, &PluginCheck{State: CheckBlocked, Why: why, key: key})
}

// pluginBlocked : le plugin n'a pas été installé pendant cette vérification ; la page ne le dit plus prêt.
func (u *Updater) pluginBlocked(service, plugin string, c *PluginCheck) {
	for i := range u.plugins[service] {
		if info := &u.plugins[service][i]; info.Name == textutil.CleanText(plugin, 64) {
			info.Check = c
		}
	}
}

// pluginInstalled met à jour ce que la page montre du plugin après une installation réussie.
func (u *Updater) pluginInstalled(service, plugin, version string) {
	for i := range u.plugins[service] {
		info := &u.plugins[service][i]
		if info.Name == textutil.CleanText(plugin, 64) {
			info.Version, info.Latest, info.URL, info.UpToDate = textutil.CleanText(version, 40), "", "", true
			info.Vulns, info.Check = nil, nil
		}
	}
}

// pluginRollback remet la configuration d'avant, redémarre Traefik et le vérifie contre l'état « avant ». Renvoie si
// le retour est fait et vérifié, et ce qui a été vérifié (ou pourquoi le retour a échoué).
func (u *Updater) pluginRollback(e *Eval, edit *pluginEdit, before *traefikSnapshot) (bool, string) {
	if err := u.restoreStatic(edit); err != nil {
		return false, "remise de la configuration d'avant impossible : " + textutil.CleanText(err.Error(), 300)
	}
	ok, reason, verified := u.restartAndVerify(e, before, "")
	if !ok {
		return false, "configuration d'avant remise, mais Traefik ne revient pas comme avant : " + reason
	}
	return true, verified
}

// pluginMountProblem : Traefik doit lire la configuration statique à travers un dossier monté. Un fichier monté seul
// garderait l'ancien contenu après le renommage de l'écriture atomique, sans aucune erreur. "" : rien à redire.
func (u *Updater) pluginMountProblem(e *Eval, path string) string {
	cid, err := u.containerID(e.Svc)
	if err != nil || cid == "" {
		return "conteneur de Traefik introuvable"
	}
	r := u.sh("docker", "inspect", "--format", "{{json .Mounts}}", cid)
	var mounts []struct{ Source string }
	if r.RC != 0 || json.Unmarshal([]byte(r.Out), &mounts) != nil {
		return "montages du conteneur de Traefik illisibles"
	}
	file := filepath.Clean(path)
	inDir := false
	for _, m := range mounts {
		src := filepath.Clean(m.Source)
		if src == file {
			return "fichier monté seul dans le conteneur (pas son dossier) : Traefik ne verrait pas le changement ; monter le dossier"
		}
		if src == "/" || strings.HasPrefix(file, src+"/") {
			inDir = true
		}
	}
	if !inDir {
		return "fichier absent des dossiers montés dans le conteneur de Traefik : il ne le lit pas"
	}
	return ""
}

// restartAndVerify redémarre Traefik, puis répète la vérification toutes les VerifySeconds jusqu'à attente_sante ;
// seul l'état à la fin compte. plugin : celui qu'on vient d'installer ("" : retour, seul l'état « avant » compte).
func (u *Updater) restartAndVerify(e *Eval, before *traefikSnapshot, plugin string) (ok bool, reason, verified string) {
	svc := e.Svc
	r := u.mutate(time.Duration(svc.HealthTimeout+120)*time.Second, with(base(svc), "restart", svc.Service)...)
	if r.RC != 0 {
		return false, "docker compose restart a échoué (" + textutil.Truncate(textutil.Strip(r.Err), 200) + ")", ""
	}
	u.sleep(time.Duration(u.cfg.Settings.SettleSeconds) * time.Second)
	every := u.cfg.Settings.VerifySeconds
	tries := 3
	if every > 0 {
		tries = svc.HealthTimeout/every + 1
	}
	for i := 0; ; i++ {
		ok, reason, what := u.traefikLikeBefore(e, before, plugin)
		if ok {
			if i > 0 {
				what += fmt.Sprintf(", après %d s", i*every)
			}
			return true, "", what
		}
		if i >= max(tries, 1)-1 {
			if i > 0 {
				reason += fmt.Sprintf(", après %d s d'attente", i*every)
			}
			return false, reason, ""
		}
		u.sleep(time.Duration(every) * time.Second)
	}
}

// traefikLikeBefore : un essai de vérification. Conteneur en marche, API lisible, chaque routeur et middleware actif
// avant l'est encore, aucune erreur nouvelle, et les middlewares du plugin installé sont actifs. Les textes d'erreur de
// Traefik ne sont jamais repris (ils peuvent citer la configuration).
func (u *Updater) traefikLikeBefore(e *Eval, before *traefikSnapshot, plugin string) (bool, string, string) {
	cid, err := u.containerID(e.Svc)
	if err != nil || cid == "" {
		return false, "conteneur de Traefik introuvable", ""
	}
	r := u.sh("docker", "inspect", "--format", "{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}", cid)
	status, health, _ := strings.Cut(textutil.Strip(r.Out), "|")
	status, health = textutil.CleanText(status, 30), textutil.CleanText(health, 30)
	if r.RC != 0 || status != "running" || (health != "" && health != "healthy") {
		return false, fmt.Sprintf("conteneur de Traefik en état %s (santé : %s)", orDefault(status, "-"), orDefault(health, "-")), ""
	}
	after, err := u.traefikState(e)
	if err != nil {
		return false, "API de Traefik " + err.Error(), ""
	}
	if why := compareTraefik(before, after, plugin); why != "" {
		return false, why, ""
	}
	routers, middlewares := enabledCount(before.Routers), enabledCount(before.Middlewares)
	what := fmt.Sprintf("routeurs actifs : %d, middlewares actifs : %d, comme avant", routers, middlewares)
	if plugin != "" {
		if n := pluginMiddlewares(after, plugin); n > 0 {
			what += fmt.Sprintf(", dont %d du plugin", n)
		}
	}
	return true, "", what
}

// compareTraefik : "" si after vaut before pour ce qui compte, sinon la première différence.
func compareTraefik(before, after *traefikSnapshot, plugin string) string {
	for _, k := range []struct {
		label string
		b, a  []apiItem
	}{{"routeur", before.Routers, after.Routers}, {"middleware", before.Middlewares, after.Middlewares}} {
		now := map[string]apiItem{}
		for _, it := range k.a {
			now[it.Name] = it
		}
		was := map[string]apiItem{}
		for _, it := range k.b {
			was[it.Name] = it
			if it.Status != "enabled" {
				continue
			}
			n, ok := now[it.Name]
			if !ok {
				return fmt.Sprintf("%s %s absent après le redémarrage (actif avant)", k.label, textutil.CleanText(it.Name, 80))
			}
			if n.Status != "enabled" {
				return fmt.Sprintf("%s %s %s (actif avant)", k.label, textutil.CleanText(it.Name, 80), statusText(n.Status))
			}
		}
		for _, it := range k.a {
			for _, er := range it.Error {
				if !slices.Contains(was[it.Name].Error, er) {
					return fmt.Sprintf("%s %s : erreur nouvelle", k.label, textutil.CleanText(it.Name, 80))
				}
			}
		}
	}
	if plugin != "" {
		for _, it := range after.Middlewares {
			if slices.Contains(it.Plugin, plugin) && it.Status != "enabled" {
				return fmt.Sprintf("middleware %s du plugin %s", textutil.CleanText(it.Name, 80), statusText(it.Status))
			}
		}
	}
	return ""
}

func statusText(s string) string {
	switch s {
	case "disabled":
		return "désactivé"
	case "warning":
		return "en avertissement"
	case "":
		return "sans état"
	}
	return "à l'état " + textutil.CleanText(s, 20)
}

func enabledCount(items []apiItem) int {
	n := 0
	for _, it := range items {
		if it.Status == "enabled" {
			n++
		}
	}
	return n
}

func pluginMiddlewares(s *traefikSnapshot, plugin string) int {
	n := 0
	for _, it := range s.Middlewares {
		if slices.Contains(it.Plugin, plugin) {
			n++
		}
	}
	return n
}

// shownCmd : une commande à copier dans un terminal (arguments à risque entre apostrophes).
func shownCmd(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shownArg(a)
	}
	return strings.Join(parts, " ")
}

// shownArg : un argument tel qu'il se tape. « # » n'ouvre un commentaire qu'en début de mot (owner/repo#444 passe tel quel).
func shownArg(a string) string {
	if a != "" && a[0] != '#' && strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-=:@+,#") == "" {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}
