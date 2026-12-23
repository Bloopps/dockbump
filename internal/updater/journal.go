package updater

import (
	"fmt"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Journal des mises à jour (clé « journal » de l'état) : une entrée par événement, écrite par apply (réussite, échec) et
// par revert, et par le suivi des changements faits hors de l'outil (Watchtower, docker compose à la main). Rien n'y
// est jamais écrit en simulation : l'état n'est pas modifié.

// entryFor : une entrée pour un service évalué. Les identifiants et empreintes viennent de l'évaluation (image en cours
// avant, image candidate après) et de la vérification (image du conteneur recréé).
func (u *Updater) entryFor(e *Eval, typ, from, to, text string) state.JournalEntry {
	fixed := 0
	if rec := u.state.Get(e.Ref); typ == state.JournalDone && rec != nil && rec.Digest == e.Remote {
		fixed = rec.Fixes
	}
	return state.JournalEntry{Fixed: fixed, At: u.now(), Name: e.Svc.Name, Stack: e.Svc.Stack, Type: typ, Ref: textutil.CleanText(e.Ref, 200),
		From: textutil.CleanText(from, 40), To: textutil.CleanText(to, 40),
		FromID: e.OldImageID, FromDigest: e.OldDigest, ToID: e.NewImageID, ToDigest: e.Remote,
		Container: e.Container, Text: textutil.CleanText(text, 300)}
}

// record écrit une entrée dans le journal (pas en simulation).
func (u *Updater) record(en state.JournalEntry) {
	if u.run.DryRun() {
		return
	}
	u.state.AddJournal(en, u.now())
}

// remember retient l'identifiant de l'image en cours d'un service : le prochain passage ne verra pas de changement
// « hors outil » dans ce que l'outil vient de faire lui-même.
func (u *Updater) remember(name, imageID string) {
	if u.run.DryRun() || imageID == "" {
		return
	}
	u.state.Seen[name] = imageID
}

// trackOutside note les images qui ont changé sans que l'outil y soit pour quelque chose : l'image en cours d'un service
// actif n'est plus celle du passage précédent. Le premier passage n'écrit rien (rien à comparer). À appeler après
// l'évaluation et avant toute application, qui met elle-même à jour la mémoire.
func (u *Updater) trackOutside(evals []*Eval) {
	if u.run.DryRun() {
		return
	}
	for _, e := range evals {
		if !isActive(e) || e.OldImageID == "" {
			continue
		}
		name := e.Svc.Name
		prev := u.state.Seen[name]
		if prev != "" && prev != e.OldImageID {
			to := textutil.CleanText(u.currentVersion(e, false), 40)
			shown := to
			if shown == "" {
				to = short(e.OldDigest)
				shown = to
			}
			en := state.JournalEntry{At: u.now(), Name: name, Stack: e.Svc.Stack, Type: state.JournalOutside, Ref: textutil.CleanText(e.Ref, 200),
				FromID: prev, To: to, ToID: e.OldImageID, ToDigest: e.OldDigest,
				Text: fmt.Sprintf("nouvelle image %s, hors dockbump", shown)}
			u.record(en)
			u.log(fmt.Sprintf("  %s : l'image en cours a changé sans dockbump (%s)", name, shown))
		}
		u.state.Seen[name] = e.OldImageID
	}
	u.state.PruneJournal(u.now())
}

// pruneSeen oublie les services qui ne sont plus suivis.
func (u *Updater) pruneSeen() {
	known := map[string]bool{}
	for _, s := range u.cfg.Services {
		known[s.Name] = true
	}
	for name := range u.state.Seen {
		if !known[name] {
			delete(u.state.Seen, name)
		}
	}
}

// imageIDOf lit l'image du conteneur d'un service (chemin d'échec, quand la vérification n'a pas pu le dire).
func (u *Updater) imageIDOf(svc *config.Service) string {
	cid, err := u.containerID(svc)
	if err != nil || cid == "" {
		return ""
	}
	id, _, err := u.localState(cid)
	if err != nil {
		return ""
	}
	return id
}
