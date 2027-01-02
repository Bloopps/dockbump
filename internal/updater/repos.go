package updater

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Bloopps/dockbump/internal/sources"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Durées de la mémoire des dépôts détectés (en plus d'un changement d'image, qui refait toujours la détection).
const (
	repoKeepCertain = 7 * 86400 // confirmé : revérifié chaque semaine (renommage, dépôt qui change)
	repoKeepOther   = 86400     // probable ou aucun : revérifié chaque jour
)

func repoKeep(level string) int64 {
	if level == string(sources.Certain) {
		return repoKeepCertain
	}
	return repoKeepOther
}

// detectRepos détecte le dépôt GitHub des services actifs dont la configuration ne donne pas `advisories` : candidats
// tirés de l'image et de sa description Docker Hub, confirmés par GitHub (package sources). Le résultat est mémorisé
// par service avec l'empreinte de l'image en cours. Une panne n'est pas mémorisée : le dernier résultat connu sert en
// attendant, et la détection est retentée au passage suivant.
//
// Si GitHub est injoignable ou limite le débit (sans jeton : 60 requêtes par heure), la détection s'arrête pour ce
// passage : les services restants gardent leur dernier résultat et sont repris au passage suivant.
func (u *Updater) detectRepos(evals []*Eval) {
	halted := false
	for _, e := range evals {
		svc := e.Svc
		if len(svc.Advisories) > 0 || !isActive(e) || e.OldImageID == "" || e.OldDigest == "" {
			continue
		}
		prev := u.state.Repos[svc.Name]
		fresh := prev != nil && prev.Digest == e.OldDigest && u.now()-prev.At < repoKeep(prev.Level)
		if halted || fresh || !u.mayAsk() { // la recherche s'étale aussi : le reste à la prochaine vérification
			if prev != nil {
				e.useRepo(prev)
			}
			if !fresh {
				u.quota().seek(svc.Name, prev != nil)
			}
			continue
		}
		res, err := u.resolveRepo(e)
		if err != nil {
			u.log(fmt.Sprintf("  %s : dépôt GitHub non vérifié (%s), nouvel essai à la prochaine vérification", svc.Name, textutil.CleanText(err.Error(), 150)))
			if prev != nil {
				e.useRepo(prev)
			}
			var ge *sources.GitHubError
			if errors.As(err, &ge) && ge.Throttled() { // dit en une ligne (githubFacts)
				halted = true
				u.quota().seek(svc.Name, prev != nil)
				u.quota().stopped = true
				u.log("  détection des dépôts GitHub suspendue jusqu'à la prochaine vérification (un jeton GitHub relève la limite de débit)")
				continue
			}
			u.add(secCheck, Fact{Mark: MarkWarn, Who: svc.Name, Text: "dépôt GitHub non vérifié (" + textutil.CleanText(err.Error(), 150) + "). Nouvel essai à la prochaine vérification"})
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

// resolveRepo rassemble les candidats et les fait confirmer par GitHub.
func (u *Updater) resolveRepo(e *Eval) (sources.Result, error) {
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
	return sources.Resolve(u.ghPath, e.Ref, cands, u.currentVersion(e, false))
}

// ghPath lit l'API GitHub (même adresse et même jeton que les avis).
func (u *Updater) ghPath(path string) (int, any) {
	code, body, _ := u.askGithub(path, "")
	return code, body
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
