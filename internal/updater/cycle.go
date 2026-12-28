package updater

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/textutil"
)

type unitGroup struct {
	name    string
	members []*Eval
}

// units regroupe les évaluations par unité de mise à jour (groupe, ou service seul), dans l'ordre du fichier.
func units(evals []*Eval) []unitGroup {
	var out []unitGroup
	index := map[string]int{}
	for _, e := range evals {
		name := e.Svc.Unit()
		i, ok := index[name]
		if !ok {
			i = len(out)
			index[name] = i
			out = append(out, unitGroup{name: name})
		}
		out[i].members = append(out[i].members, e)
	}
	return out
}

// select désigne des services par leur nom ou celui de leur groupe, dans l'ordre du fichier ; aucun nom : tous.
// unknown : un nom qui n'est ni une application suivie ni un de ses services. La liste entière noierait la réponse : le nom le plus
// proche, sinon la commande qui la donne.
func (u *Updater) unknown(name string) error {
	var known []string
	for _, s := range u.cfg.Services {
		if s.Stack != "" && !slices.Contains(known, s.Stack) {
			known = append(known, s.Stack)
		}
	}
	for _, s := range u.cfg.Services {
		known = append(known, s.Name)
	}
	msg := "Application ou service inconnu : " + textutil.CleanText(name, 120)
	if near := textutil.Closest(name, known); near != "" {
		msg += "\nVouliez-vous dire « " + near + " » ?"
	}
	return errf("%s", msg+"\nPour afficher les applications suivies :\n  sudo dockbump list")
}

func (u *Updater) selectServices(names []string) ([]*config.Service, error) {
	if len(names) == 0 {
		return append([]*config.Service{}, u.cfg.Services...), nil
	}
	chosen := map[*config.Service]bool{}
	for _, n := range names {
		found := false
		for _, s := range u.cfg.Services {
			if s.Name == n || s.Group == n || (s.Stack != "" && s.Stack == n) {
				chosen[s] = true
				found = true
			}
		}
		if !found {
			return nil, u.unknown(n)
		}
	}
	var out []*config.Service
	for _, s := range u.cfg.Services {
		if chosen[s] {
			out = append(out, s)
		}
	}
	return out, nil
}

// statusRow : (service, état, détail) pour le tableau d'état.
func (u *Updater) statusRow(e *Eval) (string, string, string) {
	n := e.Svc.Name
	switch e.Status {
	case "uptodate":
		return n, "à jour", ""
	case "skipped":
		return n, "ignoré", e.Detail
	case "error":
		return n, "ERREUR", e.Detail
	}
	age := u.now() - e.FirstSeen
	if e.FailedBefore {
		return n, "à revoir", fmt.Sprintf("image %s déjà tentée sans succès", short(e.Remote))
	}
	if !scheduled(e.Svc) {
		return n, "disponible", fmt.Sprintf("image %s, mode %s, vue depuis %s", short(e.Remote), e.Svc.Mode, textutil.FmtDuration(age))
	}
	if e.Eligible {
		return n, "prête", fmt.Sprintf("image %s, mode %s, vue depuis %s", short(e.Remote), e.Svc.Mode, textutil.FmtDuration(age))
	}
	left := e.Svc.Cooldown - age
	if e.Fast {
		left = u.readyAt(e) - u.now()
	}
	suffix := ""
	if e.Fast {
		suffix = " (sécurité)"
	}
	return n, "différée", fmt.Sprintf("image %s, encore %s%s", short(e.Remote), textutil.FmtDuration(max(0, left)), suffix)
}

func isActive(e *Eval) bool { return e.Status == "pending" || e.Status == "uptodate" }

// Cycle fait un passage : lecture seule (apply faux) ou application (apply vrai). Renvoie le code de sortie.
func (u *Updater) Cycle(apply bool, names []string, notifyReport bool) (int, error) {
	services, err := u.selectServices(names)
	if err != nil {
		return 0, err
	}
	partial := len(services) != len(u.cfg.Services)
	if !partial && u.pageDir != "" && u.persist {
		defer page.Begin(u.pageDir)()
	}
	start := u.now()
	u.startOfPass = start
	u.view = &View{Apply: apply && !u.run.DryRun(), Services: len(services)}
	if len(names) > 0 {
		list := make([]string, len(services))
		for i, s := range services {
			list[i] = s.Name
		}
		u.log("scan limité à : " + strings.Join(list, ", "))
		u.view.Scope = list
	}
	u.alertsOn = apply // avant l'évaluation : elle peut signaler (image inconnue du registre)
	evals := make([]*Eval, len(services))
	for i, s := range services {
		evals[i] = u.evaluate(s)
	}
	if !partial {
		u.cleanupState(evals) // une sélection ne purge rien : un même digest peut servir un service non évalué
	}
	u.alertsOn = apply
	u.trackOutside(evals)
	u.detectRepos(evals)
	if !apply {
		for _, sk := range u.skipped {
			u.log(fmt.Sprintf("  %s : non suivi (%s)", sk.Name, sk.Reason))
		}
		// diagnostic de calibrage : la veille de sécurité a besoin de la version lue dans l'image en cours
		for _, e := range evals {
			if len(e.advisoryRepos()) > 0 && isActive(e) && e.OldImageID != "" {
				if v := u.currentVersion(e, true); v != "" {
					u.log(fmt.Sprintf("  veille de sécurité %s: version détectée %s", e.Svc.Name, v))
				} else {
					u.log(fmt.Sprintf("  veille de sécurité %s: version NON détectée (étiquette %s absente, aucune étiquette versionnée de même empreinte) — aucun avis ne pourra être évalué",
						e.Svc.Name, u.cfg.Settings.VersionLabel))
				}
			}
		}
		for _, e := range evals {
			if len(e.Svc.Advisories) == 0 && isActive(e) && e.OldImageID != "" {
				if r := u.state.Repos[e.Svc.Name]; r != nil {
					u.log("  " + describeRepo(e.Svc.Name, r))
				}
			}
		}
		for _, e := range evals {
			if e.Svc.ReleaseNotes && len(e.notesRepos()) > 0 && isActive(e) && e.OldImageID != "" {
				if v := u.currentVersion(e, false); v != "" {
					u.log(fmt.Sprintf("  notes de release %s: version détectée %s", e.Svc.Name, v))
				} else {
					u.log(fmt.Sprintf("  notes de release %s: version NON détectée (étiquette %s absente ou illisible, aucune étiquette versionnée de même empreinte) — aucune note ne pourra être comparée",
						e.Svc.Name, u.cfg.Settings.VersionLabel))
				}
			}
		}
	}
	u.tagWatch(evals)
	notes := u.releaseScan(evals) // avant les avis : ils citent la release qui parle du même avis
	u.securityPass(evals, apply)
	u.releaseAlerts(notes)
	u.lastEvals = evals
	u.pluginWatch(evals)
	for _, e := range evals {
		u.log(u.describe(e))
	}
	failures := 0
	for _, e := range evals {
		if e.Status == "error" {
			failures++
		}
	}
	if !apply {
		for _, e := range evals {
			if e.Svc.SmokeURL != "" && e.Status != "skipped" {
				code := u.http(e.Svc.SmokeURL)
				verdict := "OK"
				if !contains(e.Svc.SmokeExpect, code) {
					verdict = fmt.Sprintf("INATTENDU (attendu %s)", pyIntList(e.Svc.SmokeExpect))
				}
				u.log(fmt.Sprintf("  verifier_url %s: HTTP %d %s", e.Svc.Name, code, verdict))
				if verdict != "OK" {
					u.add(secCheck, Fact{Mark: MarkWarn, Who: e.Svc.Name, Text: fmt.Sprintf("l'adresse à tester répond HTTP %d au lieu de %s", code, codesText(e.Svc.SmokeExpect))})
				}
			}
		}
	}
	if apply {
		minutes := u.minutes()
		for _, g := range units(evals) {
			var todo []*Eval
			for _, e := range g.members {
				if e.Status == "pending" && e.Eligible && !e.FailedBefore && e.Svc.Mode == "auto" {
					todo = append(todo, e)
				}
			}
			if len(todo) == 0 {
				continue
			}
			urgent := false
			for _, e := range todo {
				urgent = urgent || e.Urgent
			}
			inWin := textutil.InWindow(todo[0].Svc.Window, minutes)
			if !inWin && !urgent {
				u.log(g.name + ": prêt mais hors de la fenêtre horaire, repris à la prochaine vérification")
				for _, e := range todo {
					e.OutOfWindow = true
				}
				continue
			}
			if urgent && !inWin {
				u.log(g.name + ": avis CRITIQUE, la fenêtre horaire est ignorée")
				u.doing = append(u.doing, "avis critique : la fenêtre horaire est ignorée")
			}
			for _, e := range todo {
				e.Applied = true
			}
			if !u.apply(g.name, todo) {
				failures++
			}
		}
		// après les images : jamais dans le même passage qu'une mise à jour de l'image de Traefik
		if !u.installPlugins() {
			failures++
		}
		for _, e := range evals {
			if e.Status == "pending" && e.Eligible && e.Svc.Mode == "notify" {
				rec := u.state.Get(e.Ref)
				if rec != nil && !rec.Notified {
					u.report.AddReady(e.Svc.Name, u.moveText(e))
					u.pendingReady = append(u.pendingReady, e.Ref) // « Notified » après l'envoi réussi (flush)
				}
			}
		}
		errs := map[string]string{}
		for _, e := range evals {
			if e.Status == "error" {
				errs[e.Svc.Name] = e.Detail
			}
		}
		// l'ordre d'ajout suit celui des services (comme le dictionnaire Python)
		for _, e := range evals {
			if old, seen := u.state.Errors[e.Svc.Name]; e.Status == "error" && !quiet(e.Svc) && (!seen || old != e.Detail) {
				u.report.Add("erreur", e.Svc.Name, e.Detail, "warn")
			}
		}
		if partial {
			scanned := map[string]bool{}
			for _, s := range services {
				scanned[s.Name] = true
			}
			merged := map[string]string{}
			for k, v := range u.state.Errors {
				if !scanned[k] {
					merged[k] = v
				}
			}
			for k, v := range errs {
				merged[k] = v
			}
			u.state.Errors = merged
		} else {
			u.state.Errors = errs
		}
		horizon := u.now() - 120*86400
		for k, v := range u.state.Alerts {
			if v < horizon {
				delete(u.state.Alerts, k)
			}
		}
		u.pruneVersions()
		u.pruneRepos()
		u.pruneGlobal()
		u.pruneSeen()
	}
	if !partial {
		u.watchStacks(apply)
		if !u.toolUpdate(apply) { // en dernier : tout le reste du passage est fait par la version en cours
			failures++
		}
	}
	if notifyReport {
		if !u.run.DryRun() && u.notifier.URL() == "" {
			u.log("rapport non envoyé : aucune URL de notification lisible (sudo dockbump set-webhook)")
			u.add(secCheck, Fact{Mark: MarkErr, Who: "notifications", Text: "message non envoyé : aucune adresse n'est enregistrée", More: []string{"sudo dockbump set-webhook"}})
			failures++
		}
		for _, e := range evals {
			a, b, c := u.statusRow(e)
			u.report.AddRow("etat", a, b, c)
		}
	}
	u.viewServices(evals)
	u.flush()
	code := 0
	if failures > 0 {
		code = 1
	}
	if !partial { // l'instantané décrit toujours tout le serveur : un passage limité à quelques piles n'en écrit pas
		u.writePage(apply, start, code, evals) // avant l'état : la page peut compléter ses caches (base globale)
	}
	if err := u.saveState(); err != nil {
		return 0, err
	}
	return code, nil
}

// codesText : « 200 ou 302 ».
func codesText(l []int) string {
	parts := make([]string, len(l))
	for i, n := range l {
		parts[i] = itoa(n)
	}
	return strings.Join(parts, " ou ")
}

// modeLabel : le nom d'un mode, le même que dans les réglages.
func modeLabel(mode string) string {
	switch mode {
	case "auto":
		return "Installer automatiquement"
	case "manual":
		return "Ignorer"
	}
	return "Prévenir"
}

// pyIntList écrit une liste d'entiers comme repr() d'une liste Python : [302, 401].
func pyIntList(l []int) string {
	parts := make([]string, len(l))
	for i, n := range l {
		parts[i] = itoa(n)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// NowCmd met à jour tout de suite les services désignés (le délai est ignoré), après confirmation (yes).
func (u *Updater) NowCmd(names []string, yes bool) (int, error) {
	selected, err := u.selectServices(names)
	if err != nil {
		return 0, err
	}
	var held []string
	for _, s := range selected {
		if u.held(s) {
			held = append(held, s.Name)
		}
	}
	if len(held) > 0 {
		return 0, errf("%s est en pause. Rien n'a été installé.\nPour la reprendre :\n  sudo dockbump unhold %s", strings.Join(held, ", "), strings.Join(names, " "))
	}
	evals := make([]*Eval, len(selected))
	for i, s := range selected {
		evals[i] = u.evaluate(s)
	}
	u.trackOutside(evals)
	var todoAll []*Eval
	for _, e := range evals {
		switch e.Status {
		case "pending":
			todoAll = append(todoAll, e)
			u.log(e.Svc.Name + " : " + u.moveText(e))
		case "uptodate":
			u.log(e.Svc.Name + " : à jour")
		case "error":
			u.log("✗ " + e.Svc.Name + " : " + e.Detail)
		default:
			u.log(e.Svc.Name + " : " + e.Detail)
		}
	}
	if len(todoAll) == 0 {
		u.log("Rien à installer.")
		return 0, u.saveState()
	}
	if !yes {
		u.log("Rien n'a été installé. Pour installer maintenant, sans attendre le délai :\n  sudo dockbump now " + strings.Join(names, " ") + " --yes")
		return 0, nil
	}
	failures := 0
	for _, g := range units(todoAll) {
		if !u.apply(g.name, g.members) {
			failures++
		}
	}
	u.flush()
	if err := u.saveState(); err != nil {
		return 0, err
	}
	if failures > 0 {
		return 1, nil
	}
	return 0, nil
}

// Hold met en pause (on vrai) ou reprend (on faux) des services ou des groupes.
func (u *Updater) Hold(names []string, on bool) (int, error) {
	known := map[string]bool{}
	for _, s := range u.cfg.Services {
		known[s.Name] = true
		if s.Group != "" {
			known[s.Group] = true
		}
		if s.Stack != "" {
			known[s.Stack] = true // une pile entière
		}
	}
	for _, n := range names {
		if !known[n] {
			return 0, u.unknown(n)
		}
	}
	var said []string
	for _, n := range names {
		i := indexOf(u.state.Holds, n)
		switch {
		case on && i < 0:
			u.state.Holds = append(u.state.Holds, n)
			said = append(said, "✓ "+n+" est en pause : dockbump ne vérifie et n'installe plus ses nouvelles versions.\nPour la reprendre :\n  sudo dockbump unhold "+n)
		case on:
			said = append(said, n+" est déjà en pause.")
		case i >= 0:
			u.state.Holds = append(u.state.Holds[:i:i], u.state.Holds[i+1:]...)
			said = append(said, "✓ "+n+" n'est plus en pause.")
		default:
			said = append(said, n+" n'est pas en pause.")
		}
	}
	if err := u.saveState(); err != nil {
		return 0, err
	}
	for _, s := range said {
		u.log(s)
	}
	var others []string
	for _, h := range u.state.Holds {
		if !contains(names, h) {
			others = append(others, h)
		}
	}
	if len(others) > 0 {
		u.log("Aussi en pause : " + strings.Join(others, ", "))
	}
	return 0, nil
}

func indexOf(l []string, v string) int {
	for i, x := range l {
		if x == v {
			return i
		}
	}
	return -1
}

// Status affiche les pauses et les images en attente.
func (u *Updater) Status() {
	if len(u.state.Holds) > 0 {
		u.log("en pause : " + strings.Join(u.state.Holds, ", "))
	}
	if len(u.state.Images) == 0 {
		u.log("aucune image en attente")
	}
	refs := make([]string, 0, len(u.state.Images))
	for ref := range u.state.Images {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	for _, ref := range refs {
		rec := u.state.Images[ref]
		flags := ""
		if rec.Failed {
			flags = " [échec]"
		}
		u.log(fmt.Sprintf("%s → %s vue depuis %s%s", ref, short(rec.Digest), textutil.FmtDuration(u.now()-rec.FirstSeen), flags))
	}
}

// watchStacks : un service apparu dans une pile suivie est suivi d'office (dans le mode de la pile) et annoncé une
// seule fois. La première observation d'une pile n'annonce rien (tous ses services sont « nouveaux »). Le dernier
// emplacement de chaque pile est gardé pour la retrouver si plus aucun conteneur n'en donne l'adresse.
func (u *Updater) watchStacks(apply bool) {
	if u.stacks == nil {
		return
	}
	modes := map[string]string{}
	for _, s := range u.cfg.Services {
		modes[s.Name] = s.Mode
	}
	for _, name := range sortedKeys(u.stacks) {
		now := u.stacks[name]
		prev := u.state.Stacks[name]
		if prev != nil && len(now.Services) == 0 {
			continue // pile introuvable pendant cette vérification (signalée ailleurs) : on garde ce qu'on en savait
		}
		rec := *now
		if prev != nil && !apply {
			// observation (check) : l'emplacement est retenu, pas les services, pour que l'annonce d'un nouveau
			// service parte au premier passage qui notifie (run) au lieu d'être avalée en silence
			rec.Services = prev.Services
		}
		if prev != nil && apply {
			for _, svc := range now.Services {
				if !contains(prev.Services, svc) {
					full := name + "/" + svc
					u.alert(modes[full] == "manual", []string{"new-service:" + full}, "Nouveau service suivi : "+full,
						fmt.Sprintf("Le service %s est apparu dans la pile suivie %s : il est suivi dans le mode %s. "+
							"Pour l'écarter : ignorer = [\"%s\"] dans [%s].", svc, name, orDefault(modes[full], "notify"), svc, name), "info", "INFO pile", "info")
					u.add(secCheck, Fact{Mark: MarkInfo, Who: full, Text: "nouveau service, maintenant suivi. Mode : " + modeLabel(modes[full]),
						More: []string{"Pour ne pas le suivre, ouvrez « Services » dans les réglages :", "sudo dockbump edit " + name}})
				}
			}
		}
		u.state.Stacks[name] = &rec
	}
	for name := range u.state.Stacks {
		if _, ok := u.stacks[name]; !ok {
			delete(u.state.Stacks, name)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
