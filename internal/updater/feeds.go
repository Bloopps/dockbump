package updater

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Bloopps/dockbump/internal/github"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// pollFeed lit la liste GitHub d'un dépôt, en cache (ETag) : une requête par intervalle (readEvery), si la limite de GitHub le
// permet (quota.go). Une lecture manquée est reprise à la vérification suivante ; d'ici là, l'ancien contenu est gardé.
//
// empty : codes qui signifient « rien à lire » (liste vide valide). meta : champs ajoutés à l'entrée de cache quand la lecture
// réussit.
func pollFeed[T any](u *Updater, cache map[string]*state.Feed[T], repo, path string, compact func(any) (T, bool),
	label string, empty []int, meta func(*state.Feed[T])) []T {
	rec := cache[repo]
	if rec == nil {
		rec = &state.Feed[T]{}
	}
	now, q := u.now(), u.quota()
	kind, _, _ := strings.Cut(path, "?")
	key := repo + "/" + kind
	if q.lists[key] && (cache[repo] != nil || kind != kindIssues) {
		return rec.Items // déjà vue pendant cette vérification (des issues demandées pour une autre période sont relues)
	}
	q.lists[key] = true
	missed := func(code int) []T { // rien de lu : l'ancien contenu reste, avec sa date
		cp := *rec
		cp.Err, cp.Tried = code, now
		if !cp.Ok || cp.Items == nil {
			cp.Items = []T{}
		}
		cache[repo] = &cp
		return cp.Items
	}
	switch {
	case rec.Ok && !rec.Failed() && now-rec.Fetched < u.readEvery():
		return rec.Items
	case rec.Err == 429 && now-rec.Tried < githubRetry:
		q.code = rec.Err
		q.miss(rec.Fetched, rec.Ok)
		return rec.Items
	case q.down:
		q.late = append(q.late, key)
		q.miss(rec.Fetched, rec.Ok)
		return missed(q.code)
	case !u.mayRead(key, kind):
		if !rec.Ok {
			q.unread++
		}
		return rec.Items
	}
	code, body, etag := u.askGithub("/repos/"+repo+"/"+path, rec.Etag)
	if code == github.TooLarge && path == releasesPath(releasesFirst) && u.mayAsk() { // notes très longues : les dernières seulement
		code, body, etag = u.askGithub("/repos/"+repo+"/"+releasesPath(releasesNext), rec.Etag)
	}
	list, isList := body.([]any)
	switch {
	case code == 304 && rec.Ok:
		if meta != nil {
			meta(rec)
		}
		rec.Fetched, rec.Err, rec.Tried = now, 0, 0
	case code == 200 && isList:
		rec = &state.Feed[T]{Ok: true, Fetched: now, Etag: etag, Items: compactAll(list, compact)}
		if meta != nil {
			meta(rec)
		}
	case contains(empty, code):
		rec = &state.Feed[T]{Ok: true, Fetched: now, Items: []T{}}
		if meta != nil {
			meta(rec)
		}
	default:
		// échec (réseau, limite de débit, dépôt sans avis publics) : on garde l'ancien contenu, on réessaie plus tard
		if !rec.Failed() {
			u.log(fmt.Sprintf("  %s : %s injoignable (HTTP %d) ; réessai plus tard", label, repo, code))
		}
		if throttled(code) { // dit en une ligne pour toutes les listes (githubFacts)
			q.miss(rec.Fetched, rec.Ok)
		} else {
			u.add(secCheck, Fact{Mark: MarkWarn, Who: repo, Text: githubDown(code) + " (" + label + "). Nouvel essai à la prochaine vérification"})
		}
		return missed(code)
	}
	cache[repo] = rec
	return rec.Items
}

// compactAll réduit une liste GitHub à ses éléments utilisables.
func compactAll[T any](list []any, compact func(any) (T, bool)) []T {
	items := make([]T, 0, len(list))
	for _, v := range list {
		if c, ok := compact(v); ok {
			items = append(items, c)
		}
	}
	return items
}

// advisories : avis publiés par le dépôt. Une plage qui se contredit s'arrête à sa version corrigée
// (TrimContradictions), d'après la dernière release déjà en cache : aucune requête de plus.
func (u *Updater) advisories(repo string) []textutil.Advisory {
	list := pollFeed(u, u.state.Advisories, repo, "security-advisories?per_page=50", textutil.CompactAdvisory,
		"failles de sécurité", nil, nil)
	latest := u.latestCachedRelease(repo)
	if latest == "" {
		return list
	}
	out := make([]textutil.Advisory, len(list))
	for i, a := range list {
		out[i] = a.TrimContradictions(latest)
	}
	return out
}

// latestCachedRelease : plus haute version stable (X.Y.Z) parmi les releases du dépôt déjà en cache ; "" sans
// release lisible. Ne lit jamais GitHub.
func (u *Updater) latestCachedRelease(repo string) string {
	var best textutil.Version
	found := false
	for _, r := range u.cachedReleases(repo) {
		v, ok := textutil.ParseVersion(r.Tag)
		if r.Draft || r.Pre || !ok || v[3] == 0 {
			continue
		}
		if !found || v.Compare(best) > 0 {
			best, found = v, true
		}
	}
	if !found {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d", best[0], best[1], best[2])
}

// releases : dernières releases du dépôt (compactées) : 30 à la première lecture (historique), puis 10 seulement, car
// on ne cherche que les nouveautés ; 30 de nouveau si la dernière lecture complète a plus de 7 jours.
// 404 : dépôt sans release lisible, ce n'est pas une erreur. Ce que la recherche du dépôt vient de lire n'est pas redemandé.
func (u *Updater) releases(repo string) []textutil.Release {
	if l := u.quota().repoLists[strings.ToLower(repo)]; l != nil && l.feed != nil {
		u.state.Releases[repo] = l.feed
	}
	rec := u.state.Releases[repo]
	if rec == nil {
		rec = &state.Feed[textutil.Release]{}
	}
	now := u.now()
	full := !rec.Ok || now-rec.Full > releasesResync
	n := releasesNext
	if full {
		n = releasesFirst
	}
	lastFull := rec.Full
	return pollFeed(u, u.state.Releases, repo, releasesPath(n), textutil.CompactRelease,
		"notes de version", []int{404}, func(f *state.Feed[textutil.Release]) {
			if full {
				f.Full = now
			} else {
				f.Full = lastFull
			}
		})
}

// releasesPath : adresse des n dernières releases, après celle du dépôt.
func releasesPath(n int) string { return fmt.Sprintf("%s?per_page=%d", kindReleases, n) }

func (u *Updater) labels(target string) map[string]any {
	r := u.sh("docker", "image", "inspect", "--format", "{{json .Config.Labels}}", target)
	if r.RC != 0 {
		return map[string]any{}
	}
	var labels map[string]any
	if json.Unmarshal([]byte(r.Out), &labels) != nil || labels == nil {
		return map[string]any{}
	}
	return labels
}

// versionOf : version de l'image lue dans ses étiquettes (« v3.6.3 » devient « 3.6.3 »), ou "".
func (u *Updater) versionOf(target string) string {
	labels := u.labels(target)
	for _, key := range []string{u.cfg.Settings.VersionLabel, "org.label-schema.version"} {
		v := textutil.PyStr(labels[key])
		if _, ok := textutil.ParseVersion(v); ok {
			return strings.TrimLeft(v, "v")
		}
	}
	return ""
}

// labelReleaseVersions : versions lues dans les étiquettes, telles qu'écrites : la première complète (X.Y.Z) et la
// première partielle (X.Y).
func (u *Updater) labelReleaseVersions(target string) (full, partial string) {
	labels := u.labels(target)
	for _, key := range []string{u.cfg.Settings.VersionLabel, "org.label-schema.version"} {
		v := textutil.PyStr(labels[key])
		if _, ok := textutil.ParseVersion(v); ok && full == "" {
			full = v
		} else if _, ok := textutil.ParseReleaseVersion(v); ok && partial == "" {
			partial = v
		}
	}
	return full, partial
}

// githubDown : ce qui empêche de lire GitHub.
func githubDown(code int) string {
	switch code {
	case 0:
		return "GitHub ne répond pas"
	case 403:
		return "GitHub refuse l'accès (HTTP 403)"
	case 429:
		return "limite de requêtes de GitHub atteinte"
	case github.TooLarge:
		return "réponse de GitHub trop longue pour être lue"
	}
	return fmt.Sprintf("GitHub a répondu HTTP %d", code)
}
