package updater

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Instantané de la page, les phrases : chaque service suivi devient une unité (nature, versions, phrase, lignes de fiche,
// actions). pageplug.go fait de même pour les plugins Traefik ; pageapp.go réunit les unités d'une application.

// composer : ce qui est commun à toutes les phrases d'un instantané.
type composer struct {
	u      *Updater
	common modeKey // réglage le plus courant : seul un réglage différent est dit dans une fiche
	runs   bool    // le passage automatique installe (faux : il ne fait que vérifier, aucune installation n'est annoncée)
	pace
}

// unit : un service (ou plusieurs qui disent exactement la même chose), ou un plugin.
type unit struct {
	name  string
	svcs  []*pageSvc
	plug  *pagePlugin
	kind  string // nature montrée dans la fiche
	grade string // ce que l'unité pèse dans l'application ("" : kind)
	ver   page.Ver
	say   [][]page.Part
	halt  [][]page.Part // la même phrase quand l'outil ne tourne plus (nil : inchangée)
	line  [][]page.Part // plugin : sa phrase dans la fiche, quand say n'en dit rien ; idle : la même quand l'outil ne tourne plus
	idle  [][]page.Part
	rows  []page.Row
	inst  *install // nouvelle version (nil : aucune)
	image *install // nouvelle image à installer avec `now` (nil : aucune), même quand la phrase dit autre chose
	flaws []Vuln   // failles que la nouvelle version corrige, ou celles qui attendent un correctif (open)
	words bool     // correctif annoncé par les notes seulement
	open  bool     // failles sans rien à installer
	todo  bool     // une action attend le propriétaire
	back  bool     // l'échec est celui d'un retour en arrière
	block bool     // installation bloquée, sans rien à faire pour l'instant
	many  int      // issues depuis une installation (-1 : trop pour être comptées)
	done  int64    // heure d'une mise à jour réussie de moins de 24 h
	fixed int      // failles qu'elle a corrigées
	seen  int64    // hors auto : depuis quand la version est disponible
	// saysMajor : la phrase annonce déjà la version majeure et sa date
	saysMajor bool
	stamp     []string // ce qui distingue cette annonce de la précédente (signature)
}

// kindOf : la nature que l'unité donne à l'application ; rank : son rang (0 : le plus pressant).
func (n *unit) kindOf() string { return orDefault(n.grade, n.kind) }
func (n *unit) rank() int      { return page.Rank[n.kindOf()] }

// loud : l'unité a quelque chose à dire sur la ligne de l'application.
func (n *unit) loud() bool { return n.kind != page.KindOK || len(n.say) > 0 }

// fixes : la nouvelle version corrige au moins une faille.
func (n *unit) fixes() bool { return n.inst != nil && !n.open && (len(n.flaws) > 0 || n.words) }

// install : une nouvelle version à installer, par l'outil (auto) ou à la main.
type install struct {
	auto   bool
	at     int64  // heure de la vérification qui l'installera ; à défaut, fin du délai ou début de la fenêtre horaire (0 : à la prochaine)
	window string // « 02:00 et 05:00 » : installée dans la fenêtre horaire
	byHand string // étiquette ou version à changer à la main : ce que la ligne en dit
}

// ── morceaux de phrase ──────────────────────────────────────────────────────

func text(t string) page.Part               { return page.Part{K: page.PartText, T: t} }
func red(t string) page.Part                { return page.Part{K: page.PartRed, T: t} }
func amber(t string) page.Part              { return page.Part{K: page.PartAmber, T: t} }
func green(t string) page.Part              { return page.Part{K: page.PartGreen, T: t} }
func tagPart(t string) page.Part            { return page.Part{K: page.PartTag, T: t} }
func livePart(k string, at int64) page.Part { return page.Part{K: k, At: at} }

func linkPart(t, url string) []page.Part {
	if url == "" {
		return nil
	}
	return []page.Part{{K: page.PartLink, T: t, URL: url}}
}

func frag(parts ...page.Part) []page.Part    { return parts }
func say(frags ...[]page.Part) [][]page.Part { return frags }

// some : « 1 faille », « 3 failles ».
func some(n int, one, many string) string {
	if n > 1 {
		return fmt.Sprintf("%d %s", n, many)
	}
	return fmt.Sprintf("%d %s", n, one)
}

// plural : le mot seul, au bon nombre.
func plural(n int, one, many string) string {
	if n > 1 {
		return many
	}
	return one
}

func graveCount(vulns []Vuln) int {
	n := 0
	for _, v := range vulns {
		if s := sevOf(v.Sev); s == page.SevCritical || s == page.SevHigh {
			n++
		}
	}
	return n
}

var sevWord = map[string]string{page.SevCritical: "critique", page.SevHigh: "grave", page.SevMedium: "moyenne", page.SevLow: "faible"}

// flawWords : « 8 failles, dont 2 graves », « 1 faille moyenne » ; where : « dans redis » ("" : l'application elle-même).
func flawWords(vulns []Vuln, where string) []page.Part {
	n, grave := len(vulns), graveCount(vulns)
	w := some(n, "faille", "failles")
	if where != "" {
		where = " " + where
	}
	var out []page.Part
	switch {
	case grave > 0 && grave == n:
		out = frag(flawPart(red(w + " " + plural(n, "grave", "graves"))))
	case grave > 0:
		return frag(flawPart(text(w+where+", ")), flawPart(red("dont "+some(grave, "grave", "graves"))))
	case n == 1 && sevWord[sevOf(vulns[0].Sev)] != "":
		out = frag(flawPart(text(w + " " + sevWord[sevOf(vulns[0].Sev)])))
	default:
		out = frag(flawPart(text(w)))
	}
	if where != "" {
		out = append(out, text(where))
	}
	return out
}

// flawPart : ces mots annoncent des failles que la fiche connaît ; la page en fait un bouton qui ouvre leur liste.
func flawPart(p page.Part) page.Part {
	p.Flaws = true
	return p
}

// fixWords : ce que la nouvelle version corrige ; sans avis publié, ce sont ses notes qui le disent.
func fixWords(vulns []Vuln, where string) []page.Part {
	if len(vulns) > 0 {
		return append(frag(text("Corrige ")), flawWords(vulns, where)...)
	}
	return frag(text(strings.TrimSpace("Corrige 1 faille "+where) + " d'après ses notes"))
}

func secKind(vulns []Vuln) string {
	if graveCount(vulns) > 0 {
		return page.KindGrave
	}
	return page.KindSec
}

// ── quand ───────────────────────────────────────────────────────────────────

// installs : l'outil installera lui-même les nouvelles versions de ce service.
func (c *composer) installs(svc *config.Service) bool { return scheduled(svc) && c.runs }

// check : la vérification automatique qui installera une version prête à l'heure ready (arrondie à la minute). Rythme du minuteur inconnu :
// ready, ou la prochaine vérification si elle vient après.
func (c *composer) check(ready int64) int64 {
	if c.every == 0 {
		return max(ready, c.next)
	}
	at := c.next
	if ready > at {
		at += (ready - at + c.every - 1) / c.every * c.every
	}
	return (at + 30) / 60 * 60
}

// planned : quand l'outil installera une version dont le délai finit à l'heure ready. urgent : la fenêtre horaire est ignorée.
func (c *composer) planned(ready, delay int64, w textutil.Window, urgent bool) *install {
	now := c.u.now()
	if c.every > 0 {
		ready -= early(delay)
	}
	in := &install{auto: true, at: c.check(ready)}
	if in.at <= now {
		in.at = 0
	}
	if !w.Set || urgent {
		return in
	}
	from := in.at
	if from == 0 {
		from = now
	}
	t := time.Unix(from, 0)
	if m := t.Hour()*60 + t.Minute(); textutil.InWindow(w, m) {
		return in
	}
	open := time.Date(t.Year(), t.Month(), t.Day(), w.Start/60, w.Start%60, 0, 0, t.Location())
	if !open.After(t) {
		open = time.Date(t.Year(), t.Month(), t.Day()+1, w.Start/60, w.Start%60, 0, 0, t.Location())
	}
	in.at = open.Unix()
	if in.at-now < 86400 {
		in.window = fmt.Sprintf("%02d:%02d et %02d:%02d", w.Start/60, w.Start%60, w.End/60, w.End%60)
	}
	first := time.Unix(c.check(in.at), 0) // la première vérification dans la fenêtre
	if textutil.InWindow(w, first.Hour()*60+first.Minute()) {
		in.at = first.Unix()
	}
	return in
}

// install : quand l'outil installera la nouvelle image d'un service.
func (c *composer) install(e *Eval) *install {
	ready, delay := c.u.readyTime(e)
	return c.planned(ready, delay, e.Svc.Window, e.Urgent)
}

// when : « dans 4 h 10 », « au prochain passage », « entre 02:00 et 05:00 ».
func (in *install) when() page.Part {
	switch {
	case in.window != "":
		return text("entre " + in.window)
	case in.at != 0:
		return livePart(page.PartIn, in.at)
	}
	return text("à la prochaine vérification")
}

// how : le « quand » à la suite d'un « quoi ».
func (n *unit) how() []page.Part {
	switch {
	case n.inst.byHand != "":
		return frag(text(n.inst.byHand))
	case n.inst.auto:
		return frag(n.inst.when())
	}
	return frag(text("depuis "), livePart(page.PartSince, n.seen))
}

// news : la phrase d'une nouvelle version sans correctif de sécurité.
func (n *unit) news() [][]page.Part {
	switch {
	case n.inst.byHand != "":
		return say(frag(text("Tag à changer")))
	case !n.inst.auto:
		return say(frag(text("Disponible depuis "), livePart(page.PartSince, n.seen)))
	case n.inst.at != 0 && n.inst.window == "":
		return say(frag(text("S'installe "), n.inst.when()), frag(livePart(page.PartClock, n.inst.at)))
	}
	return say(frag(text("S'installe "), n.inst.when()))
}

var (
	halted     = text("Installation suspendue")
	haltedToo  = text("installation suspendue")
	noRelease  = text("rien, aucune version ne la corrige encore")
	noReleases = text("rien, aucune version ne les corrige encore")
)

// announce écrit la phrase d'une unité dont la nouvelle version attend (inst, flaws et words sont remplis).
func (n *unit) announce() {
	n.todo = !n.inst.auto
	n.kind = page.KindNew
	if n.inst.auto {
		n.kind = page.KindAuto
	}
	if !n.fixes() {
		n.say = n.news()
		if n.inst.auto {
			n.halt = say(frag(halted))
		}
		return
	}
	n.kind = secKind(n.flaws)
	what := fixWords(n.flaws, "")
	n.say = say(what, n.how())
	if n.inst.auto {
		n.halt = say(what, frag(haltedToo))
	}
}

// ── un service ──────────────────────────────────────────────────────────────

func (n *unit) row(label string, parts ...page.Part) {
	if len(parts) > 0 {
		n.rows = append(n.rows, page.Row{Label: label, Parts: parts})
	}
}

// cmd : une commande à taper. La page ne montre que celles qui réparent, débloquent ou complètent le suivi : installer, mettre en
// pause et reprendre sont dans le terminal (`check` donne la commande d'installation, `help` les autres).
func cmd(line string) page.Part { return page.Part{K: page.PartCmd, T: line} }

func (n *unit) mark(parts ...string) { n.stamp = append(n.stamp, parts...) }

// service met un service en phrases.
func (c *composer) service(s *pageSvc) *unit {
	n := &unit{name: s.short, svcs: []*pageSvc{s}, kind: page.KindOK, ver: page.Ver{Cur: s.cur}}
	switch {
	case failedEvent(s.last):
		c.failure(n, s)
	case s.e.Status == "error":
		n.kind = page.KindPart
		n.say = say(frag(text("Vérification impossible")))
		n.mark("erreur")
		if s.e.Kind == kindGone {
			n.say = append(n.say, frag(text("conteneur absent")))
			n.row("Recréer", cmd("sudo "+shownCmd(with(base(s.e.Svc), "up", "-d", s.short))))
			break
		}
		n.row("Problème", red(textutil.CleanText(s.e.Detail, 200)))
	case s.e.Kind == "hold":
		n.kind = page.KindHold
		n.say = say(frag(text("En pause")))
	case s.e.Kind == "absent":
		n.kind = page.KindPart
		n.say = say(frag(text("Aucun suivi : jeton d'accès à ajouter")))
		n.mark("jeton")
		host := registryHost(s.e.Ref)
		n.row("Image", text("privée sur "+host))
		if c.u.dockerConfig != "" {
			n.row("Accès", text("jeton en lecture seule : "), cmd(paths.LoginCmd(c.u.dockerConfig, host)))
		}
	default:
		c.active(n, s)
	}
	n.tagFirst(s.tag)
	if k := modeKeyOf(s.e.Svc); k != c.common && c.runs && n.kind != page.KindHold {
		n.row("Mode", text(modeWords(k)))
	}
	return n
}

// tagLabel : la ligne de fiche qui dit le tag du compose.
const tagLabel = "Tag"

// tagFirst : le tag ouvre la fiche, toujours à la même place ; celui en place quand rien n'est à changer.
func (n *unit) tagFirst(tag string) {
	i := slices.IndexFunc(n.rows, func(r page.Row) bool { return r.Label == tagLabel })
	switch {
	case i >= 0:
		row := n.rows[i]
		n.rows = slices.Insert(slices.Delete(n.rows, i, i+1), 0, row)
	case tag != "":
		n.rows = slices.Insert(n.rows, 0, page.Row{Label: tagLabel, Parts: frag(tagPart(tag))})
	}
}

// moveTag : le tag à changer dans le compose. Le nouveau est dit quand le registre le connaît ("" : seulement l'actuel).
func (n *unit) moveTag(from, to string) {
	if to == "" {
		n.row(tagLabel, tagPart(from))
		return
	}
	n.row(tagLabel, tagPart(from), text(" → "), tagPart(to))
	n.mark(to)
}

// failure : la dernière mise à jour, ou le dernier retour, a échoué.
func (c *composer) failure(n *unit, s *pageSvc) {
	en := s.last
	from, to := stripV(versionIn(en.From, en.FromDigest)), stripV(versionIn(en.To, en.ToDigest))
	n.kind = page.KindFail
	n.mark("echec", fmt.Sprint(en.At))
	what := orDefault(to, "nouvelle image")
	held := s.e.Kind == "hold" // l'outil n'y touche plus : aucune commande
	var fix []page.Row
	add := func(label string, parts ...page.Part) {
		if len(parts) > 0 && !held {
			fix = append(fix, page.Row{Label: label, Parts: parts})
		}
	}
	switch {
	case en.Type == state.JournalBack:
		n.back = true
		n.ver = page.Ver{Cur: from}
		n.say = say(frag(red("Échec"), text(" : retour à "+orDefault(to, "la version d'avant")+" impossible")))
		if c.u.serviceOf(s.full) != nil {
			add("Réessayer", cmd("sudo dockbump revert "+strings.Join(c.u.unitNames(s.full), " ")))
		}
	case en.Intact:
		n.ver = page.Ver{From: from, To: to, Img: to == ""}
		n.say = say(frag(red("Échec"), text(" : "+what+" non installée")))
	default:
		n.ver = page.Ver{From: from, To: to, Img: to == ""}
		n.say = say(frag(red("Échec"), text(" : "+what+" ne repart pas")))
		add("Revenir", c.goBack(s)...)
		if name := orDefault(en.Container, s.e.OldName); name != "" && textutil.CleanText(name, 80) == name {
			add("Journal", cmd("sudo docker logs --tail 50 "+shownArg(name)))
		}
	}
	if held {
		n.say = append(n.say, frag(text("en pause")))
	}
	if en.Text != "" {
		n.row("Problème", red(textutil.CleanText(en.Text, 200)))
	}
	if en.Intact && from != "" {
		n.row("En place", text(from+", inchangée"))
	}
	n.rows = append(n.rows, fix...)
	if !s.waiting {
		return
	}
	again := s.e.Remote == en.ToDigest && en.Type != state.JournalBack // la même image, que l'échec n'a pas installée
	if !again && s.to != "" {
		n.row("Disponible", text(s.to))
	}
	if c.installs(s.e.Svc) {
		in := c.install(s.e)
		n.rows = append(n.rows, page.Row{Label: "Installation", Plan: true, Parts: frag(text(map[bool]string{true: "nouvel essai ", false: ""}[again]), in.when())})
	}
	if again {
		n.row("Réessayer", cmd("sudo dockbump now "+orDefault(s.e.Svc.Group, s.full)+" --yes"))
	}
	if len(s.vulns) > 0 {
		n.vulnRows(c, s, s.fixed, vulnsWithout(s.vulns, s.fixed))
	}
}

// goBack : le retour à la version d'avant, seulement quand `revert` accepte de le faire (rien n'est modifié ici).
func (c *composer) goBack(s *pageSvc) []page.Part {
	svc := c.u.serviceOf(s.full)
	if svc == nil {
		return nil
	}
	item, _, err := c.u.revertCheck(svc)
	if err != nil || item == nil {
		return nil
	}
	return backParts(stripV(versionIn(item.back, item.entry.FromDigest)), "sudo dockbump revert "+strings.Join(c.u.unitNames(s.full), " "))
}

// backParts : « à la 1.8.1 : commande ».
func backParts(to, line string) []page.Part {
	if to == "" {
		return frag(text("à la version d'avant : "), cmd(line))
	}
	return frag(text("à la "+to+" : "), cmd(line))
}

// active : service en marche et vérifié pendant cette vérification.
func (c *composer) active(n *unit, s *pageSvc) {
	left := vulnsWithout(s.vulns, s.fixed)
	unsure := s.gap == gapAmbiguous // ces failles sont peut-être celles d'un autre projet : jamais une alerte
	if s.waiting {
		n.inst = &install{}
		n.seen = s.e.FirstSeen
		if c.installs(s.e.Svc) {
			n.inst = c.install(s.e)
		}
		n.image = n.inst
		n.ver = page.Ver{From: s.cur, To: s.to, Img: s.to == ""}
		n.mark(short(s.e.Remote))
	}
	switch {
	case s.waiting && !unsure && (len(s.fixed) > 0 || len(s.words) > 0):
		n.flaws, n.words = s.fixed, len(s.fixed) == 0
		n.announce()
	case s.bump != nil && (len(s.bump.fixed) > 0 || len(s.bump.words) > 0):
		n.inst = &install{byHand: "tag à changer"}
		if s.bump.major {
			n.inst.byHand = "version majeure"
		}
		n.flaws, n.words = s.bump.fixed, len(s.bump.fixed) == 0
		n.ver = page.Ver{From: s.cur, To: s.bump.to}
		n.announce()
	case len(s.vulns) > 0 && !unsure:
		c.openFlaws(n, s)
	case s.waiting:
		n.announce()
		if unsure && len(s.vulns) > 0 {
			n.say = append(n.say, frag(flawPart(text("faille à confirmer"))))
		}
	case s.bump != nil:
		n.inst = &install{byHand: "tag à changer"}
		n.ver = page.Ver{From: s.cur, To: s.bump.to}
		n.announce()
		if s.bump.major {
			n.say = append(n.say, frag(text("version majeure")))
		}
	case s.gap != "":
		n.kind = page.KindPart
		if unsure && len(s.vulns) > 0 {
			n.kind = page.KindAsk
		}
		n.say = say(gapWords(s))
	case c.u.doneRecently(s.last):
		c.justDone(n, s)
	case s.major != nil:
		n.say = say(frag(text("Version majeure "+stripV(s.major.Tag))), frag(text("sortie le "+dayMonth(s.major.Pub))))
		n.saysMajor = true
		n.mark("majeure", s.major.Tag)
	}
	c.activeRows(n, s, left)
}

// openFlaws : des failles connues que rien à installer ne corrige.
func (c *composer) openFlaws(n *unit, s *pageSvc) {
	n.flaws, n.kind = s.vulns, secKind(s.vulns)
	n.open = true
	if s.waiting {
		n.todo = !n.inst.auto
		n.say = say(flawWords(s.vulns, ""), frag(text("non "+plural(len(s.vulns), "corrigée", "corrigées")+" par la nouvelle version")))
		return
	}
	n.say = say(flawWords(s.vulns, ""), frag(text("pas encore de correctif")))
	fix := highestFix(s.vulns)
	switch {
	case fix == "":
		if len(s.vulns) > 1 {
			n.row("À faire", noReleases)
		} else {
			n.row("À faire", noRelease)
		}
	case registry.TagForm(s.tag) == registry.TagFull && s.bump == nil: // étiquette complète, dépôt pas confirmé : elle ne bougera pas
		n.open, n.inst, n.flaws = false, &install{byHand: "tag à changer"}, fixedUpTo(s.vulns, fix)
		n.ver = page.Ver{From: s.cur, To: fix}
		n.announce()
		next, _ := c.u.nextTag(s.e, fix)
		n.moveTag(s.tag, next)
	default:
		n.say[1] = frag(text("image corrigée à venir"))
		n.row("À faire", text("rien, l'image "+fix+" n'est pas encore publiée"))
	}
}

// highestFix : la plus haute version qui corrige une de ces failles ("" : aucune connue).
func highestFix(vulns []Vuln) string {
	best, out := textutil.Version{}, ""
	for _, v := range vulns {
		f := vulnFixVersion(v)
		if fv, ok := textutil.ParseReleaseVersion(f); ok && (out == "" || fv.Compare(best) > 0) {
			best, out = fv, f
		}
	}
	return out
}

func (c *composer) justDone(n *unit, s *pageSvc) {
	en := s.last
	from, to := stripV(versionIn(en.From, en.FromDigest)), stripV(versionIn(en.To, en.ToDigest))
	n.done, n.fixed = en.At, en.Fixed
	n.ver = page.Ver{From: from, To: to, Img: to == ""}
	if from == to {
		n.ver = page.Ver{Cur: to}
	}
	n.say = doneSay(en.At, en.Fixed)
	n.mark("faite", fmt.Sprint(en.At))
	n.row("Revenir", c.goBack(s)...)
}

// doneSay : « Mise à jour faite à 09:04 », « 8 failles corrigées à 09:04 ».
func doneSay(at int64, fixed int) [][]page.Part {
	what := "Mise à jour faite"
	if fixed > 0 {
		what = some(fixed, "faille corrigée", "failles corrigées")
	}
	return say(frag(green(what), text(" "), livePart(page.PartClock, at)))
}

func gapWords(s *pageSvc) []page.Part {
	switch s.gap {
	case gapVersion:
		return frag(text("Failles non suivies : version illisible"))
	case gapShort:
		return frag(text("Failles non suivies : version incomplète"))
	case gapNoRepo:
		return frag(text("Failles non suivies : dépôt à indiquer"))
	case gapAmbiguous:
		if len(s.vulns) > 0 {
			return frag(flawPart(text(plural(len(s.vulns), "Faille", "Failles")+" à confirmer")), text(" : "+reposCount(s)))
		}
	}
	return frag(text("Dépôt à confirmer"))
}

func reposCount(s *pageSvc) string {
	if len(s.others) == 1 {
		return "deux dépôts possibles"
	}
	return fmt.Sprintf("%d dépôts possibles", len(s.others)+1)
}

// activeRows : la fiche d'un service actif, puis ses actions.
func (c *composer) activeRows(n *unit, s *pageSvc, left []Vuln) {
	e := s.e
	if s.bump != nil {
		switch {
		case n.inst != nil && n.inst.byHand != "" && s.tag != "":
			n.moveTag(s.tag, s.bump.tag)
			if s.waiting {
				n.row("Disponible", text(orDefault(s.to, "nouvelle image")+", sans ce correctif"))
			}
		case s.tag != "":
			if s.bump.tag != "" {
				n.row(tagLabel, tagPart(s.tag), text(" à remplacer par "), tagPart(s.bump.tag), text(" pour la "+s.bump.to))
			} else {
				n.row(tagLabel, tagPart(s.tag), text(" à changer pour la "+s.bump.to))
			}
		}
	}
	if n.inst != nil && n.inst.auto && n.inst.at != 0 && n.inst.window == "" && n.kind != page.KindAuto {
		n.rows = append(n.rows, page.Row{Label: "Installation", Plan: true, Parts: frag(n.inst.when(), text(", "), livePart(page.PartClock, n.inst.at))})
	}
	fixed := s.fixed
	if n.inst != nil && n.inst.byHand != "" {
		fixed, left = n.flaws, vulnsWithout(s.vulns, n.flaws)
	}
	if n.open {
		fixed, left = nil, s.vulns
	}
	n.vulnRows(c, s, fixed, left)
	n.notesRow(c, s)
	switch {
	case s.waiting && s.same:
		n.row("Version", text(s.cur+", image reconstruite"))
	case s.waiting && s.to == "":
		n.row("Version", text("non indiquée par l'image"))
	}
	if m := s.major; m != nil {
		parts := frag(text(stripV(m.Tag)))
		if page.ValidReleaseURL(m.URL) {
			parts = linkPart(stripV(m.Tag), m.URL)
		}
		if !n.saysMajor { // la ligne ne l'a pas déjà dit
			parts = append(parts, text(", sortie le "+dayMonth(m.Pub)))
		}
		if s.majorTag != "" {
			parts = append(parts, text(", avec le tag "), tagPart(s.majorTag))
		}
		n.row("Majeure", parts...)
	}
	c.gapRows(n, s)
	if s.waiting {
		n.mark("attend")
	}
	if e.FailedBefore && e.Status == "pending" && !e.Applied { // déjà tentée, ou quittée avec revert
		n.row("Non retenue", text(orDefault(stripV(textutil.CleanText(c.u.remoteVersion(e, false), 40)), "la nouvelle image")+", dockbump attend la suivante"))
	}
	if n.done == 0 && c.u.doneRecently(s.last) {
		n.row("Revenir", c.goBack(s)...)
	}
}

// gapRows : ce qui manque pour suivre les failles, et comment le donner.
func (c *composer) gapRows(n *unit, s *pageSvc) {
	n.mark(s.gap)
	main := n.kind == page.KindPart // c'est ce que dit la ligne : la fiche ne le répète pas
	edit := func(label string) {
		n.row(label, cmd("sudo dockbump edit"), text(" puis "+strings.Join(c.editPath(s), " › ")))
	}
	switch s.gap {
	case gapVersion:
		if main {
			n.row("À faire", text("rien, l'image n'indique pas sa version"))
		} else {
			n.row("Failles", text("non suivies, version illisible"))
		}
	case gapShort:
		if main {
			n.row("À faire", text("rien, l'image n'indique pas sa version complète"))
		} else {
			n.row("Failles", text("non suivies, version incomplète"))
		}
	case gapNoRepo:
		if !main {
			n.row("Failles", text("non suivies, dépôt à indiquer"))
		}
		edit("Dépôt")
	case gapGuessed:
		n.row("Deviné", text(s.repo))
		edit("Confirmer")
	case gapAmbiguous:
		parts := frag(text(s.repo))
		for _, o := range s.others {
			parts = append(parts, page.Part{K: page.PartBreak}, text(o))
		}
		n.row("Possibles", parts...)
		edit("Choisir")
	}
}

// editPath : où aller dans le menu de `dockbump edit`, une fois l'application choisie, pour donner le dépôt d'un service.
func (c *composer) editPath(s *pageSvc) []string {
	var path []string
	followed := 0
	for _, o := range c.u.cfg.Services {
		if o.Stack == s.e.Svc.Stack {
			followed++
		}
	}
	if followed > 1 {
		path = []string{"Services", s.short}
	}
	return append(path, "Réglages avancés", "Dépôt GitHub")
}

// vulnRows : les failles du service. Pas sûr que ce soient les siennes : elles ne sont ni corrigées, ni restantes.
func (n *unit) vulnRows(c *composer, s *pageSvc, fixed, left []Vuln) {
	of := ""
	if s.gap == gapAmbiguous {
		of = s.repo
	}
	add := func(label string, list []Vuln) {
		if v := c.u.groupVulns(list, s.e.advisoryRepos()); v != nil {
			v.Of = of
			n.rows = append(n.rows, page.Row{Label: label, Vulns: v})
			for _, x := range list {
				n.mark(orDefault(x.ID, x.CVE))
			}
		}
	}
	if s.gap == gapAmbiguous {
		fixed, left = nil, append(slices.Clone(fixed), left...)
	}
	n.split(fixed, left, add)
}

// split : ce que la nouvelle version corrige, puis ce qui reste. Un correctif que seules les notes annoncent n'est celui d'aucune
// faille connue : elles restent.
func (n *unit) split(fixed, left []Vuln, add func(label string, list []Vuln)) {
	add(plural(len(fixed), "Corrigée", "Corrigées"), fixed)
	if len(fixed) > 0 || n.words {
		add(plural(len(left), "Restante", "Restantes"), left)
		return
	}
	add(plural(len(left), "Faille", "Failles"), left)
}

// notesRow : le lien des notes de la version proposée, avec les mots qui annoncent un correctif quand aucun avis ne le dit.
func (n *unit) notesRow(c *composer, s *pageSvc) {
	version, link := "", ""
	var words []string
	switch {
	case n.inst != nil && n.inst.byHand != "" && s.bump != nil:
		version, link = s.bump.to, s.bump.url
		words = s.bump.words
	case s.waiting && s.to != "":
		version, link = s.to, c.u.releaseLink(s.e, s.to)
		words = s.words
	case n.done != 0:
		version = stripV(versionIn(s.last.To, s.last.ToDigest))
		link = c.u.releaseLink(s.e, version)
	}
	if link == "" && !n.words {
		return
	}
	parts := linkPart(version, link)
	if n.words {
		var quoted []string
		for _, w := range words {
			quoted = append(quoted, "« "+w+" »")
		}
		t := strings.Join(quoted, ", ")
		if link != "" {
			t = " · " + t
		}
		parts = append(parts, text(t))
	}
	n.row("Notes", parts...)
}

// ── réglages et noms ────────────────────────────────────────────────────────

// modeKey : le réglage d'un service, pour ne dire que ce qui sort de l'ordinaire.
type modeKey struct {
	mode     string
	cooldown int64 // 0 hors auto : le délai n'y joue pas
}

func modeKeyOf(svc *config.Service) modeKey {
	if !scheduled(svc) {
		return modeKey{mode: svc.Mode}
	}
	return modeKey{svc.Mode, svc.Cooldown}
}

func modeWords(k modeKey) string {
	switch k.mode {
	case "auto":
		return "automatique après " + delayWords(k.cooldown)
	case "manual":
		return "Ignorer"
	}
	return "Prévenir"
}

// delayWords : « 1 jour », « 3 jours », « 6 h », « 30 min ».
func delayWords(sec int64) string {
	switch {
	case sec == 0:
		return "0 min"
	case sec%86400 == 0:
		return some(int(sec/86400), "jour", "jours")
	case sec%3600 == 0:
		return fmt.Sprintf("%d h", sec/3600)
	}
	return fmt.Sprintf("%d min", (sec+59)/60)
}

// unitNames : les services de la même unité de mise à jour (le groupe, ou le service seul).
func (u *Updater) unitNames(svcName string) []string {
	svc := u.serviceOf(svcName)
	if svc == nil {
		return []string{svcName}
	}
	var names []string
	for _, s := range u.cfg.Services {
		if s.Unit() == svc.Unit() {
			names = append(names, s.Name)
		}
	}
	return names
}

// serviceOf : le service suivi de ce nom (nil : inconnu).
func (u *Updater) serviceOf(name string) *config.Service {
	for _, s := range u.cfg.Services {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// appName : la pile du service (nom du projet Compose).
func appName(e *Eval) string {
	if e.Svc.Stack != "" {
		return e.Svc.Stack
	}
	n, _, _ := strings.Cut(e.Svc.Name, "/")
	return n
}
