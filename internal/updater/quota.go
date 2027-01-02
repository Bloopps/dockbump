package updater

import (
	"fmt"
	"slices"
	"time"

	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// GitHub accepte 60 requêtes par heure et par adresse sans jeton, 5 000 avec. Une installation qui suit beaucoup d'applications
// dépasserait seule la limite : l'outil compte ses requêtes, étale ses lectures d'une vérification à l'autre et conseille
// l'intervalle qui convient (réglage « lecture_github »).

const (
	githubHourly = 60 // limite de GitHub sans jeton
	githubShare  = 50 // part que l'outil se permet : le reste est pour ce qui partage l'adresse
	githubSlack  = 10 * 60
	githubRetry  = 10 * 60 // après un refus, pas de nouvel essai avant ce temps
	githubWait   = 5 * 60  // au plus, l'attente de la fin de l'heure que compte GitHub
	kindIssues   = "issues"
	kindFlaws    = "security-advisories"
	kindReleases = "releases"
)

// githubSteps : les intervalles conseillés, en heures.
var githubSteps = []int64{1, 2, 3, 4, 6, 8, 12, 24}

// GithubAdvice : le plus court intervalle (en secondes) qui permet de lire autant de listes sans jeton.
func GithubAdvice(lists int) int64 {
	for _, h := range githubSteps {
		if githubFits(lists, h*3600) {
			return h * 3600
		}
	}
	return githubSteps[len(githubSteps)-1] * 3600
}

func githubFits(lists int, every int64) bool { return int64(lists)*3600 <= githubShare*every }

// GithubHint : le conseil, en clair, pour les réglages. "" : rien n'a encore été compté.
func GithubHint(lists int, token bool) string {
	switch {
	case token:
		return "Un jeton GitHub est enregistré : 1 h convient, quel que soit le nombre d'applications."
	case lists == 0:
		return ""
	}
	return fmt.Sprintf("Conseillé : %s. %s.", textutil.FmtDuration(GithubAdvice(lists)), githubNeed(lists))
}

// githubNeed dit ce que demandent les applications, et la limite.
func githubNeed(lists int) string {
	return fmt.Sprintf("Vos applications demandent %d requêtes à chaque lecture. dockbump se limite à %d par heure, car GitHub en accepte %d sans jeton",
		lists, githubShare, githubHourly)
}

// githubPass : les requêtes d'une vérification.
type githubPass struct {
	lists   map[string]bool // listes demandées par les applications
	queue   []string        // file d'attente laissée par la vérification précédente : leur place est gardée
	late    []string        // listes reportées par celle-ci
	refused int             // refus ou silences de suite
	down    bool            // GitHub refuse ou ne répond plus : plus aucune requête pendant cette vérification
	stopped bool            // la recherche des dépôts s'est arrêtée sur un refus
	code    int             // son dernier refus
	failed  int             // lectures qui n'ont pas pu être faites
	unread  int             // parmi les lectures manquantes, celles qui n'ont encore jamais été faites
	repos   int             // services dont le dépôt reste à chercher
	hunted  []string        // parmi eux, ceux dont il n'a encore jamais été cherché
	oldest  int64           // date de la plus ancienne donnée gardée faute de mieux

	// ce que la recherche des dépôts a déjà demandé (repos.go)
	images    map[string]repoAnswer // résultat, par image
	repoLists map[string]*repoList  // dernières releases, par dépôt (en minuscules)
	tagged    map[string]string     // release cherchée par son étiquette : nom du dépôt, "" si elle n'existe pas
}

func (u *Updater) quota() *githubPass {
	if u.github == nil {
		u.github = &githubPass{lists: map[string]bool{}, images: map[string]repoAnswer{}, repoLists: map[string]*repoList{}, tagged: map[string]string{}}
		if g := u.state.Github; g != nil {
			u.github.queue = slices.Clone(g.Late)
		}
	}
	return u.github
}

func (u *Updater) hasToken() bool { return readTokenFile(u.cfg.Settings.GithubTokenFile) != "" }

// readEvery : intervalle entre deux lectures d'une même liste. Un peu moins que le réglage : la vérification de chaque heure ne part pas
// toujours à la même minute.
func (u *Updater) readEvery() int64 {
	every := u.cfg.Settings.AdvisoryPoll
	return every - min(githubSlack, every/6)
}

// throttled : limite de requêtes atteinte, ou GitHub ne répond pas.
func throttled(code int) bool { return code == 0 || code == 429 }

// askGithub fait une requête et la compte. Limite atteinte : inutile d'insister. Une réponse illisible peut ne tenir qu'à un dépôt ;
// deux de suite, c'est GitHub.
func (u *Updater) askGithub(path, etag string) (int, any, string) {
	st, q := u.cfg.Settings, u.quota()
	code, body, newEtag := u.ghGet(st.GithubAPI+path, readTokenFile(st.GithubTokenFile), etag)
	u.state.CountGithub(u.now()) // après la réponse : l'heure de GitHub a commencé au plus tard maintenant
	if !throttled(code) {
		q.refused = 0
		return code, body, newEtag
	}
	q.refused++
	q.code = code
	q.down = q.down || code == 429 || q.refused > 1
	return code, body, newEtag
}

// room dit si une requête tient dans la part de l'heure, une fois servies les rank requêtes qui passent avant elle. La vérification
// automatique part parfois quelques secondes avant que finisse l'heure entamée par la précédente. Elle attend alors cette fin : ses lectures
// seraient sinon reportées d'une heure.
func (u *Updater) room(rank int) bool {
	now := u.now()
	if rank < githubShare-u.state.GithubCalled(now) {
		return true
	}
	left := u.state.GithubEnds(now) - now
	if !u.patient || rank >= githubShare || left > githubWait {
		return false
	}
	u.sleep(time.Duration(left) * time.Second)
	return true
}

// mayAsk : une requête de plus est permise.
func (u *Updater) mayAsk() bool {
	return !u.quota().down && (u.hasToken() || u.room(0))
}

// mayRead : la liste peut être lue maintenant ; sinon elle attend son tour, dans l'ordre d'arrivée. Sans cette file, les mêmes passeraient
// toujours en dernier. Les issues ne sont jamais reportées : elles peuvent bloquer l'installation d'un plugin, et il y en a peu.
func (u *Updater) mayRead(key, kind string) bool {
	q := u.quota()
	if u.hasToken() || kind == kindIssues {
		return true
	}
	rank := slices.Index(q.queue, key)
	if rank < 0 {
		rank = len(q.queue) // après toutes celles qui attendent
	}
	if !u.room(rank) {
		q.late = append(q.late, key)
		return false
	}
	q.served(key)
	return true
}

// served : la liste n'attend plus (son tour est venu, ou la recherche du dépôt vient de la lire) ; sa place revient aux suivantes.
func (q *githubPass) served(key string) {
	q.queue = slices.DeleteFunc(q.queue, func(k string) bool { return k == key })
}

// seek retient un service dont le dépôt reste à chercher. known : un résultat précédent sert en attendant.
func (q *githubPass) seek(name string, known bool) {
	q.repos++
	if !known {
		q.hunted = append(q.hunted, name)
	}
}

// waits : cette liste n'a encore jamais été lue et son tour n'est pas venu (limite de GitHub, ou GitHub muet pour tous). Un dépôt qui
// échoue quand les autres répondent n'attend rien : c'est un échec, dit comme tel.
func waits[T any](q *githubPass, cache map[string]*state.Feed[T], repo, kind string) bool {
	rec := cache[repo]
	if rec != nil && rec.Ok {
		return false
	}
	return slices.Contains(q.late, repo+"/"+kind) || (rec != nil && rec.Failed() && (rec.Err == 429 || (rec.Err == 0 && q.down)))
}

// miss retient une lecture qui n'a pas été faite, et l'âge de ce qu'on garde à la place.
func (q *githubPass) miss(fetched int64, ok bool) {
	q.failed++
	switch {
	case !ok:
		q.unread++
	case q.oldest == 0 || fetched < q.oldest:
		q.oldest = fetched
	}
}

// githubFacts dit en une ligne ce que GitHub n'a pas donné, puis conseille un intervalle si celui du réglage ne tient pas.
func (u *Updater) githubFacts() {
	q := u.quota()
	switch {
	case q.failed > 0 || q.stopped:
		text := "ne répond pas"
		if q.code != 0 {
			text = "limite de requêtes atteinte"
			if !u.hasToken() {
				text += fmt.Sprintf(" (%d par heure sans jeton)", githubHourly)
			}
		}
		if q.failed > 0 {
			text += fmt.Sprintf(". %d %s à la prochaine vérification", q.failed, plural(q.failed, "lecture reportée", "lectures reportées"))
			if q.oldest > 0 {
				text += " ; les données gardées datent de " + textutil.FmtDuration(max(60, u.now()-q.oldest)) + " au plus"
			}
		}
		if q.repos > 0 {
			text += ". La recherche des dépôts reprendra à la prochaine vérification"
		}
		u.add(secCheck, Fact{Mark: MarkWarn, Who: "GitHub", Text: text})
	case q.unread > 0 || q.repos > 0:
		text := fmt.Sprintf("recherche des dépôts en cours : %d %s", q.repos, plural(q.repos, "application reste", "applications restent"))
		if q.unread > 0 {
			text = fmt.Sprintf("première lecture en cours : %d %s à lire", q.unread, plural(q.unread, "liste reste", "listes restent"))
		}
		u.add(secCheck, Fact{Mark: MarkInfo, Who: "GitHub", Text: text + fmt.Sprintf(". dockbump continue à la prochaine vérification, pour rester sous la limite de %d requêtes par heure", githubHourly)})
	}
	every, lists := u.cfg.Settings.AdvisoryPoll, len(q.lists)
	if u.hasToken() || githubFits(lists, every) {
		return
	}
	set, advice := textutil.FmtDuration(every), textutil.FmtDuration(GithubAdvice(lists))
	text := githubNeed(lists) + fmt.Sprintf(". Intervalle conseillé : %s (réglage actuel : %s)", advice, set)
	u.add(secCheck, Fact{Mark: MarkInfo, Who: "GitHub", Text: text,
		More: []string{"Pour le régler, ouvrez « Réglages communs », « Réglages avancés », puis « Lecture de GitHub » :", "sudo dockbump edit"}})
	u.alert(false, []string{"lecture-github:" + set + ":" + advice}, "Lecture de GitHub : intervalle conseillé, "+advice,
		text+".\nPour le régler : sudo dockbump edit, puis « Réglages communs », « Réglages avancés », « Lecture de GitHub ».", "info", "Information", "info")
}

// keepGithub retient, après une vérification complète, le nombre de listes et la file d'attente : celles qui attendaient déjà, dans leur
// ordre, puis les nouvelles.
func (u *Updater) keepGithub() {
	q, g := u.quota(), u.state.Github
	if g == nil {
		if len(q.lists) == 0 {
			return
		}
		g = &state.GithubUse{}
		u.state.Github = g
	}
	g.Lists, g.Late = len(q.lists), nil
	for _, l := range slices.Concat(q.queue, q.late) {
		if slices.Contains(q.late, l) && !slices.Contains(g.Late, l) {
			g.Late = append(g.Late, l)
		}
	}
}
