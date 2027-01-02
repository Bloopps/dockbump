package updater

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// pluginsLabel : préfixe des lignes de journal de la veille des plugins Traefik.
const pluginsLabel = "Plugins Traefik"

// PluginInfo : un plugin Traefik déclaré, tel que la veille l'a vu pendant cette vérification (lu pour la page, jamais pour décider).
type PluginInfo struct {
	Name    string // nom dans la configuration
	Module  string // moduleName
	Version string // version déclarée, telle qu'écrite
	Repo    string // dépôt GitHub du module ("" : hors GitHub)
	Latest  string // étiquette de la release stable la plus haute, plus récente que la déclarée ("" : aucune)
	URL     string // lien de cette release
	// UpToDate : version déclarée lisible, releases du dépôt lues, aucune plus récente. Faux quand on ne sait pas : un
	// plugin qu'on n'a pas pu comparer (aucune release lisible) n'est pas « à jour ».
	UpToDate bool
	Unread   bool   // releases jamais lues : leur tour n'est pas encore venu (limite de GitHub, quota.go). Ce n'est pas un échec.
	Vulns    []Vuln // failles qui touchent la version déclarée
	// Check : verdict des contrôles avant mise à jour automatique pour Latest (nil : rien à évaluer).
	Check *PluginCheck
	// Watch : surveillance de 7 jours de la version déclarée, installée par l'outil (nil : aucune en cours).
	Watch *PluginWatch
}

// PluginWatch : ce que la surveillance d'une version installée par l'outil a vu pendant cette vérification.
type PluginWatch struct {
	From, To  string       // version d'avant, version installée
	At, Until int64        // installation, fin de la surveillance
	Issues    []WatchIssue // issues qui auraient bloqué l'installation, signalées
	Undecided string       // surveillance impossible à conclure pendant cette vérification (trop d'issues) : pourquoi
	List      string       // trop d'issues : le lien de leur liste
	Unread    bool         // issues illisibles pendant cette vérification : nouvel essai au prochain
}

// WatchIssue : une issue qui bloque une version, ou que la surveillance signale. Title est nettoyé et borné ; URL est
// construite par l'outil. After : bug corrigé après cette version ("" : issue ouverte).
type WatchIssue struct {
	N                      int
	Why, Title, URL, After string
}

// pluginWatch compare les plugins de la configuration statique de Traefik aux releases GitHub de leur module, et
// évalue pour chaque version plus récente les contrôles avant mise à jour automatique (pluginCheck). Les plugins en
// auto dont les contrôles passent sont relevés (pluginJobs) ; l'installation se fait après les images (installPlugins).
// Le délai des images n'est jamais modifié.
func (u *Updater) pluginWatch(evals []*Eval) {
	u.plugins = map[string][]PluginInfo{}
	u.catalog = nil
	u.pluginJobs = nil
	u.issuesFrom = nil
	for _, e := range evals {
		svc := e.Svc
		if svc.TraefikConfig == "" || !isActive(e) {
			continue
		}
		plugins, err := traefik.ReadPlugins(svc.TraefikConfig)
		if err != nil {
			u.alert(quietPlugins(svc), []string{"traefik-config:" + svc.Name}, "Plugins Traefik illisibles : "+textutil.CleanText(svc.Name, 64),
				fmt.Sprintf("Fichier %s : %s.\nAucun plugin n'est vérifié pour ce service.",
					textutil.CleanText(svc.TraefikConfig, 200), textutil.CleanText(err.Error(), 200)),
				"warn", pluginsLabel, "plugins")
			u.add(secCheck, Fact{Mark: MarkWarn, Who: svc.Name, Text: "la liste des plugins Traefik est illisible (" + textutil.CleanText(err.Error(), 160) + "). Aucun n'est vérifié"})
			continue
		}
		for _, p := range plugins {
			if info := u.pluginAlert(e, plugins, p); info != nil {
				u.plugins[svc.Name] = append(u.plugins[svc.Name], *info)
			}
		}
	}
}

// pluginAlert signale une version de plugin plus récente sur GitHub, au plus une fois par (service, plugin,
// version en cours, dernière version). Une version absente ou illisible donne une alerte « impossible de comparer ».
// Renvoie ce que la veille sait du plugin (nil : plugin sans nom), pour la page.
func (u *Updater) pluginAlert(e *Eval, all []traefik.Plugin, p traefik.Plugin) *PluginInfo {
	svc := e.Svc
	name := textutil.CleanText(p.Name, 64)
	if name == "" {
		return nil
	}
	info := &PluginInfo{Name: name, Module: textutil.CleanText(p.ModuleName, 120), Version: textutil.CleanText(p.Version, 40)}
	repo, ok := traefik.GitHubRepo(p.ModuleName)
	if !ok {
		u.log(fmt.Sprintf("  plugins Traefik %s: module %s hors GitHub, non comparé", svc.Name, textutil.CleanText(p.ModuleName, 120)))
		u.add(secCheck, Fact{Mark: MarkInfo, Who: svc.Name, Text: "plugin " + name + " : il n'est pas sur GitHub, ses nouvelles versions ne sont pas vérifiées"})
		return info
	}
	info.Repo = repo
	shown := textutil.CleanText(p.Version, 40)
	cur, ok := textutil.ParseReleaseVersion(p.Version)
	if !ok {
		u.alert(quietPlugins(svc), []string{"traefik-version:" + svc.Name + ":" + name}, "Plugin Traefik non vérifié : "+name,
			fmt.Sprintf("%s : version %s dans %s. Ses nouvelles versions ne peuvent pas être recherchées.",
				name, orDefault(shown, "absente"), textutil.CleanText(svc.TraefikConfig, 200)),
			"info", pluginsLabel, "plugins")
		u.add(secCheck, Fact{Mark: MarkWarn, Who: svc.Name, Text: "plugin " + name + " : version « " + orDefault(shown, "absente") + " » illisible, ses nouvelles versions ne sont pas vérifiées"})
		return info
	}
	// versions en échec atteintes depuis (installées à la main) : plus rien à retenir
	u.state.DropPluginFails(svc.Name, p.Name, func(v string) bool {
		fv, ok := textutil.ParseReleaseVersion(v)
		return ok && fv.Compare(cur) <= 0
	})
	info.Watch = u.watchInstalled(e, p, repo) // avant les contrôles : la période d'issues de la surveillance leur sert aussi
	latestTag := ""
	var latest textutil.Version
	var latestRel textutil.Release
	var newer []textutil.Release // toutes les releases stables entre la version en place et la dernière
	for _, r := range u.releases(repo) {
		if r.Draft || r.Pre {
			continue
		}
		v, ok := textutil.ParseReleaseVersion(r.Tag)
		// v[3] est la stabilité : 0 pour une pré-version, même quand le drapeau GitHub ne la signale pas.
		if !ok || v[3] == 0 || v.Compare(cur) <= 0 {
			continue
		}
		newer = append(newer, r)
		if latestTag == "" || v.Compare(latest) > 0 {
			latestTag, latest, latestRel = r.Tag, v, r
		}
	}
	// Failles de la version déclarée : avis du dépôt du plugin, et identifiants cités par les releases plus récentes
	// (de la plus ancienne à la plus récente : la première qui cite un avis est celle qui le corrige).
	oldestFirst := slices.Clone(newer)
	sort.SliceStable(oldestFirst, func(i, j int) bool {
		a, _ := textutil.ParseReleaseVersion(oldestFirst[i].Tag)
		b, _ := textutil.ParseReleaseVersion(oldestFirst[j].Tag)
		return a.Compare(b) < 0
	})
	info.Vulns = u.vulnsOf([]string{repo}, strings.TrimSpace(p.Version),
		citedIn(oldestFirst, func(tag string) string { return fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, tag) }))
	if latestTag == "" {
		rec := u.state.Releases[repo]
		info.UpToDate = rec != nil && rec.Ok && len(rec.Items) > 0 // un dépôt sans release lisible (404) ne dit rien
		info.Unread = waits(u.quota(), u.state.Releases, repo, kindReleases)
		return info
	}
	link := fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, latestTag)
	info.Latest, info.URL = textutil.CleanText(latestTag, 40), link
	mode := pluginsMode(svc)
	how := "À installer manuellement. Lisez d'abord ses notes : la configuration du plugin peut changer."
	todo := " · disponible, à installer à la main"
	if mode == "auto" {
		how = "Installation automatique si tous les contrôles réussissent, au plus tôt 3 jours après la publication."
		todo = " · sera installé automatiquement si les contrôles réussissent"
	}
	text := fmt.Sprintf("%s : %s → %s.\n%s", textutil.CleanText(p.ModuleName, 120), orDefault(shown, "?"), textutil.CleanText(latestTag, 40), how)
	// Un correctif de sécurité peut être annoncé dans une release intermédiaire (oidc-auth : GHSA dans v0.25.0,
	// rien dans v0.25.1) : on cite les motifs forts de toutes les releases sautées, pas seulement de la dernière.
	var cited []string
	for _, r := range newer {
		for _, h := range r.Hits {
			if h.W {
				continue
			}
			t := external(h.T, 60)
			if !slices.Contains(cited, t) {
				cited = append(cited, t)
			}
		}
	}
	if len(cited) > 5 {
		cited = cited[:5]
	}
	if len(cited) > 0 {
		text += "\nSécurité mentionnée dans les notes depuis " + orDefault(shown, "?") + " : " + strings.Join(cited, ", ") + "."
	}
	text += "\nLien : " + link
	title := "Nouvelle version d'un plugin Traefik : " + name
	if svc.Name != name {
		title += " (" + svc.Name + ")"
	}
	u.alert(quietPlugins(svc), []string{"traefik-plugin:" + svc.Name + ":" + name + ":" + p.Version + ":" + latestTag}, title, text, "warn", pluginsLabel, "plugins")
	info.Check = u.pluginCheck(e, all, p, repo, cur, newer, latestRel, info.Vulns)
	f := Fact{Mark: MarkPlugin, Who: svc.Name, Text: "plugin " + name + " " + orDefault(shown, "?") + " → " + textutil.CleanText(latestTag, 40) + todo}
	if len(cited) > 0 {
		f.More = []string{"sécurité mentionnée : " + strings.Join(cited, ", ")}
	}
	if c := info.Check; c != nil {
		if c.State == CheckReady && mode == "auto" {
			u.pluginJobs = append(u.pluginJobs, pluginJob{e: e, plugin: p, target: latestTag, repo: repo})
		}
		f.More = append(f.More, c.line(u.now()))
		if c.Detail != "" {
			f.More = append(f.More, external(c.Detail, 120))
		}
		if c.URL != "" {
			f.More = append(f.More, c.URL)
		}
		if c.issue != 0 {
			f.More = append(f.More, ignoreCmd(repo, c.issue))
		}
		if c.alert {
			btitle := "Plugin Traefik bloqué : " + name
			if svc.Name != name {
				btitle += " (" + svc.Name + ")"
			}
			btext := fmt.Sprintf("%s %s → %s : %s.", textutil.CleanText(p.ModuleName, 120), orDefault(shown, "?"), textutil.CleanText(latestTag, 40), c.Why)
			if c.Detail != "" {
				btext += "\n« " + external(c.Detail, 120) + " »"
			}
			if c.URL != "" {
				btext += "\nLien : " + c.URL
			}
			if c.issue != 0 {
				btext += "\nPour l'ignorer : `" + ignoreCmd(repo, c.issue) + "`"
			}
			u.alert(quietPlugins(svc), []string{"traefik-plugin-bloque:" + svc.Name + ":" + name + ":" + latestTag + ":" + c.key}, btitle, btext, "warn", pluginsLabel, "plugins")
		}
	}
	f.More = append(f.More, link)
	u.add(secRead, f)
	return info
}
