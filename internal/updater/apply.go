package updater

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// up démarre le service avec l'image déjà en place (jamais de tirage), puis le vérifie (verify.go).
func (u *Updater) up(e *Eval) bool {
	svc := e.Svc
	r := u.mutate(time.Duration(svc.HealthTimeout+120)*time.Second,
		with(base(svc), "up", "-d", "--no-deps", "--pull", "never", "--wait", "--wait-timeout", itoa(svc.HealthTimeout), svc.Service)...)
	if r.RC != 0 {
		u.log(fmt.Sprintf("  up a échoué pour %s: %s", svc.Name, textutil.Truncate(textutil.Strip(r.Err), 200)))
		u.doing = append(u.doing, fmt.Sprintf("%s : docker compose up a échoué (%s)", svc.Name, textutil.Truncate(textutil.Strip(r.Err), 200)))
		e.VerifyText = fmt.Sprintf("docker compose up a échoué (%s)", textutil.Truncate(textutil.Strip(r.Err), 200))
		return false
	}
	if u.run.DryRun() {
		return true
	}
	u.sleep(time.Duration(u.cfg.Settings.SettleSeconds) * time.Second)
	return u.verify(e)
}

// shownBefore : version de l'image en cours (étiquette de l'image, sinon empreinte sur le registre), sinon le digest court.
func (u *Updater) shownBefore(e *Eval) string {
	if v := u.currentVersion(e, false); v != "" {
		return textutil.CleanText(v, 40)
	}
	return short(e.OldDigest)
}

// shownAfter : version de l'image appliquée (étiquette complète de l'image tirée, sinon nom de l'étiquette ou empreinte
// sur le registre, sinon étiquette partielle, comme currentVersion), sinon le digest court.
func (u *Updater) shownAfter(e *Eval) string {
	repo, _, _ := textutil.SplitRef(e.Ref)
	full, partial := u.labelReleaseVersions(repo + "@" + e.Remote)
	v := full
	if v == "" {
		v = cmp.Or(u.remoteVersion(e, false), partial) // le registre n'est interrogé que sans étiquette complète
	}
	if v != "" {
		return textutil.CleanText(v, 40)
	}
	return short(e.Remote)
}

// fromTo : « 3.6.1 → 3.6.2 » ; même version des deux côtés (image reconstruite) : les digests courts s'ajoutent.
func fromTo(before, after, oldDigest, newDigest string) string {
	if before == after && before != short(newDigest) {
		return fmt.Sprintf("%s (%s → %s)", before, short(oldDigest), short(newDigest))
	}
	if before == "" {
		before = "?"
	}
	return before + " → " + after
}

// target : ce qu'il faut tirer et étiqueter pour une référence.
type target struct{ ref, repo, digest string }

// apply met à jour une unité (un service ou un groupe) : tirages d'abord (rien n'est modifié si l'un échoue), puis
// étiquetage local, puis redémarrage service par service, dans l'ordre du fichier.
func (u *Updater) apply(unit string, todo []*Eval) bool {
	names := make([]string, len(todo))
	for i, e := range todo {
		names[i] = e.Svc.Name
	}
	u.log("Installation en cours : " + strings.Join(names, ", "))
	// Versions de départ lues avant tout changement : après un nettoyage, l'image précédente n'est plus là pour le dire.
	before := map[*Eval]string{}
	for _, e := range todo {
		before[e] = u.shownBefore(e)
	}
	var targets []target
	oldIDs := map[string]string{}
	var oldOrder []string
	for _, e := range todo {
		repo, _, _ := textutil.SplitRef(e.Ref)
		if _, ok := oldIDs[e.Ref]; !ok {
			targets = append(targets, target{e.Ref, repo, e.Remote})
			oldIDs[e.Ref] = e.OldImageID
			oldOrder = append(oldOrder, e.Ref)
		}
	}
	for _, t := range targets {
		r := u.mutate(1800*time.Second, "docker", "pull", t.repo+"@"+t.digest)
		if r.RC != 0 {
			u.intact(unit, todo, before, "téléchargement impossible de l'image "+t.repo, textutil.Truncate(textutil.Strip(r.Err), 150))
			return false
		}
	}
	for _, t := range targets {
		r := u.mutate(dockerxDefault, "docker", "tag", t.repo+"@"+t.digest, t.ref)
		if r.RC != 0 {
			u.intact(unit, todo, before, "préparation impossible de l'image "+t.ref, textutil.Truncate(textutil.Strip(r.Err), 150))
			return false
		}
	}
	if !u.run.DryRun() {
		// ce que les anciens conteneurs répondent, relevé avant de toucher au premier : la vérification compare
		for _, e := range todo {
			e.Baseline = u.measure(e)
		}
	}
	var touched []*Eval
	for _, e := range todo {
		touched = append(touched, e)
		if !u.up(e) {
			return u.fail(unit, todo, touched, targets, before)
		}
	}
	shorts := make([]string, len(todo))
	moves := make([]string, len(todo)) // pour « Faites » : le nom n'est pas répété pour un service seul
	secSet := map[string]bool{}
	for i, e := range todo {
		after := u.shownAfter(e)
		u.record(u.entryFor(e, state.JournalDone, before[e], after, e.VerifyText))
		u.remember(e.Svc.Name, e.NewImageID)
		moves[i] = fromTo(before[e], after, e.OldDigest, e.Remote)
		shorts[i] = e.Svc.Name + " : " + moves[i]
		if len(todo) > 1 {
			moves[i] = shorts[i]
		}
		for _, id := range e.SecIDs {
			secSet[id] = true
		}
	}
	text := strings.Join(shorts, ", ")
	if len(secSet) > 0 {
		ids := make([]string, 0, len(secSet))
		for id := range secSet {
			ids = append(ids, id)
		}
		sortStrings(ids)
		text += "\nCorrectif de sécurité appliqué : " + strings.Join(ids, ", ")
	}
	if u.run.DryRun() {
		u.log("Simulation : rien n'a été installé.")
	} else {
		u.log("✓ Mise à jour réussie : " + text)
	}
	first, more, _ := strings.Cut(text, "\n")
	u.report.Add("maj", first, more, "ok")
	u.cleanup(todo, oldOrder, oldIDs)
	var lines []string
	if more != "" {
		lines = append(lines, strings.ToLower(more[:1])+more[1:])
	}
	u.done(MarkOK, unit, strings.Join(moves, ", "), lines)
	return true
}

// intact : l'installation s'est arrêtée avant de toucher au moindre conteneur.
func (u *Updater) intact(unit string, todo []*Eval, before map[*Eval]string, what, detail string) {
	if detail != "" {
		what += " (" + detail + ")"
	}
	u.log("✗ " + unit + " : " + what + ". Rien n'a été modifié.")
	u.report.Add("echec", "Mise à jour impossible : "+unit, textutil.UpperFirst(what)+".\nRien n'a été modifié.", "error")
	u.recordIntact(todo, before, what)
	u.done(MarkFail, unit, what+". Rien n'a été modifié", nil)
}

// recordIntact journalise un échec qui n'a rien modifié (tirage ou étiquetage impossible) : le conteneur n'a pas bougé.
func (u *Updater) recordIntact(todo []*Eval, before map[*Eval]string, reason string) {
	for _, e := range todo {
		en := u.entryFor(e, state.JournalFailed, before[e], u.shownAfter(e), reason)
		en.Intact = true
		u.record(en)
	}
}

// done range une mise à jour dans « Faites », avec ce qu'elle a fait en route (vérification, nettoyage), puis l'oublie.
// Le nom de l'unité n'est pas répété dans ses propres lignes.
func (u *Updater) done(mark, unit, text string, more []string) {
	var lines []string
	for _, l := range append(more, u.doing...) {
		lines = append(lines, strings.TrimPrefix(l, unit+" : "))
	}
	u.add(secDone, Fact{Mark: mark, Who: unit, Text: text, More: lines})
	u.doing = nil
}

// cleanup supprime l'image précédente une fois la mise à jour réussie (comme le nettoyage de Watchtower).
// Jamais forcé : docker refuse si un conteneur utilise encore l'image ou si elle porte un autre nom ; ce n'est alors
// qu'une ligne de journal. Un échec de nettoyage n'est pas un échec de mise à jour.
func (u *Updater) cleanup(todo []*Eval, order []string, oldIDs map[string]string) {
	for _, ref := range order {
		old := oldIDs[ref]
		all := true
		for _, e := range todo {
			if e.Ref == ref && !e.Svc.Cleanup {
				all = false
			}
		}
		if old == "" || strings.HasPrefix(old, "-") || !all {
			continue
		}
		r := u.mutate(dockerxDefault, "docker", "image", "rm", old)
		if u.run.DryRun() {
			continue
		}
		if r.RC == 0 {
			u.log(fmt.Sprintf("  image précédente de %s supprimée (%s)", ref, textutil.ShortID(old)))
			u.doing = append(u.doing, fmt.Sprintf("image précédente supprimée (%s)", textutil.ShortID(old)))
		} else {
			u.log(fmt.Sprintf("  image précédente de %s conservée (%s)", ref, textutil.CleanText(r.Err, 120)))
			u.doing = append(u.doing, fmt.Sprintf("image précédente conservée (%s)", textutil.CleanText(r.Err, 120)))
		}
	}
}

// fail : échec, on prévient et on s'arrête. AUCUN retour arrière automatique (une base ou une application peut avoir
// migré : défaire à l'aveugle est pire que laisser en l'état). L'image précédente reste sur le disque.
func (u *Updater) fail(unit string, todo, touched []*Eval, targets []target, versions map[*Eval]string) bool {
	for _, e := range touched {
		if e.NewImageID == "" {
			e.NewImageID = u.imageIDOf(e.Svc)
		}
		u.record(u.entryFor(e, state.JournalFailed, versions[e], u.shownAfter(e), e.VerifyText))
		u.remember(e.Svc.Name, e.NewImageID)
	}
	for _, t := range targets {
		rec := u.state.Get(t.ref)
		if rec == nil {
			rec = &state.Image{Digest: t.digest, FirstSeen: u.now()}
		}
		rec.Failed = true
		u.state.Put(t.ref, rec)
	}
	failed := touched[len(touched)-1].Svc.Name
	// le retour se demande pour toute l'unité : ses services partagent la référence d'image
	touchedNames := make([]string, len(todo))
	for i, e := range todo {
		touchedNames[i] = e.Svc.Name
	}
	before := make([]string, len(touched))
	for i, e := range touched {
		id := textutil.ShortID(e.OldImageID)
		if v := versions[e]; v != "" && v != short(e.OldDigest) {
			id = v + ", " + id
		}
		before[i] = fmt.Sprintf("%s (%s)", e.Svc.Name, id)
	}
	var untouched []string
	var untouchedEvals []*Eval
	for _, e := range todo {
		found := false
		for _, t := range touched {
			if t == e {
				found = true
			}
		}
		if !found {
			untouched = append(untouched, e.Svc.Name)
			untouchedEvals = append(untouchedEvals, e)
		}
	}
	u.recordIntact(untouchedEvals, versions, "non modifié : un autre service de la même mise à jour ne démarre pas")
	lines := []string{
		failed + " ne démarre pas avec la nouvelle image. dockbump ne revient jamais seul en arrière : c'est à vous de décider.",
		"Image précédente conservée : " + strings.Join(before, ", ") + ".",
		"Pour revenir : `sudo dockbump revert " + strings.Join(touchedNames, " ") + "`",
	}
	if len(untouched) > 0 {
		lines = append(lines, "Non modifiés : "+strings.Join(untouched, ", ")+".")
	}
	u.log("✗ " + failed + " ne démarre pas avec la nouvelle image : " + touched[len(touched)-1].VerifyText + ".\n" + lines[1] +
		"\nPour revenir à la version précédente :\n  sudo dockbump revert " + strings.Join(touchedNames, " "))
	title := failed
	if unit != failed {
		title = fmt.Sprintf("%s (%s)", unit, failed)
	}
	u.report.Add("echec", title, strings.Join(lines, "\n"), "error")
	more := append(u.doing, lines[1:]...) // la raison de l'échec d'abord
	u.doing = nil
	text := "ne démarre pas avec la nouvelle image"
	if unit != failed {
		text = failed + " " + text
	}
	u.done(MarkFail, unit, text, more)
	return false
}
