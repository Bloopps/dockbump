package updater

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// Contrôles avant la mise à jour automatique d'un plugin Traefik. Les plugins en
// auto dont tous les contrôles passent sont installés par plugininstall.go.
const (
	// pluginDelay : délai entre la publication de la version visée et son installation, pour laisser aux autres
	// utilisateurs le temps d'ouvrir des issues.
	pluginDelay = 3 * 86400
	// pluginCatalog : téléchargement d'un plugin dans le catalogue de Traefik (`<module>/<version>`), d'où Traefik le
	// tire à chaque démarrage (aucun dossier de plugins persistant).
	pluginCatalog = "https://plugins.traefik.io/public/download/"
	// traefikAPIBase : l'API de Traefik sur l'entrée locale du conteneur (prérequis : entrée « traefik » sur
	// 127.0.0.1:8080, API servie dessus), lue par `docker exec`.
	traefikAPIBase = "http://127.0.0.1:8080/api/"
	// maxIssuesPage : une page d'issues pleine ne permet pas de conclure (il peut en manquer).
	maxIssuesPage = 100
	// maxAPIItems : au-delà, la liste de l'API de Traefik est peut-être coupée (pagination).
	maxAPIItems = 1000
)

// États du verdict (PluginCheck.State).
const (
	CheckReady   = "prete"   // tous les contrôles passent
	CheckWait    = "attente" // le délai court
	CheckBlocked = "bloquee" // un contrôle échoue ou ne peut pas être fait
	CheckManual  = "main"    // jamais automatique (version majeure)
)

// PluginCheck : verdict des contrôles pour la version la plus récente d'un plugin.
type PluginCheck struct {
	State  string
	Ready  int64  // attente, prête : heure (epoch) où le délai est écoulé
	Seen   int64  // attente, prête : publication de la version visée (début du délai, pour la frise de la page)
	Why    string // raison courte (texte de l'outil)
	Detail string // texte extérieur nettoyé : titre de l'issue, ligne des notes
	URL    string // lien construit par l'outil (issue, notes)
	key    string // identifiant de la raison, pour n'alerter qu'une fois
	alert  bool   // raison durable, signalée une fois (une panne passagère ne l'est pas)
	issue  int    // numéro de la première issue qui bloque (0 : autre raison), pour la commande ignore-issue
	// Pour la page : toutes les issues qui bloquent, les failles de la version visée, la version qui annonce une rupture,
	// l'échec passé (heure), un autre plugin de la même configuration absent du catalogue.
	issues []WatchIssue
	vulns  []Vuln
	broken string
	failed int64
	other  string
}

// Raisons d'un blocage (début de PluginCheck.key) que la page explique chacune.
const (
	whyMajor     = "majeure"
	whyBreaking  = "rupture"
	whyVuln      = "faille"
	whyDate      = "date"
	whyFailed    = "echec"
	whyNoIssues  = "issues-illisibles"
	whyManyIssue = "issues-trop"
	whyIssue     = "issue"
	whyCatalog   = "catalogue" // seul : injoignable ; « catalogue:nom:version » : absent
	whyBadModule = "catalogue-illisible"
	whyAPI       = "api"
	whyMount     = "montage"
	whyFile      = "fichier"
)

// reason : la raison du blocage, sans ce qui la précise.
func (c *PluginCheck) reason() string {
	r, _, _ := strings.Cut(c.key, ":")
	return r
}

// pluginsMode : mode des plugins d'un service Traefik (réglage « plugins », à défaut jamais « auto »).
func pluginsMode(svc *config.Service) string {
	if svc.PluginsMode != "" {
		return svc.PluginsMode
	}
	return config.DefaultPluginsMode(svc.Mode)
}

var (
	moduleRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	plugVersRE   = regexp.MustCompile(`^v?[0-9][0-9A-Za-z.+-]{0,39}$`)
	issueTimeFmt = "2006-01-02T15:04:05Z"
)

// pluginCheck évalue les contrôles pour passer le plugin p à la release target. all : tous les plugins déclarés
// (le catalogue doit pouvoir les servir tous). newer : releases stables plus récentes que la version déclarée.
// vulns : failles de la version déclarée. nil : mode manual, rien à évaluer.
func (u *Updater) pluginCheck(e *Eval, all []traefik.Plugin, p traefik.Plugin, repo string, cur textutil.Version,
	newer []textutil.Release, target textutil.Release, vulns []Vuln) *PluginCheck {
	mode := pluginsMode(e.Svc)
	if mode == "manual" {
		return nil
	}
	tv, _ := textutil.ParseReleaseVersion(target.Tag)
	tag := textutil.CleanText(target.Tag, 40)
	if at := u.state.PluginFailedAt(e.Svc.Name, p.Name, target.Tag); at != 0 {
		return failedCheck(tag, at)
	}
	if tv[0] != cur[0] {
		return &PluginCheck{State: CheckManual, Why: "version majeure : à installer à la main", key: whyMajor}
	}
	// releases sautées, jusqu'à la visée comprise, de la plus ancienne à la plus récente
	var span []textutil.Release
	for _, r := range newer {
		if v, _ := textutil.ParseReleaseVersion(r.Tag); v.Compare(tv) <= 0 {
			span = append(span, r)
		}
	}
	sort.SliceStable(span, func(i, j int) bool {
		a, _ := textutil.ParseReleaseVersion(span[i].Tag)
		b, _ := textutil.ParseReleaseVersion(span[j].Tag)
		return a.Compare(b) < 0
	})
	for _, r := range span {
		if r.Breaking != "" {
			t := textutil.CleanText(r.Tag, 40)
			return &PluginCheck{State: CheckBlocked, Why: "rupture annoncée dans " + t, Detail: r.Breaking,
				URL: page.ReleaseURL(repo, r.Tag), key: whyBreaking + ":" + t, alert: true, broken: t}
		}
	}
	if vs := u.vulnsOf([]string{repo}, target.Tag, nil); len(vs) > 0 {
		v := vs[0]
		return &PluginCheck{State: CheckBlocked, Why: tag + " a une faille connue", Detail: orDefault(v.ID, v.CVE) + " " + external(v.Summary, 100),
			key: whyVuln + ":" + tag, alert: true, vulns: vs}
	}
	if target.Pub <= 0 || span[0].Pub <= 0 {
		return &PluginCheck{State: CheckBlocked, Why: "date de publication inconnue", key: whyDate + ":" + tag}
	}
	delay := int64(pluginDelay)
	if e.Svc.SecurityPolicy == "fast" && len(fixedUpTo(vulns, target.Tag)) > 0 {
		delay = e.Svc.SecurityCooldown
	}
	ready := target.Pub + delay
	if u.now() < ready {
		return &PluginCheck{State: CheckWait, Ready: ready, Seen: target.Pub}
	}
	if c := u.issuesCheck(repo, span[0].Pub, target); c != nil {
		return c
	}
	for _, q := range append(slices.Clone(all), traefik.Plugin{Name: p.Name, ModuleName: p.ModuleName, Version: target.Tag}) {
		if c := u.catalogCheck(q); c != nil {
			if q.Name != p.Name { // un autre plugin de la même configuration : Traefik les retélécharge tous
				c.other = textutil.CleanText(q.Name, 64) + " " + textutil.CleanText(q.Version, 40)
			}
			return c
		}
	}
	if mode == "auto" {
		if _, err := u.traefikState(e); err != nil {
			return &PluginCheck{State: CheckBlocked, Why: "API de Traefik injoignable (" + err.Error() + ") : entrée locale 127.0.0.1:8080 à ajouter",
				key: whyAPI, alert: true}
		}
	}
	return &PluginCheck{State: CheckReady, Ready: ready, Seen: target.Pub}
}

// failedCheck : version dont l'installation automatique a échoué (at : quand).
func failedCheck(tag string, at int64) *PluginCheck {
	return &PluginCheck{State: CheckBlocked, Why: "installation automatique de " + tag + " en échec le " + time.Unix(at, 0).UTC().Format("2006-01-02") +
		" : jamais réessayée, à installer à la main", key: whyFailed, failed: at}
}

// issuesCheck : issues du dépôt créées depuis since (publication de la première version sautée). Bloquent : les issues
// ouvertes, sauf celles marquées demande, question ou documentation ; les bugs fermés comme « faits » après la
// publication de la version visée (le correctif n'y est pas). Les issues écartées par le propriétaire (ignore-issue) ne
// comptent pas. nil : rien ne bloque.
func (u *Updater) issuesCheck(repo string, since int64, target textutil.Release) *PluginCheck {
	issues, ok, more := u.pluginIssues(repo, u.issuesPeriod(repo, since))
	if !ok {
		return &PluginCheck{State: CheckBlocked, Why: "issues GitHub illisibles : nouvel essai au prochain passage", key: whyNoIssues}
	}
	if more {
		return &PluginCheck{State: CheckBlocked, Why: fmt.Sprintf("plus de %d issues depuis la première version sautée : impossible de conclure", maxIssuesPage),
			key: whyManyIssue, alert: true}
	}
	found := u.blockingIssues(repo, issues, since, target.Pub, textutil.CleanText(target.Tag, 40))
	if len(found) == 0 {
		return nil
	}
	first := found[0] // l'alerte et la vue citent la première ; la page les montre toutes
	return &PluginCheck{State: CheckBlocked, Why: first.Why, Detail: first.Title, URL: first.URL, key: fmt.Sprintf("%s:%d", whyIssue, first.N),
		alert: true, issue: first.N, issues: found}
}

// blockingIssues : les issues qui bloquent une version publiée à pub, de la plus ancienne à la plus récente. Seules
// comptent les issues créées depuis since, non écartées par le propriétaire : les issues ouvertes, sauf celles marquées
// demande, question ou documentation ; les bugs corrigés après la publication (le correctif n'y est pas).
func (u *Updater) blockingIssues(repo string, issues []textutil.Issue, since, pub int64, tag string) []WatchIssue {
	var out []WatchIssue
	for _, is := range sortedIssues(issues) {
		if is.Created < since || u.state.IssueIgnored(repo, is.N) {
			continue
		}
		w := WatchIssue{N: is.N, Title: external(is.Title, 120), URL: page.IssueURL(repo, is.N)}
		switch {
		case is.State == "open" && !is.NotABug():
			w.Why = fmt.Sprintf("issue #%d ouverte", is.N)
		case is.State == "closed" && is.Reason == "completed" && is.Closed > pub && is.MarkedBug():
			w.Why, w.After = fmt.Sprintf("bug #%d corrigé après %s", is.N, tag), tag
		default:
			continue
		}
		out = append(out, w)
	}
	return out
}

func sortedIssues(issues []textutil.Issue) []textutil.Issue {
	sorted := slices.Clone(issues)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].N < sorted[j].N })
	return sorted
}

// issuesPeriod : début de la période lue pour un dépôt. Une surveillance en cours sur le même dépôt (version installée
// par l'outil) demande une période plus ancienne : elle est lue une fois pour les deux, chacun filtrant ensuite sur
// sa propre date. Sans cela, deux périodes alternées videraient le cache à chaque lecture (quota GitHub).
func (u *Updater) issuesPeriod(repo string, since int64) int64 {
	if w, ok := u.issuesFrom[repo]; ok && w < since {
		return w
	}
	return since
}

// pluginIssues lit les issues du dépôt mises à jour depuis since (cache, ETag, au plus une lecture par
// advisory_poll). ok : liste lue pour cette période ; more : la page était pleine, il peut en manquer.
func (u *Updater) pluginIssues(repo string, since int64) (items []textutil.Issue, ok, more bool) {
	if rec := u.state.Issues[repo]; rec != nil && rec.Since != since {
		delete(u.state.Issues, repo) // autre période : relue en entier
	}
	raw := 0
	count := func(v any) (textutil.Issue, bool) { raw++; return textutil.CompactIssue(v) }
	path := "issues?state=all&per_page=" + fmt.Sprint(maxIssuesPage) + "&since=" + url.QueryEscape(time.Unix(since, 0).UTC().Format(issueTimeFmt))
	items = pollFeed(u, u.state.Issues, repo, path, count, "lecture des issues", nil, []int{403, 429}, func(f *state.Feed[textutil.Issue]) {
		f.Since = since
		if raw > 0 { // réponse complète (pas « inchangée ») : la page était-elle pleine ?
			f.More = raw >= maxIssuesPage
		}
	})
	rec := u.state.Issues[repo]
	if rec == nil || !rec.Ok || rec.Err != 0 || rec.Since != since {
		return nil, false, false
	}
	return items, true, rec.More
}

// catalogCheck : le catalogue de Traefik sert-il ce module dans cette version ? Un résultat par passage.
func (u *Updater) catalogCheck(q traefik.Plugin) *PluginCheck {
	name := textutil.CleanText(q.Name, 64)
	if !moduleRE.MatchString(q.ModuleName) || !plugVersRE.MatchString(q.Version) {
		return &PluginCheck{State: CheckBlocked, Why: "module ou version de " + name + " illisible pour le catalogue", key: whyBadModule + ":" + name}
	}
	link := pluginCatalog + q.ModuleName + "/" + q.Version
	if u.catalog == nil {
		u.catalog = map[string]int{}
	}
	code, seen := u.catalog[link]
	if !seen {
		code = u.head(link)
		u.catalog[link] = code
	}
	switch {
	case code == http.StatusOK:
		return nil
	case code == 0:
		return &PluginCheck{State: CheckBlocked, Why: "catalogue des plugins Traefik injoignable", key: whyCatalog}
	default:
		v := textutil.CleanText(q.Version, 40)
		return &PluginCheck{State: CheckBlocked, Why: fmt.Sprintf("%s %s absent du catalogue Traefik (HTTP %d)", name, v, code),
			key: whyCatalog + ":" + name + ":" + v, alert: true}
	}
}

// apiItem : un routeur ou un middleware tel que l'API de Traefik le décrit (seuls ces champs sont lus : la réponse
// contient aussi la configuration des middlewares, secrets compris, qui n'est jamais gardée ni journalisée).
type apiItem struct {
	Name   string     `json:"name"`
	Status string     `json:"status"`
	Error  []string   `json:"error"`
	Plugin pluginKeys `json:"plugin"`
}

// pluginKeys : noms des plugins qu'utilise un middleware (clés de « plugin ») ; leur configuration n'est pas gardée.
type pluginKeys []string

func (k *pluginKeys) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	*k = names
	return nil
}

// traefikSnapshot : routeurs et middlewares HTTP de Traefik, lus par l'API.
type traefikSnapshot struct {
	Routers, Middlewares []apiItem
}

// TraefikAPIProblem : pourquoi l'API de Traefik est illisible dans le conteneur du service ("" : lisible). Pour
// validate, qui refuse les plugins en auto sans elle. Lecture seule, rien n'est journalisé de la réponse.
func TraefikAPIProblem(run dockerx.Runner, svc *config.Service) string {
	u := &Updater{run: run}
	if _, err := u.traefikState(&Eval{Svc: svc}); err != nil {
		return err.Error()
	}
	return ""
}

// traefikState lit les routeurs et middlewares HTTP par l'API de Traefik, dans le conteneur du service.
func (u *Updater) traefikState(e *Eval) (*traefikSnapshot, error) {
	cid, err := u.containerID(e.Svc)
	if err != nil || cid == "" {
		return nil, errf("conteneur introuvable")
	}
	snap := &traefikSnapshot{}
	for _, l := range []struct {
		path string
		dst  *[]apiItem
	}{{"http/routers", &snap.Routers}, {"http/middlewares", &snap.Middlewares}} {
		r := u.sh("docker", "exec", cid, "wget", "-qO-", "-T", "5", fmt.Sprintf("%s%s?per_page=%d", traefikAPIBase, l.path, maxAPIItems))
		if r.RC != 0 {
			return nil, errf("lecture impossible")
		}
		var items []apiItem
		if json.Unmarshal([]byte(r.Out), &items) != nil { // jamais la sortie dans un message : elle contient des secrets
			return nil, errf("réponse illisible")
		}
		if len(items) >= maxAPIItems {
			return nil, errf("plus de %d éléments", maxAPIItems)
		}
		*l.dst = items
	}
	return snap, nil
}

var headClient = &http.Client{Timeout: 15 * time.Second}

// headStatus : code HTTP d'une requête HEAD (0 : réseau injoignable).
func headStatus(link string) int {
	req, err := http.NewRequest(http.MethodHead, link, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", "dockbump/1.0")
	resp, err := headClient.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

// line : le verdict en une ligne, pour le rapport et la page.
func (c *PluginCheck) line(now int64) string {
	switch c.State {
	case CheckReady:
		return "contrôles passés"
	case CheckWait:
		return "contrôles dans " + untilText(c.Ready-now)
	case CheckManual:
		return c.Why
	}
	return "bloquée : " + c.Why
}

// untilText : une durée à venir, arrondie au-dessus (« 2 j », « 5 h », « 10 min »).
func untilText(s int64) string {
	switch {
	case s >= 86400:
		return fmt.Sprintf("%d j", (s+86399)/86400)
	case s >= 3600:
		return fmt.Sprintf("%d h", (s+3599)/3600)
	case s > 0:
		return fmt.Sprintf("%d min", (s+59)/60)
	}
	return "moins d'une minute"
}
