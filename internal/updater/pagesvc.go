package updater

import (
	"slices"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Instantané de la page, les faits : ce que le passage sait de chaque service suivi. pageunit.go et pageplug.go les
// mettent en phrases, pageapp.go les range par application. Rien ici ne décide ni n'applique quoi que ce soit :
// l'instantané ne fait que dire ce que les autres veilles ont trouvé.

// relRef : une release stable plus récente que la version en cours, avec ses motifs forts (hors ceux que la
// configuration écarte).
type relRef struct {
	repo   string
	r      textutil.Release
	v      textutil.Version
	strong []textutil.Hit
}

// newerReleases : les releases stables plus récentes que la version en cours, de la plus ancienne à la plus récente.
// Rien sans notes de release lues pour ce service ou sans version en cours lisible.
func (u *Updater) newerReleases(e *Eval, current string) []relRef {
	if !e.Svc.ReleaseNotes || len(e.notesRepos()) == 0 {
		return nil
	}
	cur, ok := textutil.ParseReleaseVersion(current)
	if !ok {
		return nil
	}
	var out []relRef
	seen := map[string]bool{}
	for _, repo := range e.notesRepos() {
		for _, r := range u.cachedReleases(repo) {
			v, ok := textutil.ParseReleaseVersion(r.Tag)
			if r.Draft || r.Pre || seen[r.Tag] || !ok || v[3] == 0 || v.Compare(cur) <= 0 {
				continue
			}
			seen[r.Tag] = true
			rr := relRef{repo: repo, r: r, v: v}
			for _, h := range r.Hits {
				if h.W || ignoredHit(e, h) {
					continue
				}
				rr.strong = append(rr.strong, h)
			}
			out = append(out, rr)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].v.Compare(out[j].v) < 0 })
	return out
}

// cachedReleases : les releases déjà lues par ce passage (ou un passage précédent) pour ce dépôt. La page n'interroge
// jamais GitHub elle-même pour les releases : elle dit ce que la veille a lu.
func (u *Updater) cachedReleases(repo string) []textutil.Release {
	if rec := u.state.Releases[repo]; rec != nil && rec.Ok {
		return rec.Items
	}
	return nil
}

func ignoredHit(e *Eval, h textutil.Hit) bool {
	for _, p := range e.Svc.IgnoreRE {
		if p.MatchString(h.X) || p.MatchString(h.T) {
			return true
		}
	}
	return false
}

// citedBy : pour chaque identifiant cité par un motif fort, la première release qui le cite, avec son lien.
func citedBy(rels []relRef) map[string]citation {
	list := make([]textutil.Release, len(rels))
	repoOf := map[string]string{}
	for i, rr := range rels {
		list[i] = textutil.Release{Tag: rr.r.Tag, Hits: rr.strong}
		repoOf[rr.r.Tag] = rr.repo
	}
	return citedIn(list, func(tag string) string { return page.ReleaseURL(repoOf[tag], tag) })
}

// vulnFixVersion : la version qui corrige une faille : celle de la release dont les notes la citent, à défaut la
// première version corrigée de l'avis.
func vulnFixVersion(v Vuln) string {
	if v.FixedTag != "" {
		return strings.TrimLeft(v.FixedTag, "v")
	}
	return strings.TrimLeft(v.Patched, "v")
}

// fixedUpTo : les failles que la version donnée corrige (la version qui les corrige est au plus celle-ci).
func fixedUpTo(vulns []Vuln, version string) []Vuln {
	target, ok := textutil.ParseReleaseVersion(version)
	if !ok {
		return nil
	}
	var out []Vuln
	for _, v := range vulns {
		if fix, ok := textutil.ParseReleaseVersion(vulnFixVersion(v)); ok && fix.Compare(target) <= 0 {
			out = append(out, v)
		}
	}
	return out
}

// strongWords : les motifs forts sans identifiant des releases données (« authentication bypass »), sans doublon.
func strongWords(rels []relRef, keep func(relRef) bool) []string {
	var out []string
	for _, rr := range rels {
		if !keep(rr) {
			continue
		}
		for _, h := range rr.strong {
			if h.K == "CVE" || h.K == "GHSA" {
				continue
			}
			t := external(h.T, 60)
			if t != "" && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

// Ce qui manque pour suivre les failles d'un service (pageSvc.gap).
const (
	gapVersion   = "version"        // l'image n'indique pas sa version
	gapShort     = "version-courte" // version incomplète (« 1.28 »)
	gapNoRepo    = "depot-inconnu"
	gapGuessed   = "depot-devine"
	gapAmbiguous = "depot-ambigu"
)

// pageSvc : ce que la page sait d'un service suivi.
type pageSvc struct {
	e           *Eval
	full, short string // « pile/service », nom du service Compose
	cur, to     string // version en cours, version proposée (sans « v » ; "" : inconnue)
	same        bool   // la nouvelle image porte la version déjà en cours (image reconstruite)
	tag         string // étiquette du compose
	waiting     bool   // nouvelle image à installer (une image déjà tentée sans succès n'attend rien)
	rels        []relRef
	vulns       []Vuln   // failles de la version en cours
	fixed       []Vuln   // celles que la nouvelle image corrige
	words       []string // motifs forts des notes que la nouvelle image prendra
	bump        *tagBump // version que l'étiquette du compose ne prendra jamais (nil : rien à changer)
	major       *NewerRelease
	majorTag    string // tag qui donne cette majeure ("" : inconnu)
	last        *state.JournalEntry
	gap, repo   string // ce qui manque pour un suivi complet, et le dépôt concerné
	others      []string
}

// tagBump : une version à prendre en changeant l'étiquette du compose.
type tagBump struct {
	to, url string
	tag     string   // tag à écrire dans le compose, vérifié sur le registre ("" : rien de sûr à proposer)
	major   bool     // autre version majeure
	fixed   []Vuln   // failles que cette version corrige et que l'étiquette ne corrigera pas
	words   []string // motifs forts des notes entre les deux
}

func stripV(v string) string { return strings.TrimLeft(strings.TrimSpace(v), "vV") }

// lastEvent : le dernier événement du journal pour un service (nil : aucun).
func (u *Updater) lastEvent(name string) *state.JournalEntry {
	list := u.state.JournalOf(name)
	if len(list) == 0 {
		return nil
	}
	en := list[len(list)-1]
	return &en
}

// failedEvent : le dernier événement est un échec, de la mise à jour ou de son retour.
func failedEvent(en *state.JournalEntry) bool {
	return en != nil && (en.Type == state.JournalFailed || (en.Type == state.JournalBack && en.Failed))
}

// doneRecently : le dernier événement est une mise à jour réussie, de moins de 24 h.
func (u *Updater) doneRecently(en *state.JournalEntry) bool {
	return en != nil && en.Type == state.JournalDone && u.now()-en.At <= 24*3600
}

// readyTime : l'heure à laquelle la nouvelle version sera prête ; hors auto, celle où elle a été vue.
func (u *Updater) readyTime(e *Eval) int64 {
	if !scheduled(e.Svc) {
		return e.FirstSeen
	}
	if e.Fast {
		return u.readyAt(e)
	}
	return e.FirstSeen + e.Svc.Cooldown
}

// stopped : le conteneur est arrêté (volontairement) ; un échec de mise à jour reste dit, lui.
func (s *pageSvc) stopped() bool {
	return s.e.Status == "skipped" && s.e.Kind == "stopped" && !failedEvent(s.last)
}

// pageFacts rassemble ce que le passage sait d'un service. nil : écarté d'office (pas une application suivie).
func (u *Updater) pageFacts(e *Eval) *pageSvc {
	if e.Status == "skipped" && (e.Kind == "pinned" || e.Kind == "local") {
		return nil
	}
	s := &pageSvc{e: e, full: e.Svc.Name, short: e.Svc.Service, last: u.lastEvent(e.Svc.Name)}
	if s.short == "" {
		_, s.short, _ = strings.Cut(e.Svc.Name, "/")
	}
	if e.Ref != "" {
		_, s.tag, _ = textutil.SplitRef(e.Ref)
		s.tag = textutil.CleanText(s.tag, 128)
	}
	if !isActive(e) {
		return s
	}
	loose := u.currentVersion(e, false)
	strict := u.currentVersion(e, true)
	s.waiting = e.Status == "pending" && !e.FailedBefore
	applied := e.Applied && s.last != nil && s.last.At >= u.startOfPass && !s.last.Intact
	if applied {
		// mise à jour tentée pendant cette vérification : le conteneur a été recréé avec la nouvelle image (réussie ou non), ce que
		// l'évaluation d'avant la mise à jour ne sait pas
		s.waiting = false
		loose, strict = stripV(versionIn(s.last.To, s.last.ToDigest)), ""
		if _, ok := textutil.ParseVersion(loose); ok {
			strict = loose
		}
	}
	s.cur = stripV(textutil.CleanText(loose, 40))
	if s.waiting {
		s.to = stripV(textutil.CleanText(u.remoteVersion(e, false), 40))
		if s.to != "" && s.to == s.cur {
			s.to, s.same = "", true
		}
	}
	s.gap, s.repo, s.others = u.gapOf(e, loose, strict)
	if applied { // une version tout juste installée sera évaluée au passage suivant
		return s
	}
	s.rels = u.newerReleases(e, loose)
	if repos := e.advisoryRepos(); len(repos) > 0 && strict != "" {
		s.vulns = u.vulnsOf(repos, strict, citedBy(s.rels))
	}
	if s.waiting {
		s.fixed = fixedUpTo(s.vulns, s.to)
		for _, v := range s.vulns { // corrigées d'après leur plage, sans version corrigée écrite dans l'avis
			if v.ID != "" && slices.Contains(e.SecIDs, v.ID) && !hasVuln(s.fixed, v) {
				s.fixed = append(s.fixed, v)
			}
		}
		if target, ok := textutil.ParseReleaseVersion(s.to); ok {
			s.words = strongWords(s.rels, func(r relRef) bool { return r.v.Compare(target) <= 0 })
		}
	}
	s.major = e.TagWatch.Major
	s.bump = u.tagBumpOf(s, loose)
	if s.major != nil {
		if s.bump != nil && s.bump.to == stripV(s.major.Tag) {
			s.major = nil // le changement de tag proposé la donne déjà
		} else {
			s.majorTag, _ = u.nextTag(e, s.major.Tag)
		}
	}
	return s
}

// versionIn : la version d'une entrée du journal ("" : elle n'était pas lisible, l'entrée porte l'empreinte courte).
func versionIn(version, digest string) string {
	if digest != "" && version == short(digest) {
		return ""
	}
	return version
}

func hasVuln(list []Vuln, v Vuln) bool {
	return slices.ContainsFunc(list, func(o Vuln) bool { return o.ID == v.ID && o.CVE == v.CVE })
}

// vulnsWithout : les failles de list qui ne sont pas dans out.
func vulnsWithout(list, out []Vuln) []Vuln {
	var left []Vuln
	for _, v := range list {
		if !hasVuln(out, v) {
			left = append(left, v)
		}
	}
	return left
}

// tagBumpOf : la version à prendre en changeant l'étiquette du compose. Étiquette complète dépassée ; ou étiquette N ou X.Y
// dont une faille n'est corrigée que hors de la branche qu'elle suit ; ou majeure dont les notes annoncent un correctif.
func (u *Updater) tagBumpOf(s *pageSvc, current string) *tagBump {
	cur, ok := textutil.ParseReleaseVersion(current)
	if !ok || !s.e.fastAllowed() { // un dépôt deviné pourrait annoncer le contraire de la vérité
		return nil
	}
	from := cur // version que l'étiquette donne, ou donnera
	if v, ok := textutil.ParseReleaseVersion(s.to); ok && s.waiting {
		from = v
	}
	left := vulnsWithout(s.vulns, s.fixed)
	bump := func(to, url string) *tagBump {
		b := &tagBump{to: stripV(to), fixed: fixedUpTo(left, to)}
		if page.ValidReleaseURL(url) {
			b.url = url
		}
		if v, ok := textutil.ParseReleaseVersion(to); ok {
			b.major = v[0] != cur[0]
			b.words = strongWords(s.rels, func(r relRef) bool { return r.v.Compare(from) > 0 && r.v.Compare(v) <= 0 })
		}
		return b
	}
	// withTag complète avec le tag à écrire : il peut donner une version plus récente que celle qui suffisait (« 9 » donne la 9.2)
	withTag := func(b *tagBump) *tagBump {
		tag, version := u.nextTag(s.e, b.to)
		if tag == "" {
			return b
		}
		if version != b.to {
			b = bump(version, u.releaseLink(s.e, version))
		}
		b.tag = tag
		return b
	}
	if st := s.e.TagWatch.Stale; st != nil {
		b := bump(st.Tag, st.URL)
		if b.major { // la dernière de la même majeure suffit, si elle corrige autant de failles
			for _, r := range slices.Backward(s.rels) {
				if r.v[0] != cur[0] || r.v.Compare(from) <= 0 {
					continue
				}
				if near := bump(r.r.Tag, page.ReleaseURL(r.repo, r.r.Tag)); len(near.fixed) == len(b.fixed) {
					s.major = st
					return withTag(near)
				}
				break
			}
		}
		return withTag(b)
	}
	form := registry.TagForm(s.tag)
	if form != registry.TagMinor && form != registry.TagMajor {
		return nil
	}
	need, needed := cur, ""
	for _, v := range left {
		ver := vulnFixVersion(v)
		fix, ok := textutil.ParseReleaseVersion(ver)
		if !ok || (fix[0] == cur[0] && (form == registry.TagMajor || fix[1] == cur[1])) {
			continue // corrigée dans la branche suivie : l'étiquette la prendra
		}
		if fix.Compare(need) > 0 {
			need, needed = fix, ver
		}
	}
	if needed != "" {
		return withTag(bump(needed, u.releaseLink(s.e, needed)))
	}
	if m := s.e.TagWatch.Major; m != nil && len(left) == 0 {
		words := strongWords(s.rels, func(r relRef) bool { return r.v[0] > cur[0] })
		if b := bump(m.Tag, m.URL); len(words) > 0 {
			b.words = words
			b.tag, _ = u.nextTag(s.e, m.Tag)
			return b
		}
	}
	return nil
}

// gapOf : ce qui empêche ou limite le suivi des failles d'un service actif : version introuvable ou incomplète, dépôt absent,
// ambigu ou deviné. Même règle que la vue (viewWatch).
func (u *Updater) gapOf(e *Eval, loose, strict string) (gap, repo string, others []string) {
	if e.OldImageID == "" {
		return
	}
	advisories := len(e.advisoryRepos()) > 0
	notes := e.Svc.ReleaseNotes && len(e.notesRepos()) > 0
	if advisories || notes {
		switch {
		case loose == "":
			return gapVersion, "", nil
		case advisories && strict == "":
			return gapShort, "", nil
		}
	}
	if len(e.Svc.Advisories) > 0 {
		return
	}
	r := u.state.Repos[e.Svc.Name]
	switch {
	case r == nil:
	case r.Repo == "":
		return gapNoRepo, "", nil
	case len(r.Others) > 0:
		return gapAmbiguous, r.Repo, r.Others
	case r.Level != "certain":
		return gapGuessed, r.Repo, nil
	}
	return
}
