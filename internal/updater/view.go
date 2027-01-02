package updater

import (
	"fmt"
	"strings"

	"github.com/Bloopps/dockbump/internal/sources"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// View : ce qu'un passage (check, run) a trouvé, rangé pour l'affichage. La ligne de commande la dessine au terminal ou
// l'écrit en clair dans le journal ; le journal détaillé du cœur (Deps.Log) n'est pas montré pour ces deux commandes.
// Chaque information du passage a sa place ici : rien n'est réservé à une autre option.
type View struct {
	Apply    bool
	Scope    []string // scan limité à ces services
	Services int      // services évalués
	Done     []Fact   // Faites : mises à jour appliquées ou échouées (run)
	New      []Fact   // Nouvelles versions : en attente, prêtes
	Read     []Fact   // À lire : avis de sécurité, notes de release, plugins Traefik
	Check    []Fact   // À vérifier : ce qui empêche ou limite la surveillance
	UpToDate []Fact   // À jour : Who, Text = version ("" : inconnue)
	Excluded []Fact   // Écartés d'office : Who, Text = raison courte
}

// Fact : une ligne de la vue. More : lignes de suite (identifiants, liens, commandes), affichées sous le texte.
type Fact struct {
	Mark  string
	Who   string
	Text  string
	More  []string
	Login string // registre dont il manque les identifiants : la ligne de commande ajoute la commande dockbump login
}

// Marques des lignes.
const (
	MarkOK     = "ok"     // mise à jour réussie
	MarkFail   = "fail"   // mise à jour échouée
	MarkWait   = "wait"   // nouvelle version en attente (délai)
	MarkReady  = "ready"  // nouvelle version prête (auto) ou disponible
	MarkSec    = "sec"    // avis de sécurité, failles corrigées
	MarkPlugin = "plugin" // plugin Traefik en retard
	MarkWeak   = "weak"   // signal faible
	MarkErr    = "err"    // bloquant : rien n'est surveillé
	MarkWarn   = "warn"   // surveillance incomplète
	MarkGuess  = "guess"  // à confirmer
	MarkInfo   = "info"   // pour information
)

const (
	secDone = iota
	secNew
	secRead
	secCheck
)

// View : la vue du dernier passage (nil avant le premier, ou hors check / run).
func (u *Updater) View() *View { return u.view }

// add range une ligne dans la vue du passage en cours (aucune hors check / run).
func (u *Updater) add(section int, f Fact) {
	if u.view == nil {
		return
	}
	switch section {
	case secDone:
		u.view.Done = append(u.view.Done, f)
	case secNew:
		u.view.New = append(u.view.New, f)
	case secRead:
		u.view.Read = append(u.view.Read, f)
	default:
		u.view.Check = append(u.view.Check, f)
	}
}

// registryHost : registre d'une référence d'image (docker.io si le premier segment n'est pas un hôte).
func registryHost(ref string) string {
	repo, _, _ := textutil.SplitRef(ref)
	first, _, found := strings.Cut(repo, "/")
	if found && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return "docker.io"
}

// joinAnd : « a », « a et b », « a, b et c ».
func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " et " + items[len(items)-1]
}

// others : « 1 autre », « 3 autres ».
func others(n int) string {
	if n == 1 {
		return "1 autre"
	}
	return fmt.Sprintf("%d autres", n)
}

// capped : les n premiers, puis « et k autres », pour une liste dont chaque élément a sa place (liens, un par ligne).
func capped(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return append(append([]string{}, items[:n]...), "et "+others(len(items)-n))
}

// joinCapped : « a, b et c », ou « a, b et 3 autres » au-delà de n.
func joinCapped(items []string, n int) string {
	if len(items) <= n {
		return joinAnd(items)
	}
	return strings.Join(items[:n], ", ") + " et " + others(len(items)-n)
}

// shortReason : la raison d'un écart d'office, sans son explication (« base de données »).
func shortReason(reason string) string {
	r, _, _ := strings.Cut(reason, " : ")
	if i := strings.Index(r, " ("); i > 0 {
		r = r[:i]
	}
	return r
}

// viewServices range chaque service évalué : à jour, nouvelle version, ou ce qui l'empêche d'être surveillé ; puis ce
// qui limite sa veille (version introuvable, dépôt GitHub absent ou deviné).
func (u *Updater) viewServices(evals []*Eval) {
	if u.view == nil {
		return
	}
	for _, sk := range u.skipped {
		u.view.Excluded = append(u.view.Excluded, Fact{Who: sk.Name, Text: shortReason(sk.Reason)})
	}
	for _, e := range evals {
		n := e.Svc.Name
		switch e.Status {
		case "uptodate":
			if tag := fixedTag(e); tag != "" { // l'image est la dernière de son étiquette, mais cette étiquette ne bougera plus
				u.add(secNew, Fact{Mark: MarkWarn, Who: n, Text: strings.TrimLeft(textutil.CleanText(u.currentVersion(e, false), 40), "v") + " → " +
					strings.TrimLeft(e.TagWatch.Stale.Tag, "v") + " · le tag « " + tag + " » n'évoluera plus : à changer dans le fichier compose", More: []string{e.TagWatch.Stale.URL}})
				break
			}
			u.view.UpToDate = append(u.view.UpToDate, Fact{Who: n, Text: strings.TrimLeft(textutil.CleanText(u.currentVersion(e, false), 40), "v")})
		case "pending":
			if !e.Applied {
				u.add(secNew, u.pendingFact(e))
			}
		case "error":
			u.add(secCheck, Fact{Mark: MarkErr, Who: n, Text: e.Detail})
		case "skipped":
			switch e.Kind {
			case "hold":
				u.add(secCheck, Fact{Mark: MarkInfo, Who: n, Text: "en pause", More: []string{"sudo dockbump unhold " + n}})
			case "pinned", "local":
				u.view.Excluded = append(u.view.Excluded, Fact{Who: n, Text: shortReason(e.Detail)})
			case "absent":
				host := registryHost(e.Ref)
				u.add(secCheck, Fact{Mark: MarkErr, Who: n, Text: "image introuvable sur " + host + ". Si elle est privée, connectez-vous :", Login: host})
			default:
				u.add(secCheck, Fact{Mark: MarkInfo, Who: n, Text: e.Detail})
			}
		}
		if !isActive(e) || e.OldImageID == "" {
			continue
		}
		u.viewWatch(e)
	}
}

// moveText : une nouvelle version, d'où à où.
func (u *Updater) moveText(e *Eval) string {
	from := strings.TrimLeft(textutil.CleanText(u.currentVersion(e, false), 40), "v")
	if from == "" {
		from = short(e.OldDigest)
	}
	to := strings.TrimLeft(textutil.CleanText(u.remoteVersion(e, false), 40), "v")
	if to == "" || to == from {
		to = "nouvelle image " + short(e.Remote)
	}
	return from + " → " + to
}

// pendingFact : une nouvelle version, d'où à où, et quand elle sera prise.
func (u *Updater) pendingFact(e *Eval) Fact {
	n := e.Svc.Name
	f := Fact{Mark: MarkWait, Who: n, Text: u.moveText(e)}
	age := u.now() - e.FirstSeen
	switch {
	case e.FailedBefore && u.reverted(e):
		f.Mark = MarkInfo
		f.Text += " · refusée par votre retour en arrière, jusqu'à la version suivante"
		f.More = []string{"sudo dockbump now " + n + " --yes"}
	case e.FailedBefore:
		f.Mark = MarkWarn
		f.Text += " · installation déjà échouée, en attente de la version suivante"
		f.More = []string{"sudo dockbump now " + n + " --yes"}
	case e.Eligible:
		f.Mark = MarkReady
		switch {
		case e.Svc.Mode == "auto" && u.passage == "check": // le minuteur n'installe rien : le dire plutôt que promettre
			f.Text += " · prête, mais la vérification automatique n'installe rien"
			f.More = []string{"sudo dockbump now " + n + " --yes"}
		case e.Svc.Mode == "auto" && e.OutOfWindow:
			f.Text += " · prête, sera installée dans la plage horaire " + windowText(e.Svc.Window)
		case e.Svc.Mode == "auto":
			f.Text += " · prête, sera installée à la prochaine vérification automatique"
		case e.Svc.Mode == "manual":
			f.Text += " · disponible (mode Ignorer)"
		default:
			f.Text += " · disponible"
			if age >= 60 {
				f.Text += " depuis " + textutil.FmtDuration(age)
			}
			f.More = []string{"sudo dockbump now " + n + " --yes"}
		}
	case e.hurried():
		f.Text += " · installation dans " + textutil.FmtDuration(max(0, u.readyAt(e)-u.now())) + " (délai réduit)"
	default:
		f.Text += " · installation dans " + textutil.FmtDuration(max(0, e.Svc.Cooldown-age)) + " (délai " + textutil.FmtDuration(e.Svc.Cooldown) + ")"
	}
	if e.Fast {
		f.Text += " · correctif de sécurité " + strings.Join(e.SecIDs, ", ")
	}
	return f
}

// reverted dit si la nouvelle version est celle que le propriétaire a quittée avec revert.
func (u *Updater) reverted(e *Eval) bool {
	last := state.JournalEntry{}
	for _, en := range u.state.JournalOf(e.Svc.Name) {
		if en.Type != state.JournalOutside {
			last = en
		}
	}
	return last.Type == state.JournalBack && last.FromDigest != "" && last.FromDigest == e.Remote
}

// viewWatch : ce qui limite la veille d'un service actif (version introuvable, dépôt GitHub absent ou deviné).
func (u *Updater) viewWatch(e *Eval) {
	n := e.Svc.Name
	advisories := len(e.advisoryRepos()) > 0
	notes := e.Svc.ReleaseNotes && len(e.notesRepos()) > 0
	if advisories || notes {
		loose := u.currentVersion(e, false)
		switch {
		case loose == "":
			what := "les failles de sécurité et les notes de version ne sont pas vérifiées"
			switch {
			case !notes:
				what = "les failles de sécurité ne sont pas vérifiées"
			case !advisories:
				what = "les notes de version ne sont pas vérifiées"
			}
			u.add(secCheck, Fact{Mark: MarkWarn, Who: n, Text: "version installée inconnue : " + what})
		case advisories && u.currentVersion(e, true) == "":
			u.add(secCheck, Fact{Mark: MarkWarn, Who: n, Text: "version « " + textutil.CleanText(loose, 40) + " » incomplète (il faut une version comme 1.2.3) : les failles de sécurité ne sont pas vérifiées"})
		}
	}
	if len(e.Svc.Advisories) > 0 {
		return
	}
	r := u.state.Repos[n]
	stack, _, _ := strings.Cut(n, "/")
	edit := func(verb string) []string {
		return []string{"Pour l'" + verb + ", ouvrez « Réglages avancés », puis « Dépôt GitHub » :", "sudo dockbump edit " + stack}
	}
	switch {
	case r == nil, r.Repo == "" && e.Svc.Database:
	case r.Repo == "":
		u.add(secCheck, Fact{Mark: MarkWarn, Who: n, Text: "dépôt GitHub introuvable : les failles de sécurité et les notes de version ne sont pas vérifiées", More: edit("indiquer")})
	case len(r.Others) > 0:
		u.add(secCheck, Fact{Mark: MarkGuess, Who: n, Text: "plusieurs dépôts GitHub possibles : " + joinAnd(append([]string{r.Repo}, r.Others...)), More: edit("indiquer")})
	case r.Level != string(sources.Certain):
		u.add(secCheck, Fact{Mark: MarkGuess, Who: n, Text: "dépôt GitHub à confirmer : " + r.Repo + " (trouvé par : " + r.Source + ")", More: []string{"Pour le confirmer, ouvrez « Réglages avancés », puis « Dépôt GitHub » :", "sudo dockbump edit " + stack}})
	}
}

// advisoryLinks : liens des avis GHSA (au plus 3), puis des releases qui les citent.
func (u *Updater) advisoryLinks(svcName string, advs []textutil.Advisory) []string {
	var out []string
	for _, a := range advs {
		if strings.HasPrefix(a.ID, "GHSA-") && len(out) < 3 {
			out = append(out, "https://github.com/advisories/"+a.ID)
		}
	}
	index := u.notes[svcName]
	for _, a := range advs {
		for _, key := range []string{a.ID, a.CVE} {
			if hit, ok := index[strings.ToLower(key)]; ok && key != "" && !contains(out, hit[1]) {
				out = append(out, hit[1])
			}
		}
	}
	return out
}

// sevText : la gravité d'une faille, en français.
func sevText(sev string) string {
	if w := map[string]string{"critical": "critique", "high": "élevée", "medium": "moyenne", "low": "faible"}[sev]; w != "" {
		return w
	}
	return orDefault(sev, "gravité inconnue")
}

// advisoryIDs : « GHSA-… / CVE-… (élevée) », pour les lignes de la vue.
func advisoryIDs(advs []textutil.Advisory) string {
	parts := make([]string, len(advs))
	for i, a := range advs {
		parts[i] = a.ID
		if a.CVE != "" {
			parts[i] += " / " + a.CVE
		}
		if a.Sev != "" {
			parts[i] += " (" + sevText(a.Sev) + ")"
		}
	}
	return joinCapped(parts, 4)
}

// viewNotes : les releases plus récentes qui annoncent des failles corrigées (ou des mots de sécurité), en une ligne.
func (u *Updater) viewNotes(svcName, current string, tags, ids, words, links []string) {
	if len(tags) == 0 {
		return
	}
	verb := " corrige"
	if len(tags) > 1 {
		verb = " corrigent"
	}
	f := Fact{Mark: MarkSec, Who: svcName}
	if len(ids) > 0 {
		f.Text = joinCapped(tags, 4) + verb + " des failles de sécurité (version installée : " + current + ")"
		f.More = []string{strings.Join(capped(ids, 4), " · ")}
	} else {
		f.Text = joinCapped(tags, 4) + " annonce" + map[bool]string{true: "nt", false: ""}[len(tags) > 1] + " : " + joinCapped(words, 3) + " (version installée : " + current + ")"
	}
	f.More = append(f.More, capped(links, 3)...)
	u.add(secRead, f)
}

// windowText : « 02:00-05:00 ».
func windowText(w textutil.Window) string {
	return fmt.Sprintf("%02d:%02d-%02d:%02d", w.Start/60, w.Start%60, w.End/60, w.End%60)
}
