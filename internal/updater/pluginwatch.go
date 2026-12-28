package updater

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// pluginWatchPeriod : surveillance des issues après une installation faite par l'outil (spec plugins auto, §6).
const pluginWatchPeriod = 7 * 86400

// lastPluginEvent : la dernière opération de l'outil sur un plugin d'un service Traefik (nil : rien dans le journal).
func (u *Updater) lastPluginEvent(service, plugin string) *state.PluginEvent {
	name := textutil.CleanText(plugin, 64)
	for i := len(u.state.PluginJournal) - 1; i >= 0; i-- {
		if ev := &u.state.PluginJournal[i]; ev.Name == service && ev.Plugin == name {
			return ev
		}
	}
	return nil
}

// watchInstalled : pendant 7 jours après une installation faite par l'outil (version déclarée inchangée depuis), les
// issues créées depuis la publication de la version installée suivent les règles d'avant l'installation. Chaque issue
// qui aurait bloqué est signalée une fois, avec la commande pour revenir et celle pour l'ignorer. Rien n'est défait
// automatiquement. Renvoie ce qu'elle a vu, pour la page (nil : aucune surveillance).
func (u *Updater) watchInstalled(e *Eval, p traefik.Plugin, repo string) *PluginWatch {
	svc := e.Svc
	ev := u.lastPluginEvent(svc.Name, p.Name)
	if ev == nil || ev.Type != state.JournalDone || ev.To != textutil.CleanText(p.Version, 40) || u.now()-ev.At > pluginWatchPeriod {
		return nil
	}
	w := &PluginWatch{From: ev.From, To: ev.To, At: ev.At, Until: ev.At + pluginWatchPeriod}
	name := textutil.CleanText(p.Name, 64)
	since, pub := ev.At, ev.At // date de publication inconnue : depuis l'installation
	for _, r := range u.releases(repo) {
		if r.Tag == strings.TrimSpace(p.Version) && r.Pub > 0 {
			since, pub = r.Pub, r.Pub
		}
	}
	if u.issuesFrom == nil {
		u.issuesFrom = map[string]int64{}
	}
	if w, ok := u.issuesFrom[repo]; !ok || since < w {
		u.issuesFrom[repo] = since
	}
	back := revertPluginCmd(svc.Name, p.Name)
	head := fmt.Sprintf("plugin %s %s installé le %s, surveillé jusqu'au %s", name, ev.To, dayMonth(ev.At), dayMonth(ev.At+pluginWatchPeriod))
	issues, ok, more := u.pluginIssues(repo, u.issuesPeriod(repo, since))
	switch {
	case !ok: // passager (limite de débit de GitHub)
		w.Unread = true
		u.add(secRead, Fact{Mark: MarkInfo, Who: svc.Name, Text: head + ". Problèmes signalés illisibles, nouvel essai à la prochaine vérification"})
		return w
	case more:
		w.Undecided = fmt.Sprintf("plus de %d problèmes signalés : à vérifier à la main", maxIssuesPage)
		w.List = page.IssuesURL(repo)
		u.add(secRead, Fact{Mark: MarkWarn, Who: svc.Name, Text: head + ", " + w.Undecided, More: []string{back}})
		return w
	}
	var found []string
	w.Issues = u.blockingIssues(repo, issues, since, pub, ev.To)
	for _, wi := range w.Issues {
		found = append(found, wi.Why)
		title := "Plugin Traefik à surveiller : " + wi.Why + " (" + name
		if svc.Name != name {
			title += ", " + svc.Name
		}
		title += ")"
		lines := []string{fmt.Sprintf("%s %s, installé par dockbump le %s : %s depuis.", name, ev.To, dayMonth(ev.At), wi.Why),
			"« " + wi.Title + " »"}
		if wi.URL != "" {
			lines = append(lines, "Lien : "+wi.URL)
		}
		lines = append(lines, "Pour revenir à "+ev.From+" : `"+back+"`", "Pour l'ignorer : `"+ignoreCmd(repo, wi.N)+"`")
		u.alert(false, []string{"traefik-plugin-surveillance:" + svc.Name + ":" + p.Name + ":" + ev.To + ":" + strconv.Itoa(wi.N)}, title,
			strings.Join(lines, "\n"), "warn", pluginsLabel, "plugins")
	}
	f := Fact{Mark: MarkInfo, Who: svc.Name, Text: head}
	if len(found) > 0 {
		f.Mark, f.Text, f.More = MarkWarn, head+" : "+strings.Join(found, ", "), []string{back}
	}
	u.add(secRead, f)
	return w
}

// revertPluginCmd : la commande qui remet la version d'avant la dernière installation du plugin par l'outil.
func revertPluginCmd(service, plugin string) string {
	return "sudo dockbump revert " + shownArg(service) + " --plugin " + shownArg(plugin)
}

// ignoreCmd : la commande qui écarte une issue.
func ignoreCmd(repo string, n int) string {
	return "sudo dockbump ignore-issue " + shownArg(state.IssueKey(repo, n))
}
