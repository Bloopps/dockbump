package updater

import (
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/url"
	"strings"

	"github.com/Bloopps/dockbump/internal/github"
	"github.com/Bloopps/dockbump/internal/sources"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Durées de la mémoire des dépôts détectés (en plus d'un changement d'image, qui refait toujours la détection).
const (
	repoKeepCertain = 7 * 86400 // confirmé : revérifié chaque semaine (renommage, dépôt qui change)
	repoKeepOther   = 86400     // probable ou aucun : revérifié chaque jour
)

// repoFresh : le dernier résultat vaut encore pour l'image en cours. Chaque image est revérifiée à son heure de la semaine (ou de la
// journée), tirée de son nom. Sinon, tout ce qui a été trouvé le même jour le serait d'un coup, et il ne resterait plus assez de requêtes
// pour lire les failles.
func repoFresh(prev *state.Repo, e *Eval, now int64) bool {
	if prev == nil || prev.Digest != e.OldDigest {
		return false
	}
	keep := int64(repoKeepOther)
	if prev.Level == string(sources.Certain) {
		keep = repoKeepCertain
	}
	h := fnv.New32a()
	h.Write([]byte(e.Ref))
	shift := int64(h.Sum32()) % keep
	return (now+shift)/keep == (prev.At+shift)/keep
}

// detectRepos détecte le dépôt GitHub des services actifs dont la configuration ne donne pas `advisories` : candidats
// tirés de l'image et de sa description Docker Hub, confirmés par GitHub (package sources). Le résultat est mémorisé
// par service avec l'empreinte de l'image en cours. Une panne n'est pas mémorisée : le dernier résultat connu sert en
// attendant, et la détection est retentée au passage suivant.
//
// Si GitHub est injoignable, limite le débit, ou si la part de l'heure est dépensée (quota.go), la détection s'arrête pour ce
// passage : les services restants gardent leur dernier résultat et sont repris au passage suivant.
func (u *Updater) detectRepos(evals []*Eval) {
	for _, e := range evals {
		svc := e.Svc
		if len(svc.Advisories) > 0 || !isActive(e) || e.OldImageID == "" || e.OldDigest == "" {
			continue
		}
		prev := u.state.Repos[svc.Name]
		if prev != nil {
			e.useRepo(prev)
		}
		if repoFresh(prev, e, u.now()) {
			continue
		}
		res, err := u.resolveRepo(e)
		if err != nil {
			u.repoMissed(svc.Name, prev != nil, err)
			continue
		}
		rec := &state.Repo{At: u.now(), Digest: e.OldDigest, Level: string(res.Level), Repo: res.Repo, Source: res.Source, Others: res.Others}
		if u.alertsOn && (prev == nil || prev.Repo != rec.Repo || prev.Level != rec.Level) { // check : dit par le diagnostic
			u.log("  " + describeRepo(svc.Name, rec))
		}
		if prev != nil && prev.Repo != "" && !strings.EqualFold(prev.Repo, rec.Repo) {
			now := orDefault(rec.Repo, "aucun")
			u.alert(quiet(svc), []string{"repo-change:" + svc.Name + ":" + prev.Repo + ":" + now}, "Dépôt GitHub changé : "+svc.Name,
				fmt.Sprintf("Ancien dépôt : %s\nNouveau dépôt : %s\nLes failles et les notes de version seront lues dans le nouveau.",
					prev.Repo, now), "info", "Information", "info")
			u.add(secCheck, Fact{Mark: MarkGuess, Who: svc.Name, Text: "dépôt GitHub changé : " + prev.Repo + " → " + now})
		}
		u.state.Repos[svc.Name] = rec
		e.useRepo(rec)
	}
}

// repoMissed dit pourquoi un dépôt n'a pas pu être vérifié. known : le dernier résultat sert en attendant.
func (u *Updater) repoMissed(name string, known bool, err error) {
	q := u.quota()
	if errors.Is(err, errLater) { // la recherche s'étale d'une vérification à l'autre : ce n'est pas un échec
		q.seek(name, known)
		return
	}
	why := textutil.CleanText(err.Error(), 150)
	u.log(fmt.Sprintf("  %s : dépôt GitHub non vérifié (%s), nouvel essai à la prochaine vérification", name, why))
	var ge *githubError
	if errors.As(err, &ge) && throttled(ge.code) { // dit en une ligne (githubFacts)
		q.seek(name, known)
		q.stopped = true
		u.log("  détection des dépôts GitHub suspendue jusqu'à la prochaine vérification (un jeton GitHub relève la limite de débit)")
		return
	}
	u.add(secCheck, Fact{Mark: MarkWarn, Who: name, Text: "dépôt GitHub non vérifié (" + why + "). Nouvel essai à la prochaine vérification"})
}

// resolveRepo rassemble les candidats et les fait confirmer par GitHub : une seule fois par image, même si plusieurs services l'utilisent.
func (u *Updater) resolveRepo(e *Eval) (sources.Result, error) {
	q, image := u.quota(), e.Ref+"@"+e.OldDigest
	if q.stopped {
		return sources.Result{}, errLater
	}
	if a, ok := q.images[image]; ok {
		return a.res, a.err
	}
	if !u.mayAsk() {
		return sources.Result{}, errLater
	}
	res, err := u.searchRepo(e)
	q.images[image] = repoAnswer{res, err}
	return res, err
}

func (u *Updater) searchRepo(e *Eval) (sources.Result, error) {
	labels := map[string]string{}
	for k, v := range u.labels(e.OldImageID) {
		labels[k] = textutil.PyStr(v)
	}
	hub, err := u.registry.Description(e.Ref)
	if err != nil {
		return sources.Result{}, err
	}
	cands := sources.Candidates(labels, e.Ref, hub)
	if len(cands) == 0 {
		return sources.Result{Level: sources.None}, nil
	}
	return sources.Resolve(repoReader{u}, e.Ref, cands, u.currentVersion(e, false))
}

// errLater : rien à demander à GitHub maintenant (part de l'heure dépensée, ou GitHub qui refuse) ; la suite à la prochaine vérification.
var errLater = errors.New("à la prochaine vérification")

// githubError : GitHub n'a pas donné de réponse utilisable.
type githubError struct{ code int }

func (e *githubError) Error() string { return githubDown(e.code) }

// repoAnswer : le résultat de la recherche pour une image.
type repoAnswer struct {
	res sources.Result
	err error
}

// repoList : ce que la recherche a lu d'un dépôt.
type repoList struct {
	sources.Listing
	feed *state.Feed[textutil.Release] // les mêmes releases, pour les notes de version ; nil : rien de lu
	err  error
}

// repoReader lit GitHub pour la recherche (sources.Reader), en respectant la part de l'heure à chaque requête. Rien n'est demandé deux fois
// pendant une vérification : plusieurs services viennent souvent du même dépôt, et ses releases servent ensuite aux notes de version.
type repoReader struct{ u *Updater }

// Latest donne les dernières releases d'un dépôt.
func (r repoReader) Latest(repo string) (sources.Listing, error) {
	q := r.u.quota()
	l := q.repoLists[strings.ToLower(repo)]
	if l == nil {
		l = r.latest(repo)
		q.repoLists[strings.ToLower(repo)], q.repoLists[strings.ToLower(l.Repo)] = l, l // le nom demandé, et celui que donne GitHub
		if l.feed != nil {
			q.served(l.Repo + "/" + kindReleases)
		}
	}
	return l.Listing, l.err
}

// latest : des notes très longues peuvent dépasser la limite de lecture ; une liste plus courte est alors demandée. Si elle ne passe pas
// non plus, le dépôt publie quand même : ses releases se cherchent une par une.
func (r repoReader) latest(repo string) *repoList {
	l := &repoList{Listing: sources.Listing{Repo: repo}}
	for _, n := range []int{releasesFirst, releasesNext} {
		code, body, etag, err := r.ask(repo + "/" + releasesPath(n))
		if err != nil || code == http.StatusNotFound {
			l.err = err
			return l
		}
		if code == github.TooLarge {
			continue
		}
		list, ok := body.([]any)
		if !ok {
			l.err = errors.New("réponse de GitHub inattendue")
			return l
		}
		for i, v := range list {
			if i == 0 {
				l.Repo = releaseRepo(v, repo)
			}
			m, _ := v.(map[string]any)
			if tag, _ := m["tag_name"].(string); tag != "" && !textutil.Truthy(m["draft"]) {
				l.Tags = append(l.Tags, tag)
			}
		}
		l.More = len(list) >= n
		now := r.u.now()
		l.feed = &state.Feed[textutil.Release]{Ok: true, Fetched: now, Full: now, Etag: etag, Items: compactAll(list, textutil.CompactRelease)}
		return l
	}
	l.More = true
	return l
}

// Tagged cherche une release par son étiquette. "" : elle n'existe pas.
func (r repoReader) Tagged(repo, tag string) (string, error) {
	q, key := r.u.quota(), strings.ToLower(repo)+" "+tag
	name, ok := q.tagged[key]
	if !ok {
		code, body, _, err := r.ask(repo + "/releases/tags/" + url.PathEscape(tag))
		if err != nil {
			return "", err
		}
		if code != http.StatusNotFound {
			name = releaseRepo(body, repo)
		}
		q.tagged[key] = name
	}
	return name, nil
}

// ask : 200, 404 et github.TooLarge sont des réponses ; le reste est une erreur.
func (r repoReader) ask(path string) (code int, body any, etag string, err error) {
	if !r.u.mayAsk() {
		return 0, nil, "", errLater
	}
	code, body, etag = r.u.askGithub("/repos/"+path, "")
	if code != http.StatusOK && code != http.StatusNotFound && code != github.TooLarge {
		err = &githubError{code}
	}
	return code, body, etag, err
}

// releaseRepo : nom du dépôt d'après l'adresse d'une release (GitHub suit les renommages) ; sinon celui qui a été demandé.
func releaseRepo(release any, asked string) string {
	m, _ := release.(map[string]any)
	link, _ := m["html_url"].(string)
	if repo, ok := sources.GitHubRepo(link); ok {
		return repo
	}
	return asked
}

func (e *Eval) useRepo(r *state.Repo) {
	e.RepoLevel = sources.Level(r.Level)
	e.Repo, e.RepoSource, e.RepoOthers = "", "", nil
	if e.RepoLevel != sources.None {
		e.Repo, e.RepoSource, e.RepoOthers = r.Repo, r.Source, r.Others
	}
}

// describeRepo : ligne de journal d'un dépôt détecté, avec sa source.
func describeRepo(name string, r *state.Repo) string {
	if r.Repo == "" {
		return fmt.Sprintf("dépôt GitHub de %s : aucun détecté (aucune source ne désigne un dépôt confirmé par GitHub)", name)
	}
	line := fmt.Sprintf("dépôt GitHub de %s : %s (%s, d'après %s)", name, r.Repo, r.Level, r.Source)
	if len(r.Others) > 0 {
		line += " ; également confirmé : " + strings.Join(r.Others, ", ") + " (ambigu : alertes seulement)"
	}
	return line
}

// pruneRepos oublie les dépôts des services qui ne sont plus dans la configuration.
func (u *Updater) pruneRepos() {
	known := map[string]bool{}
	for _, s := range u.cfg.Services {
		known[s.Name] = true
	}
	for name := range u.state.Repos {
		if !known[name] {
			delete(u.state.Repos, name)
		}
	}
}
