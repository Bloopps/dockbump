package updater

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// tri : verdict à trois valeurs (vrai, faux, impossible à dire).
type tri int

const (
	triFalse tri = iota
	triTrue
	triUnknown
)

// affects dit si l'avis touche la version ; triUnknown si on ne peut pas conclure (plage illisible).
func affects(a textutil.Advisory, version string) tri {
	if len(a.Ranges) == 0 {
		return triUnknown
	}
	verdict := triFalse
	for _, rng := range a.Ranges {
		ok, err := textutil.InRange(version, rng)
		if err != nil {
			verdict = triUnknown
			continue
		}
		if ok {
			return triTrue
		}
	}
	return verdict
}

// flush envoie UN message pour tout ce que le passage a à dire (rien s'il n'y a rien).
func (u *Updater) flush() {
	rep := u.report
	u.report = notify.NewReport()
	if rep.Empty() {
		return
	}
	if !u.run.DryRun() && !u.notifier.Ready() {
		u.pendingKeys, u.pendingReady = nil, nil
		return // rien d'annoncé sans adresse : tout partira au premier passage après set-webhook
	}
	keys, ready := u.pendingKeys, u.pendingReady
	u.pendingKeys, u.pendingReady = nil, nil
	if !u.notifier.Send(rep.Title(), rep.Render(u.cfg.Settings.NotifyFormat == notify.FormatDiscord, notify.Budget(u.cfg.Settings.NotifyFormat)), rep.Level()) {
		return // envoi échoué : rien n'est marqué « signalé », le prochain passage renverra ces alertes
	}
	now := u.now()
	for _, k := range keys {
		u.state.Alerts[k] = now
	}
	for _, ref := range ready {
		if rec := u.state.Get(ref); rec != nil {
			rec.Notified = true
			u.state.Put(ref, rec)
		}
	}
}

// alerted dit si l'alerte est déjà signalée (dans l'état, ou dans le rapport en cours d'envoi).
func (u *Updater) alerted(key string) bool {
	if _, ok := u.state.Alerts[key]; ok {
		return true
	}
	for _, k := range u.pendingKeys {
		if k == key {
			return true
		}
	}
	return false
}

// quiet : « ne rien faire » (mode manual) : le service n'est jamais annoncé.
func quiet(svc *config.Service) bool { return svc != nil && svc.Mode == "manual" }

// quietPlugins : comme quiet, sauf si le propriétaire a écrit un mode pour les plugins de ce Traefik.
func quietPlugins(svc *config.Service) bool { return quiet(svc) && svc.PluginsMode == "" }

// alert journalise, puis signale une seule fois par clé (plusieurs clés : une ligne pour le lot) dans le rapport. muted :
// journalisé seulement, et pas retenu comme annoncé (l'annonce part si le service change de mode).
func (u *Updater) alert(muted bool, keys []string, title, text, level, label, kind string) {
	u.log(fmt.Sprintf("  %s : %s : %s", label, title, text))
	if !u.alertsOn || muted {
		return
	}
	known := true
	for _, k := range keys {
		if !u.alerted(k) {
			known = false
		}
	}
	if known {
		return
	}
	u.pendingKeys = append(u.pendingKeys, keys...) // inscrites dans l'état seulement si l'envoi réussit (flush)
	u.report.Add(kind, title, text, level)
}

func (u *Updater) secAlert(svc *config.Service, key, title, text, level string) {
	u.alert(quiet(svc), []string{key}, title, text, level, "Sécurité", "secu")
}

// recentAdvisories : avis récents, non retirés, de sévérité suffisante, pour les dépôts donnés.
func (u *Updater) recentAdvisories(svc *config.Service, repos []string) []textutil.Advisory {
	now := u.now()
	var items []textutil.Advisory
	for _, repo := range repos {
		items = append(items, u.advisories(repo)...)
	}
	var out []textutil.Advisory
	for _, a := range items {
		if !a.Withdrawn && now-a.Pub <= u.cfg.Settings.AdvisoryLookback && textutil.SevRank(a.Sev) >= textutil.SevRank(svc.MinSeverity) {
			out = append(out, a)
		}
	}
	return out
}

// notesLine complète une alerte d'avis avec la release dont la note cite le même avis (GHSA ou CVE), s'il y en a une.
func (u *Updater) notesLine(svc *config.Service, advisories []textutil.Advisory) string {
	index := u.notes[svc.Name]
	var found [][2]string
	for _, a := range advisories {
		for _, key := range []string{a.ID, a.CVE} {
			if key == "" {
				continue
			}
			if hit, ok := index[strings.ToLower(key)]; ok {
				found = append(found, hit)
				break
			}
		}
	}
	if len(found) == 0 {
		return ""
	}
	var uniq [][2]string
	for _, f := range found {
		if !slices.Contains(uniq, f) {
			uniq = append(uniq, f)
		}
	}
	if len(uniq) > 3 {
		uniq = uniq[:3]
	}
	parts := make([]string, len(uniq))
	for i, f := range uniq {
		parts[i] = f[0] + " " + f[1]
	}
	return "\nNotes de version qui en parlent : " + strings.Join(parts, ", ") + "."
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// doubt : ce qu'un message ajoute quand le dépôt n'est pas sûr. L'image peut venir d'un autre projet, aux numéros sans rapport.
func doubt(e *Eval) string {
	return "Ces failles sont publiées par " + e.Repo + ", dépôt GitHub à confirmer : elles ne concernent peut-être pas cette application."
}

// tagGives dit si l'étiquette du compose donnera d'elle-même la version fix : « 8 » suit toute la majeure, « 8.1 » sa branche,
// « 8.1.10 » rien d'autre qu'elle-même. Une étiquette flottante (« latest ») prend tout.
func tagGives(tag string, cur, fix textutil.Version) bool {
	switch registry.TagForm(tag) {
	case registry.TagFull:
		return false
	case registry.TagMinor:
		return fix[0] == cur[0] && fix[1] == cur[1]
	case registry.TagMajor:
		return fix[0] == cur[0]
	}
	return true
}

// fixElsewhere : la phrase qui dit que le correctif existe, mais dans une version que l'étiquette du compose ne donnera jamais.
// "" si elle la donnera (il n'y a qu'à attendre) ou si aucun correctif n'est connu.
func (u *Updater) fixElsewhere(e *Eval, affecting []textutil.Advisory, current string) string {
	cur, ok := textutil.ParseReleaseVersion(current)
	if !ok {
		return ""
	}
	_, tag, _ := textutil.SplitRef(e.Ref)
	var fixes []textutil.Version
	need, shown := cur, ""
	for _, a := range affecting {
		ver := a.PatchedFor(current)
		for _, key := range []string{a.CVE, a.ID} { // la release dont les notes citent l'avis, comme sur la page
			if hit, ok := u.notes[e.Svc.Name][strings.ToLower(key)]; ok && key != "" {
				ver = hit[0]
			}
		}
		fix, ok := textutil.ParseReleaseVersion(ver)
		if !ok || fix.Compare(cur) <= 0 {
			continue
		}
		fixes = append(fixes, fix)
		if !tagGives(tag, cur, fix) && fix.Compare(need) > 0 {
			need, shown = fix, stripV(ver)
		}
	}
	if shown == "" {
		return ""
	}
	fixed := 0
	for _, f := range fixes {
		if f.Compare(need) <= 0 {
			fixed++
		}
	}
	what := "Correctif publié"
	if fixed < len(affecting) {
		what = fmt.Sprintf("Correctif publié pour %d failles sur %d", fixed, len(affecting))
		if fixed == 1 {
			what = fmt.Sprintf("Correctif publié pour 1 faille sur %d", len(affecting))
		}
	}
	major := ""
	if need[0] != cur[0] {
		major = " (version majeure)"
	}
	return what + " dans la version " + shown + major + ", que le tag « " + textutil.CleanText(tag, 128) + " » ne donnera pas : à changer dans le fichier compose"
}

func (u *Updater) securityPass(evals []*Eval, allowPull bool) {
	now := u.now()
	for _, e := range evals {
		svc := e.Svc
		if len(e.advisoryRepos()) == 0 || (e.Status != "pending" && e.Status != "uptodate") || e.OldImageID == "" {
			continue
		}
		recent := u.recentAdvisories(svc, e.advisoryRepos())
		if len(recent) == 0 {
			continue
		}
		current := u.currentVersion(e, true)
		if current == "" {
			a := recent[0]
			u.secAlert(svc, "inconnue:"+svc.Name+":"+a.ID, "Faille de sécurité publiée : "+svc.Name,
				fmt.Sprintf("%s (%s) : %s\nLa version installée est inconnue. Vérifiez si elle est concernée.",
					a.ID, orDefault(a.Sev, "gravité inconnue"), a.Summary)+u.notesLine(svc, []textutil.Advisory{a}), "warn")
			u.add(secRead, Fact{Mark: MarkSec, Who: svc.Name, Text: "faille publiée : " + advisoryIDs([]textutil.Advisory{a}) + ". Version installée inconnue : vérifiez si elle est touchée",
				More: append([]string{external(a.Summary, 120)}, u.advisoryLinks(svc.Name, []textutil.Advisory{a})...)})
			continue
		}
		var affecting, unsure []textutil.Advisory
		for _, a := range recent {
			switch affects(a, current) {
			case triTrue:
				affecting = append(affecting, a)
			case triUnknown:
				unsure = append(unsure, a)
			}
		}
		for _, a := range unsure {
			u.secAlert(svc, "plage:"+svc.Name+":"+a.ID, "Faille de sécurité à vérifier : "+svc.Name,
				fmt.Sprintf("%s : %s\nLes versions concernées sont illisibles. Comparez-les à la version installée : %s.", a.ID, a.Summary, current)+
					u.notesLine(svc, []textutil.Advisory{a}), "warn")
			u.add(secRead, Fact{Mark: MarkSec, Who: svc.Name, Text: "faille publiée : " + advisoryIDs([]textutil.Advisory{a}) + ". Versions touchées illisibles, à comparer à la version installée (" + current + ")",
				More: append([]string{external(a.Summary, 120)}, u.advisoryLinks(svc.Name, []textutil.Advisory{a})...)})
		}
		if len(affecting) == 0 {
			continue
		}
		parts := make([]string, len(affecting))
		for i, a := range affecting {
			cve := ""
			if a.CVE != "" {
				cve = " / " + a.CVE
			}
			parts[i] = fmt.Sprintf("%s%s (%s)", a.ID, cve, orDefault(a.Sev, "?"))
		}
		names := strings.Join(parts, ", ")
		body := names + ".\n" // début des messages
		if !e.fastAllowed() {
			body += doubt(e) + "\n"
		}
		// say : la ligne de la vue. Dépôt pas sûr : les failles sont peut-être celles d'un autre projet, elles sont à vérifier.
		say := func(rest string, more ...string) {
			sec, f := secRead, Fact{Mark: MarkSec, Who: svc.Name, Text: current + " est touchée par " + advisoryIDs(affecting) + rest}
			if !e.fastAllowed() {
				sec, f.Mark = secCheck, MarkGuess
				f.Text = current + " est peut-être touchée par " + advisoryIDs(affecting) + ", d'après " + e.Repo + ", dépôt GitHub à confirmer" + rest
			}
			f.More = append(more, u.advisoryLinks(svc.Name, affecting)...)
			u.add(sec, f)
		}
		if e.Status == "uptodate" && !e.fastAllowed() {
			app, _, _ := strings.Cut(svc.Name, "/")
			u.secAlert(svc, fmt.Sprintf("a-confirmer:%s:%s:%s", svc.Name, current, affecting[0].ID), "Faille de sécurité à vérifier : "+svc.Name+" "+current,
				body+"Pour indiquer le bon dépôt : `sudo dockbump edit "+app+"`, puis « Réglages avancés » et « Dépôt GitHub »."+u.notesLine(svc, affecting), "warn")
			say("")
			continue
		}
		if e.Status == "uptodate" {
			title, key, text := "Faille de sécurité sans correctif : ", "sans-correctif", "Aucune image corrigée n'est encore disponible"
			after := ". dockbump vous préviendra dès sa publication."
			if other := u.fixElsewhere(e, affecting, current); other != "" {
				title, key, text, after = "Faille de sécurité, tag à changer : ", "tag-a-changer", other, "."
			}
			u.secAlert(svc, fmt.Sprintf("%s:%s:%s:%s", key, svc.Name, current, affecting[0].ID), title+svc.Name+" "+current,
				body+text+after+u.notesLine(svc, affecting), "error")
			say(". " + text)
			continue
		}
		if !allowPull {
			u.log(fmt.Sprintf("  %s: la version installée (%s) est concernée par %s. La nouvelle version sera examinée à la prochaine vérification", svc.Name, current, names))
			say(". La nouvelle image sera analysée à la prochaine vérification automatique")
			continue
		}
		candidate := u.candidateVersion(e)
		if candidate == "" {
			u.secAlert(svc, fmt.Sprintf("candidate-inconnue:%s:%s:%s", svc.Name, e.Remote, affecting[0].ID),
				fmt.Sprintf("Faille de sécurité à vérifier : %s %s", svc.Name, current),
				fmt.Sprintf("%sUne nouvelle image est disponible, mais sa version est inconnue : le délai normal s'applique.\nPour l'installer maintenant : `sudo dockbump now %s --yes`", body, svc.Name)+
					u.notesLine(svc, affecting), "error")
			say(". Version de la nouvelle image inconnue : le délai normal s'applique", "sudo dockbump now "+svc.Name+" --yes")
			continue
		}
		if candidate == "(simulation)" {
			u.log(fmt.Sprintf("  %s : Simulation, la nouvelle image serait téléchargée pour lire sa version", svc.Name))
			continue
		}
		var fixed []textutil.Advisory
		for _, a := range affecting {
			if affects(a, candidate) == triFalse {
				fixed = append(fixed, a)
			}
		}
		if len(fixed) == 0 {
			u.secAlert(svc, fmt.Sprintf("candidate-touchee:%s:%s:%s", svc.Name, e.Remote, affecting[0].ID),
				"Faille de sécurité non corrigée par la nouvelle version : "+svc.Name,
				fmt.Sprintf("%sLa correction n'est pas confirmée dans la nouvelle version (%s) : le délai normal s'applique.", body, candidate)+
					u.notesLine(svc, affecting), "warn")
			say(". La nouvelle version (" + candidate + ") ne la corrige pas : le délai normal s'applique")
			continue
		}
		e.Fast, e.SecVersion = true, candidate
		e.SecIDs = nil
		var adv int64
		fixedParts := make([]string, len(fixed))
		for i, a := range fixed {
			e.SecIDs = append(e.SecIDs, a.ID)
			if i == 0 || a.Pub > adv {
				adv = a.Pub
			}
			if a.Sev == "critical" {
				e.Urgent = true
			}
			fixedParts[i] = fmt.Sprintf("%s (%s)", a.ID, orDefault(a.Sev, "?"))
		}
		e.AdvPub = adv
		fixedNames := strings.Join(fixedParts, ", ")
		if svc.SecurityPolicy == "fast" && svc.Mode == "auto" && e.fastAllowed() {
			if !e.FailedBefore && now >= u.readyAt(e) {
				e.Eligible = true
			}
			u.secAlert(svc, fmt.Sprintf("correctif:%s:%s", svc.Name, e.Remote), "Correctif de sécurité détecté : "+svc.Name,
				fmt.Sprintf("%s corrigé dans %s (version installée : %s).\nInstallation accélérée : délai réduit à %s.", fixedNames, candidate, current,
					textutil.FmtDuration(svc.SecurityCooldown))+u.notesLine(svc, fixed), "warn")
			u.add(secRead, Fact{Mark: MarkSec, Who: svc.Name, Text: advisoryIDs(fixed) + " corrigé dans " + candidate + " (version installée : " + current + "). Délai réduit à " + textutil.FmtDuration(svc.SecurityCooldown),
				More: u.advisoryLinks(svc.Name, fixed)})
		} else {
			why := "le délai réduit est désactivé dans vos réglages"
			switch {
			case svc.Mode != "auto":
				why = "mode " + modeLabel(svc.Mode)
			case !e.fastAllowed():
				why = "dépôt GitHub " + e.Repo + " à confirmer"
			}
			u.secAlert(svc, fmt.Sprintf("correctif:%s:%s", svc.Name, e.Remote), "Correctif de sécurité disponible : "+svc.Name,
				fmt.Sprintf("%s corrigé dans %s (version installée : %s).\nPas d'installation automatique : %s.\nPour l'installer : `sudo dockbump now %s --yes`",
					fixedNames, candidate, current, why, svc.Name)+u.notesLine(svc, fixed), "warn")
			u.add(secRead, Fact{Mark: MarkSec, Who: svc.Name, Text: advisoryIDs(fixed) + " corrigé dans " + candidate + " (version installée : " + current + "). Pas d'installation automatique : " + why,
				More: append([]string{"sudo dockbump now " + svc.Name + " --yes"}, u.advisoryLinks(svc.Name, fixed)...)})
		}
	}
}

// candidateVersion : version de l'image candidate. D'abord sans rien télécharger (nom de l'étiquette, empreinte sur
// le registre) ; sinon on la télécharge (sans l'exécuter) pour lire ses étiquettes.
func (u *Updater) candidateVersion(e *Eval) string {
	if v := u.remoteVersion(e, true); v != "" {
		return v
	}
	repo, _, _ := textutil.SplitRef(e.Ref)
	target := repo + "@" + e.Remote
	r := u.mutate(1800*time.Second, "docker", "pull", target)
	if u.run.DryRun() {
		return "(simulation)"
	}
	if r.RC != 0 {
		return ""
	}
	return u.versionOf(target)
}

// ── veille des notes de release (ALERTES SEULEMENT) ─────────────────────────
// Une note de release est un texte non fiable : elle ne touche jamais au délai, à l'éligibilité ni à la fenêtre.

// external : texte venu d'une note, nettoyé, borné, et sans mention possible (« @ » neutralisé).
func external(value string, limit int) string {
	return strings.ReplaceAll(textutil.CleanText(value, limit), "@", "@"+string(rune(0x200b)))
}

type releaseItem struct {
	tag, url     string
	strong, weak []textutil.Hit
}

type scanEntry struct {
	svc   *config.Service
	adv   []string // dépôts des avis du service (pour écarter les notes qui ne citent que des avis connus)
	shown string
	items []releaseItem
	// fixedTag : étiquette de version complète alors qu'une release plus récente existe (« 1.32.0 ») ; "" sinon
	fixedTag string
}

// releaseScan lit les releases plus récentes que la version en cours. N'envoie que l'alerte « version illisible » ;
// indexe les avis (GHSA / CVE) cités par les notes, pour compléter les alertes de sécurité.
func (u *Updater) releaseScan(evals []*Eval) []scanEntry {
	u.notes = map[string]map[string][2]string{}
	var scan []scanEntry
	for _, e := range evals {
		svc := e.Svc
		if !svc.ReleaseNotes || len(e.notesRepos()) == 0 || (e.Status != "pending" && e.Status != "uptodate") || e.OldImageID == "" {
			continue
		}
		current := u.currentVersion(e, false)
		cur, ok := textutil.ParseReleaseVersion(current)
		if !ok {
			u.alert(quiet(svc), []string{"release-version:" + svc.Name}, "Notes de version non lues : "+svc.Name,
				"La version installée est inconnue : dockbump ne peut pas savoir quelles notes lire.", "info", releaseLabel, "info")
			continue
		}
		type newer struct {
			v    textutil.Version
			repo string
			r    textutil.Release
		}
		var found []newer
		seen := map[string]bool{}
		for _, repo := range e.notesRepos() {
			for _, r := range u.releases(repo) {
				v, ok := textutil.ParseReleaseVersion(r.Tag)
				if r.Draft || r.Pre || seen[r.Tag] || !ok || v[3] == 0 || v.Compare(cur) <= 0 {
					continue
				}
				seen[r.Tag] = true
				found = append(found, newer{v, repo, r})
			}
		}
		sort.SliceStable(found, func(i, j int) bool { return found[i].v.Compare(found[j].v) < 0 })
		var items []releaseItem
		for _, n := range found {
			var hits []textutil.Hit
			for _, h := range n.r.Hits {
				ignored := false
				for _, p := range svc.IgnoreRE {
					if p.MatchString(h.X) || p.MatchString(h.T) {
						ignored = true
						break
					}
				}
				if !ignored {
					hits = append(hits, h)
				}
			}
			url := fmt.Sprintf("https://github.com/%s/releases/tag/%s", n.repo, n.r.Tag)
			it := releaseItem{tag: n.r.Tag, url: url}
			for _, h := range hits {
				if h.W {
					it.weak = append(it.weak, h)
				} else {
					it.strong = append(it.strong, h)
				}
			}
			items = append(items, it)
			for _, h := range it.strong {
				if h.K == "CVE" || h.K == "GHSA" {
					if u.notes[svc.Name] == nil {
						u.notes[svc.Name] = map[string][2]string{}
					}
					key := strings.ToLower(h.T)
					if _, dup := u.notes[svc.Name][key]; !dup {
						u.notes[svc.Name][key] = [2]string{n.r.Tag, url}
					}
				}
			}
		}
		scan = append(scan, scanEntry{svc, e.advisoryRepos(), strings.TrimLeft(current, "v"), items, fixedTag(e)})
	}
	return scan
}

// releaseAlerts : alertes de notes de release. Une note qui ne cite QUE des avis déjà connus du service (GHSA / CVE
// d'un avis récent) n'a pas d'alerte à elle : l'alerte de l'avis la complète avec le lien de la release.
func (u *Updater) releaseAlerts(scan []scanEntry) {
	var later []func() // signaux faibles : après les failles de tous les services
	defer func() {
		for _, f := range later {
			f()
		}
	}()
	for _, s := range scan {
		svc := s.svc
		covered := map[string]textutil.Advisory{}
		for _, a := range u.recentAdvisories(svc, s.adv) {
			covered[strings.ToLower(a.ID)] = a
			if a.CVE != "" {
				covered[strings.ToLower(a.CVE)] = a
			}
		}
		type weakRef struct{ tag, url string }
		var weak []weakRef
		var fresh []freshNote                                        // releases pas encore annoncées : une seule alerte par service
		var strongTags, strongIDs, strongWords, strongLinks []string // pour la vue : une ligne par service
		for _, it := range s.items {
			if len(it.strong) > 0 {
				var known, rest []textutil.Hit
				for _, h := range it.strong {
					if _, ok := covered[strings.ToLower(h.T)]; ok && (h.K == "CVE" || h.K == "GHSA") {
						known = append(known, h)
					}
				}
				for _, h := range it.strong {
					if !slices.Contains(known, h) {
						rest = append(rest, h)
					}
				}
				var ids []string
				for _, h := range known {
					id := covered[strings.ToLower(h.T)].ID
					if !slices.Contains(ids, id) {
						ids = append(ids, id)
					}
				}
				idsText := strings.Join(ids, ", ")
				if len(rest) == 0 {
					u.log(fmt.Sprintf("  notes de release %s: %s ne cite que l'avis %s, déjà suivi", svc.Name, it.tag, idsText))
					continue
				}
				var motifs []string
				for i, h := range rest {
					if i == 12 {
						break
					}
					m := external(h.T, 60)
					if !slices.Contains(motifs, m) {
						motifs = append(motifs, m)
					}
				}
				text := fmt.Sprintf("Points relevés : %s\nExtrait : « %s »\nLien : %s\n", strings.Join(motifs, ", "), external(rest[0].X, 160), it.url)
				if len(known) > 0 {
					text += fmt.Sprintf("Déjà signalé : %s.\n", idsText)
				}
				if key := fmt.Sprintf("release:%s:%s", svc.Name, it.tag); !u.alertsOn || !u.alerted(key) {
					fresh = append(fresh, freshNote{key, it.tag, it.url, text, rest})
				}
				strongTags = append(strongTags, strings.TrimLeft(external(it.tag, 40), "v"))
				strongLinks = append(strongLinks, it.url)
				for _, h := range rest {
					t := external(h.T, 60)
					switch {
					case h.K == "CVE" || h.K == "GHSA":
						if !slices.Contains(strongIDs, t) {
							strongIDs = append(strongIDs, t)
						}
					case !slices.Contains(strongWords, "« "+t+" »"):
						strongWords = append(strongWords, "« "+t+" »")
					}
				}
			} else if len(it.weak) > 0 {
				if !u.alertsOn || !u.alerted(fmt.Sprintf("release-info:%s:%s", svc.Name, it.tag)) {
					weak = append(weak, weakRef{it.tag, it.url})
				}
			}
		}
		u.noteAlert(s, fresh)
		if len(weak) > 0 {
			var lines []string
			for _, w := range weak[max(0, len(weak)-3):] { // les plus récentes : le reste est dans check
				lines = append(lines, fmt.Sprintf("- %s : %s", w.tag, w.url))
			}
			if len(weak) > 3 {
				lines = append(lines, "… et "+others(len(weak)-3))
			}
			keys := make([]string, len(weak))
			for i, w := range weak {
				keys[i] = fmt.Sprintf("release-info:%s:%s", svc.Name, w.tag)
			}
			later = append(later, func() {
				u.alert(quiet(svc), keys, fmt.Sprintf("À lire : %s %s", svc.Name, s.shown),
					"La sécurité est mentionnée, sans faille identifiée :\n"+strings.Join(lines, "\n"), "info", releaseLabel, "notes")
			})
		}
		u.viewNotes(svc.Name, s.shown, strongTags, strongIDs, strongWords, strongLinks)
		if len(weak) > 0 {
			var tags, links []string
			for _, w := range weak {
				tags = append(tags, strings.TrimLeft(external(w.tag, 40), "v"))
				links = append(links, w.url)
			}
			verb := " mentionne"
			if len(tags) > 1 {
				verb = " mentionnent"
			}
			u.add(secRead, Fact{Mark: MarkWeak, Who: svc.Name, Text: joinCapped(tags, 4) + verb + " la sécurité, sans faille identifiée", More: capped(links, 3)})
		}
	}
}

// freshNote : une release qui cite une faille ou un correctif, pas encore annoncée.
type freshNote struct {
	key, tag, url, text string
	hits                []textutil.Hit
}

// noteAlert annonce les notes à lire d'un service en UNE alerte. Une seule release : ses motifs, un extrait et son lien.
// Plusieurs (un service en retard) : ce qu'elles corrigent, et le lien de la plus récente.
func (u *Updater) noteAlert(s scanEntry, fresh []freshNote) {
	if len(fresh) == 0 {
		return
	}
	svc, last := s.svc, fresh[len(fresh)-1]
	title := fmt.Sprintf("À lire : %s %s → %s", svc.Name, s.shown, last.tag)
	text := last.text
	keys := make([]string, len(fresh))
	if len(fresh) > 1 {
		title += fmt.Sprintf(" (%d versions)", len(fresh))
		var ids, words []string
		for _, n := range fresh {
			for _, h := range n.hits {
				t := external(h.T, 60)
				switch {
				case (h.K == "CVE" || h.K == "GHSA") && !slices.Contains(ids, t):
					ids = append(ids, t)
				case h.K != "CVE" && h.K != "GHSA" && !slices.Contains(words, t):
					words = append(words, t)
				}
			}
		}
		text = ""
		if len(ids) > 0 {
			text += fmt.Sprintf("%d %s : %s\n", len(ids), map[bool]string{true: "faille corrigée", false: "failles corrigées"}[len(ids) == 1], joinCapped(ids, 3))
		}
		if len(words) > 0 {
			text += "Points relevés : " + joinCapped(words, 5) + "\n"
		}
		text += "Lien : " + last.url + "\n"
	}
	for i, n := range fresh {
		keys[i] = n.key
	}
	if s.fixedTag != "" {
		text += "Pour mettre à jour, changez le tag « " + s.fixedTag + " » dans le fichier compose.\n"
	}
	u.alert(quiet(svc), keys, title, text, "warn", releaseLabel, "notes")
}
