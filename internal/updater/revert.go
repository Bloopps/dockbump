package updater

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// revert : remet la version d'avant la dernière mise à jour faite par l'outil. Même mécanisme qu'apply (tirage par
// empreinte, étiquetage local, `up` du seul service, même vérification), jamais autre chose : ni volumes, ni bases, ni
// autre service que ceux nommés.

// reasonIntact : la dernière mise à jour n'a rien modifié pour ce service.
const reasonIntact = "la mise à jour n'a rien modifié, rien à annuler"

// revertItem : ce qu'il faut savoir d'un service pour y revenir.
type revertItem struct {
	svc           *config.Service
	entry         state.JournalEntry // la mise à jour annulée (dernière « faite » ou « echec »)
	ref           string             // référence d'image du compose
	curID, curDig string             // image en cours du conteneur
	curName       string             // nom du conteneur
	left, back    string             // version quittée, version rétablie
	onDisk        bool               // l'image précédente est encore sur le disque
}

func dayMonth(at int64) string { return time.Unix(at, 0).Format("02/01") }

// shownOr : la version, sinon l'empreinte courte.
func shownOr(version, digest string) string {
	if version != "" {
		return version
	}
	return short(digest)
}

// imageOnDisk dit si une image est encore présente sur l'hôte (le nettoyage supprime l'image précédente après un succès).
func (u *Updater) imageOnDisk(id string) bool {
	if id == "" || strings.HasPrefix(id, "-") {
		return false
	}
	r := u.sh("docker", "image", "inspect", "--format", "{{.Id}}", id)
	return r.RC == 0 && textutil.Strip(r.Out) != ""
}

// revertCheck vérifie toutes les conditions d'un retour pour un service. Renvoie la raison courte du refus ("" : possible),
// ou une erreur quand une commande docker échoue. Ne modifie rien.
func (u *Updater) revertCheck(svc *config.Service) (*revertItem, string, error) {
	if u.held(svc) {
		return nil, "en pause. Pour la reprendre :\n  sudo dockbump unhold " + svc.Name, nil
	}
	if svc.Problem != "" {
		return nil, "détection impossible : " + textutil.CleanText(svc.Problem, 120), nil
	}
	entries := u.state.JournalOf(svc.Name)
	last := -1 // dernière mise à jour tentée par l'outil
	for i, en := range entries {
		if en.Type == state.JournalDone || en.Type == state.JournalFailed {
			last = i
		}
	}
	if last < 0 {
		return nil, "aucune mise à jour faite par dockbump", nil
	}
	en := entries[last]
	for _, later := range entries[last+1:] {
		switch {
		case later.Type == state.JournalBack && !later.Failed:
			return nil, fmt.Sprintf("déjà revenu à %s le %s", shownOr(later.To, later.ToDigest), dayMonth(later.At)), nil
		case later.Type == state.JournalOutside:
			return nil, "l'image a changé depuis le " + dayMonth(later.At), nil
		}
	}
	if en.Intact {
		return nil, reasonIntact, nil
	}
	if u.now()-en.At > state.JournalKeep {
		return nil, "la dernière mise à jour date de plus de 30 jours", nil
	}
	ref, err := u.imageRef(svc)
	if err != nil {
		return nil, "", err
	}
	if en.Ref != "" && ref != en.Ref {
		return nil, "l'image indiquée dans le fichier compose a changé depuis le " + dayMonth(en.At), nil
	}
	cid, err := u.containerID(svc)
	if err != nil {
		return nil, "", err
	}
	if cid == "" {
		return nil, "aucun conteneur", nil
	}
	status, name, err := u.containerStatus(cid)
	if err != nil {
		return nil, "", err
	}
	if !contains(runningStates, status) {
		return nil, fmt.Sprintf("conteneur arrêté (%s)", status), nil
	}
	imageID, digests, err := u.localState(cid)
	if err != nil {
		return nil, "", err
	}
	// l'image en cours doit être celle que cette mise à jour a installée : identifiant si on le connaît, sinon empreinte.
	// Cas d'un échec où `up` n'a pas recréé le conteneur : il tourne encore avec l'ancienne image, mais l'étiquette du
	// compose a été déplacée vers la nouvelle ; revenir remet l'étiquette (et `up` ne change rien).
	same := false
	switch {
	case en.ToID != "":
		same = imageID == en.ToID
	case en.ToDigest != "":
		same = slices.Contains(digests, en.ToDigest)
	}
	stillOld := en.Type == state.JournalFailed && en.FromID != "" && imageID == en.FromID
	if !same && !stillOld {
		return nil, "l'image a changé depuis le " + dayMonth(en.At), nil
	}
	if !stillOld && en.FromID != "" && en.FromID == imageID {
		return nil, "l'image précédente est déjà utilisée", nil
	}
	onDisk := u.imageOnDisk(en.FromID)
	if !onDisk && !digestRE.MatchString(en.FromDigest) {
		return nil, "l'image précédente n'est plus disponible", nil
	}
	item := &revertItem{svc: svc, entry: en, ref: ref, curID: imageID, curName: name, onDisk: onDisk,
		left: shownOr(en.To, en.ToDigest), back: shownOr(en.From, en.FromDigest)}
	if len(digests) > 0 {
		item.curDig = digests[0]
	}
	return item, "", nil
}

// revertUnit : les services nommés, dans l'ordre du fichier. Ils doivent former un service seul ou un groupe entier :
// les services d'un groupe partagent leur référence d'image et sont mis à jour ensemble.
func (u *Updater) revertUnit(names []string) ([]*config.Service, error) {
	var chosen []*config.Service
	for _, n := range names {
		if u.serviceOf(n) == nil {
			whole, err := u.wholeStack(n)
			if err != nil {
				return nil, err
			}
			for _, s := range whole {
				if !slices.Contains(chosen, s) {
					chosen = append(chosen, s)
				}
			}
			continue
		}
		var found *config.Service
		for _, s := range u.cfg.Services {
			if s.Name == n {
				found = s
			}
		}
		if !slices.Contains(chosen, found) {
			chosen = append(chosen, found)
		}
	}
	unit := chosen[0].Unit()
	var members []*config.Service
	for _, s := range u.cfg.Services {
		if s.Unit() == unit {
			members = append(members, s)
		}
	}
	for _, s := range chosen {
		if s.Unit() != unit {
			return nil, errf("%s et %s ne se mettent pas à jour ensemble. Rien n'a été modifié.\nIndiquez un seul des deux.", chosen[0].Name, s.Name)
		}
	}
	if len(members) != len(chosen) {
		list := make([]string, len(members))
		for i, m := range members {
			list[i] = m.Name
		}
		return nil, errf("Les services %s utilisent la même image et reviennent en arrière ensemble.\nPour le faire :\n  sudo dockbump revert %s", strings.Join(list, ", "), strings.Join(list, " "))
	}
	return members, nil // dans l'ordre du fichier
}

// wholeStack : les services d'une pile nommée seule, s'ils se mettent à jour ensemble (un service, ou un seul groupe) ;
// sinon il faut dire lequel.
func (u *Updater) wholeStack(name string) ([]*config.Service, error) {
	var in []*config.Service
	var names []string
	one := true
	for _, s := range u.cfg.Services {
		if s.Stack == name {
			one = one && (len(in) == 0 || s.Unit() == in[0].Unit())
			in, names = append(in, s), append(names, s.Name)
		}
	}
	switch {
	case len(in) == 0:
		return nil, u.unknown(name)
	case !one:
		return nil, errf("%s a plusieurs services. Indiquez lequel : %s", name, strings.Join(names, ", "))
	}
	return in, nil
}

// RevertCmd remet la version précédente des services nommés (un service, ou tous ceux d'un groupe). ask pose la question
// de confirmation (nil : pas de question, --yes) ; elle répond vrai pour continuer.
func (u *Updater) RevertCmd(names []string, ask func(question string) bool) (int, error) {
	svcs, err := u.revertUnit(names)
	if err != nil {
		return 0, err
	}
	var items []*revertItem
	var intact []string
	for _, s := range svcs {
		it, why, err := u.revertCheck(s)
		if err != nil {
			return 0, err
		}
		if why == reasonIntact && len(svcs) > 1 {
			intact = append(intact, s.Name) // membre d'un groupe que la mise à jour n'a pas touché : rien à y défaire
			continue
		}
		if why != "" {
			return 0, errf("%s : %s", s.Name, why)
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return 0, errf("%s : %s", strings.Join(intact, ", "), reasonIntact)
	}
	for _, it := range items {
		u.log(fmt.Sprintf("%s : %s → %s", it.svc.Name, it.left, it.back))
	}
	u.log(fmt.Sprintf("Attention : si %s a converti ses données, %s pourrait ne plus les lire.", items[0].left, items[0].back))
	if u.run.DryRun() {
		u.log("Simulation : rien n'a été modifié.")
		return 0, nil
	}
	if ask != nil && !ask("Revenir à "+items[0].back+" ?") {
		u.log("Rien n'a été modifié.")
		return 1, nil
	}
	ok := u.revertApply(items)
	u.flush()
	if err := u.saveState(); err != nil {
		return 0, err
	}
	if !ok {
		return 1, nil
	}
	return 0, nil
}

// markTried retient l'empreinte quittée comme « déjà tentée sans succès » : avec la règle de l'échec, elle n'est plus
// proposée ni appliquée, même en mode auto. Une empreinte plus récente l'est.
func (u *Updater) markTried(ref, digest string) {
	if digest == "" {
		return
	}
	rec := u.state.Get(ref)
	if rec == nil || rec.Digest != digest {
		rec = &state.Image{Digest: digest, FirstSeen: u.now()}
	}
	rec.Failed = true
	u.state.Put(ref, rec)
}

// revertApply fait le retour : tirage par empreinte si l'image n'est plus sur le disque, étiquetage local sur la
// référence du compose, puis `up` de chaque service avec la même vérification qu'une mise à jour.
func (u *Updater) revertApply(items []*revertItem) bool {
	first := items[0]
	repo, _, _ := textutil.SplitRef(first.ref)
	name := first.svc.Unit()
	source := first.entry.FromID
	if !first.onDisk {
		// jamais une étiquette : seule l'empreinte gardée dans le journal désigne la version d'avant
		source = repo + "@" + first.entry.FromDigest
		if r := u.mutate(1800*time.Second, "docker", "pull", source); r.RC != 0 {
			return u.revertFail(items, nil, fmt.Sprintf("téléchargement impossible de l'image %s (%s). Rien n'a été modifié", repo, textutil.Truncate(textutil.Strip(r.Err), 150)), true)
		}
	}
	if r := u.mutate(dockerxDefault, "docker", "tag", source, first.ref); r.RC != 0 {
		return u.revertFail(items, nil, "préparation impossible de l'image "+first.ref+". Rien n'a été modifié", true)
	}
	// l'empreinte quittée n'est plus proposée : dès l'étiquette changée, le retour est voulu
	u.markTried(first.ref, first.entry.ToDigest)
	var evals []*Eval
	for _, it := range items {
		evals = append(evals, &Eval{Svc: it.svc, Status: "pending", Ref: it.ref, Remote: it.entry.FromDigest, OldImageID: it.curID,
			OldDigest: it.curDig, OldName: it.curName})
	}
	for _, e := range evals {
		e.Baseline = u.measure(e)
	}
	var touched []*Eval
	for _, e := range evals {
		touched = append(touched, e)
		if !u.up(e) {
			return u.revertFail(items, touched, e.VerifyText, false)
		}
	}
	u.log(fmt.Sprintf("✓ %s : retour à %s réussi", name, first.back))
	for i, e := range evals {
		it := items[i]
		en := state.JournalEntry{At: u.now(), Name: it.svc.Name, Stack: it.svc.Stack, Type: state.JournalBack, Ref: textutil.CleanText(it.ref, 200),
			From: textutil.CleanText(it.entry.To, 40), To: textutil.CleanText(it.entry.From, 40),
			FromID: it.curID, FromDigest: it.entry.ToDigest, ToID: e.NewImageID, ToDigest: it.entry.FromDigest,
			Container: e.Container, Text: textutil.CleanText(e.VerifyText, 300)}
		u.record(en)
		u.remember(it.svc.Name, e.NewImageID)
		title := it.svc.Name + " : retour à " + it.back
		u.report.Add("retour", title, "", "ok")
	}
	u.doing = nil
	return true
}

// revertFail : le retour a échoué. On alerte et on s'arrête, sans rien essayer d'autre (comme apply).
func (u *Updater) revertFail(items []*revertItem, touched []*Eval, reason string, intact bool) bool {
	for i, it := range items {
		if !intact && i >= len(touched) {
			break
		}
		en := state.JournalEntry{At: u.now(), Name: it.svc.Name, Stack: it.svc.Stack, Type: state.JournalBack, Failed: true, Intact: intact,
			Ref: textutil.CleanText(it.ref, 200), From: textutil.CleanText(it.entry.To, 40), To: textutil.CleanText(it.entry.From, 40),
			FromID: it.curID, FromDigest: it.entry.ToDigest, ToDigest: it.entry.FromDigest, Text: textutil.CleanText(reason, 300)}
		if !intact {
			e := touched[i]
			if e.NewImageID == "" {
				e.NewImageID = u.imageIDOf(it.svc)
			}
			en.ToID, en.Container = e.NewImageID, e.Container
			u.remember(it.svc.Name, e.NewImageID)
		}
		u.record(en)
	}
	names := make([]string, len(items))
	for i, it := range items {
		names[i] = it.svc.Name
	}
	text := reason
	if !intact {
		text += "\ndockbump ne tente rien de plus : c'est à vous d'intervenir."
	}
	u.log(fmt.Sprintf("✗ %s : retour impossible.\n%s", strings.Join(names, ", "), textutil.UpperFirst(reason)))
	u.report.Add("echec", "Retour impossible : "+strings.Join(names, ", "), text, "error")
	u.doing = nil
	return false
}
