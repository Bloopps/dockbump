package updater

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Instantané de la page, les phrases : chaque service suivi devient une unité (nature, versions, phrase, lignes de fiche,
// actions). pageplug.go fait de même pour les plugins Traefik ; pageapp.go réunit les unités d'une application.

// composer : ce qui est commun à toutes les phrases d'un instantané.
type composer struct {
	u      *Updater
	common modeKey                      // réglage le plus courant : seul un réglage différent est dit dans une fiche
	runs   bool                         // le passage automatique installe (faux : il ne fait que vérifier, aucune installation n'est annoncée)
	next   int64                        // prochain passage prévu (0 : inconnu)
	raws   map[string]map[string]string // lignes « image » des compose, telles qu'écrites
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
	move  *tagMove // tag à changer dans le compose (nil : aucun, ou le nouveau n'est pas sûr)
	swap  *page.Swap
	rows  []page.Row
	acts  []page.Command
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
	at     int64  // heure de l'installation automatique, ou début de la fenêtre horaire (0 : au prochain passage)
	window string // « 02:00 et 05:00 » : installée dans la fenêtre horaire
	now    bool   // le délai est écoulé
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

// flawWords : « 8 failles, dont 2 graves », « 1 faille moyenne ».
func flawWords(vulns []Vuln) []page.Part {
	n, grave := len(vulns), graveCount(vulns)
	w := some(n, "faille", "failles")
	switch {
	case grave > 0 && grave == n:
		return frag(red(w + " " + plural(n, "grave", "graves")))
	case grave > 0:
		return frag(text(w+", "), red("dont "+some(grave, "grave", "graves")))
	case n == 1 && sevWord[sevOf(vulns[0].Sev)] != "":
		return frag(text(w + " " + sevWord[sevOf(vulns[0].Sev)]))
	}
	return frag(text(w))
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

// planned : quand l'outil installera une version prête à l'heure ready. urgent : la fenêtre horaire est ignorée.
func (c *composer) planned(ready int64, w textutil.Window, urgent bool) *install {
	now := c.u.now()
	in := &install{auto: true, now: ready <= now, at: max(ready, c.next)}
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
	return in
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
	byNotes    = text("Corrige 1 faille d'après ses notes")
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
	what := frag(byNotes)
	if len(n.flaws) > 0 {
		what = append(frag(text("Corrige ")), flawWords(n.flaws)...)
	}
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

func (n *unit) act(label string, cmds ...string) {
	n.acts = append(n.acts, page.Command{Label: label, Cmds: cmds})
}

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
			n.act("Le recréer", "sudo "+shownCmd(with(base(s.e.Svc), "up", "-d", s.short)))
			n.act("Ne plus vérifier", "sudo dockbump hold "+s.full)
			break
		}
		n.row("Problème", red(textutil.CleanText(s.e.Detail, 200)))
	case s.e.Kind == "hold":
		n.kind = page.KindHold
		n.say = say(frag(text("En pause")))
		n.act("Reprendre", "sudo dockbump unhold "+c.u.holdKey(s))
	case s.e.Kind == "absent":
		n.kind = page.KindPart
		n.say = say(frag(text("Aucun suivi : jeton d'accès à ajouter")))
		n.mark("jeton")
		host := registryHost(s.e.Ref)
		n.row("Image", text("privée sur "+host))
		if c.u.dockerConfig != "" {
			n.act("Ajouter un jeton en lecture seule",
				"sudo env DOCKER_CONFIG="+c.u.dockerConfig+" docker login "+host+" -u <compte> --password-stdin")
		}
	default:
		c.active(n, s)
	}
	if s.tag != "" && !slices.ContainsFunc(n.rows, func(r page.Row) bool { return r.Label == tagLabel || namesTag(r, s.tag) }) && n.move == nil {
		n.row(tagLabel, tagPart(s.tag))
	}
	if k := modeKeyOf(s.e.Svc); k != c.common && c.runs && n.kind != page.KindHold {
		n.row("Mode", text(modeWords(k)))
	}
	return n
}

// tagLabel : la ligne de fiche qui dit le tag du compose.
const tagLabel = "Tag"

// moveTag : le tag à changer dans le compose. Le nouveau est dit quand le registre le connaît ("" : seulement l'actuel).
func (n *unit) moveTag(from, to string) {
	if to == "" {
		n.row("À faire", text("changer le tag "), tagPart(from), text(" dans le compose"))
		return
	}
	n.move = &tagMove{from, to}
	n.mark(to)
}

// namesTag : la ligne « À faire » dit déjà le tag à changer.
func namesTag(r page.Row, tag string) bool {
	return slices.ContainsFunc(r.Parts, func(p page.Part) bool { return p.K == page.PartTag && p.T == tag })
}

// failure : la dernière mise à jour, ou le dernier retour, a échoué.
func (c *composer) failure(n *unit, s *pageSvc) {
	en := s.last
	from, to := stripV(versionIn(en.From, en.FromDigest)), stripV(versionIn(en.To, en.ToDigest))
	n.kind = page.KindFail
	n.mark("echec", fmt.Sprint(en.At))
	what := orDefault(to, "nouvelle image")
	switch {
	case en.Type == state.JournalBack:
		n.back = true
		n.ver = page.Ver{Cur: from}
		n.say = say(frag(red("Échec"), text(" : retour à "+orDefault(to, "la version d'avant")+" impossible")))
		if c.u.serviceOf(s.full) != nil {
			n.act("Réessayer", "sudo dockbump revert "+strings.Join(c.u.unitNames(s.full), " "))
		}
	case en.Intact:
		n.ver = page.Ver{From: from, To: to, Img: to == ""}
		n.say = say(frag(red("Échec"), text(" : "+what+" non installée")))
	default:
		n.ver = page.Ver{From: from, To: to, Img: to == ""}
		n.say = say(frag(red("Échec"), text(" : "+what+" ne repart pas")))
		n.acts = append(n.acts, c.goBack(s)...)
		if name := orDefault(en.Container, s.e.OldName); name != "" && textutil.CleanText(name, 80) == name {
			n.act("Voir le journal", "sudo docker logs --tail 50 "+shownArg(name))
		}
	}
	if s.e.Kind == "hold" {
		n.say = append(n.say, frag(text("en pause")))
		n.acts = []page.Command{{Label: "Reprendre", Cmds: []string{"sudo dockbump unhold " + c.u.holdKey(s)}}}
	}
	if en.Text != "" {
		n.row("Problème", red(textutil.CleanText(en.Text, 200)))
	}
	if en.Intact && from != "" {
		n.row("En place", text(from+", inchangée"))
	}
	if !s.waiting {
		return
	}
	again := s.e.Remote == en.ToDigest && en.Type != state.JournalBack // la même image, que l'échec n'a pas installée
	label := "Installer"
	switch {
	case again:
		label = "Réessayer"
	case s.to != "":
		n.row("Disponible", text(s.to))
	}
	if c.installs(s.e.Svc) {
		in := c.planned(c.u.readyTime(s.e), s.e.Svc.Window, s.e.Urgent)
		n.rows = append(n.rows, page.Row{Label: "Installation", Plan: true, Parts: frag(text(map[bool]string{true: "nouvel essai ", false: ""}[again]), in.when())})
	}
	n.act(label, "sudo dockbump now "+c.target([]*pageSvc{s})+" --yes")
	if len(s.vulns) > 0 {
		n.vulnRows(c, s, s.fixed, vulnsWithout(s.vulns, s.fixed))
	}
}

// goBack : le retour à la version d'avant, seulement quand `revert` accepte de le faire (rien n'est modifié ici).
func (c *composer) goBack(s *pageSvc) []page.Command {
	svc := c.u.serviceOf(s.full)
	if svc == nil {
		return nil
	}
	item, _, err := c.u.revertCheck(svc)
	if err != nil || item == nil {
		return nil
	}
	return []page.Command{{Label: "Revenir à " + stripV(orDefault(versionIn(item.back, item.entry.FromDigest), "la version d'avant")),
		Cmds: []string{"sudo dockbump revert " + strings.Join(c.u.unitNames(s.full), " ")}}}
}

// active : service en marche et vérifié pendant cette vérification.
func (c *composer) active(n *unit, s *pageSvc) {
	left := vulnsWithout(s.vulns, s.fixed)
	unsure := s.gap == gapAmbiguous // ces failles sont peut-être celles d'un autre projet : jamais une alerte
	if s.waiting {
		n.inst = &install{}
		n.seen = s.e.FirstSeen
		if c.installs(s.e.Svc) {
			n.inst = c.planned(c.u.readyTime(s.e), s.e.Svc.Window, s.e.Urgent)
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
			n.say = append(n.say, frag(text("faille à confirmer")))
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
		n.say = say(frag(text(gapSay(s))))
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
		n.say = say(flawWords(s.vulns), frag(text("non "+plural(len(s.vulns), "corrigée", "corrigées")+" par la nouvelle version")))
		return
	}
	n.say = say(flawWords(s.vulns), frag(text("pas encore de correctif")))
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
	n.acts = append(n.acts, c.goBack(s)...)
}

// doneSay : « Mise à jour faite à 09:04 », « 8 failles corrigées à 09:04 ».
func doneSay(at int64, fixed int) [][]page.Part {
	what := "Mise à jour faite"
	if fixed > 0 {
		what = some(fixed, "faille corrigée", "failles corrigées")
	}
	return say(frag(green(what), text(" "), livePart(page.PartClock, at)))
}

func gapSay(s *pageSvc) string {
	switch s.gap {
	case gapVersion:
		return "Failles non suivies : version illisible"
	case gapShort:
		return "Failles non suivies : version incomplète"
	case gapNoRepo:
		return "Failles non suivies : dépôt à indiquer"
	case gapAmbiguous:
		if len(s.vulns) > 0 {
			return plural(len(s.vulns), "Faille", "Failles") + " à confirmer : " + reposCount(s)
		}
	}
	return "Dépôt à confirmer"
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
		n.acts = append(n.acts, c.goBack(s)...)
	}
}

// gapRows : ce qui manque pour suivre les failles, et comment le donner.
func (c *composer) gapRows(n *unit, s *pageSvc) {
	n.mark(s.gap)
	main := n.kind == page.KindPart // c'est ce que dit la ligne : la fiche ne le répète pas
	edit := func(label string) {
		n.acts = append(n.acts, page.Command{Label: label, Cmds: []string{"sudo dockbump edit"}, Then: c.editPath(s)})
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
		edit("Indiquer le dépôt")
	case gapGuessed:
		n.row("Deviné", text(s.repo))
		edit("Confirmer le dépôt")
	case gapAmbiguous:
		parts := frag(text(s.repo))
		for _, o := range s.others {
			parts = append(parts, page.Part{K: page.PartBreak}, text(o))
		}
		n.row("Possibles", parts...)
		edit("Choisir le bon dépôt")
	}
}

// editPath : où aller dans le menu de `dockbump edit` pour donner le dépôt d'un service.
func (c *composer) editPath(s *pageSvc) []string {
	path := []string{appName(s.e)}
	followed := 0
	for _, o := range c.u.cfg.Services {
		if o.Stack == s.e.Svc.Stack {
			followed++
		}
	}
	if followed > 1 {
		path = append(path, "Services", s.short)
	}
	return append(path, "Réglages avancés", "Dépôt GitHub")
}

// vulnRows : les failles, en deux lignes quand la nouvelle version n'en corrige qu'une partie.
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
	if len(fixed) > 0 && len(left) > 0 {
		add(plural(len(fixed), "Corrigée", "Corrigées"), fixed)
		add(plural(len(left), "Restante", "Restantes"), left)
		return
	}
	all := append(slices.Clone(fixed), left...)
	add(plural(len(all), "Faille", "Failles"), all)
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
	var parts []page.Part
	if n.words {
		var quoted []string
		for _, w := range words {
			quoted = append(quoted, "« "+w+" »")
		}
		t := strings.Join(quoted, ", ")
		if link != "" {
			t += " · "
		}
		parts = append(parts, text(t))
	}
	n.row("Notes", append(parts, linkPart(version, link)...)...)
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

// target : ce que `now` doit nommer pour installer ces services et rien d'autre. `now` installe tout ce qui attend dans ce
// qu'on lui nomme, y compris une image déjà tentée sans succès : la pile entière n'est nommée que si tout ce qui y attend
// fait partie de ces services.
func (c *composer) target(svcs []*pageSvc) string {
	if len(svcs) == 1 {
		return orDefault(svcs[0].e.Svc.Group, svcs[0].full)
	}
	in := map[string]bool{}
	var names []string
	group := svcs[0].e.Svc.Group
	for _, s := range svcs {
		in[s.full] = true
		names = append(names, s.full)
		if s.e.Svc.Group != group {
			group = ""
		}
	}
	if group != "" {
		return group
	}
	stack := svcs[0].e.Svc.Stack
	for _, e := range c.u.lastEvals {
		if e.Svc.Stack == stack && e.Status == "pending" && !in[e.Svc.Name] && !(e.Applied && c.u.doneRecently(c.u.lastEvent(e.Svc.Name))) {
			stack = ""
			break
		}
	}
	if stack != "" {
		return stack
	}
	return strings.Join(names, " ")
}

// installActs : installer, ou ne pas installer.
func (c *composer) installActs(svcs []*pageSvc, in *install) []page.Command {
	label := "Installer"
	if in.auto && !in.now {
		label = "Installer sans attendre"
	}
	return []page.Command{{Label: label, Cmds: []string{"sudo dockbump now " + c.target(svcs) + " --yes"}},
		{Label: "Mettre en pause", Cmds: []string{"sudo dockbump hold " + appName(svcs[0].e)}}}
}

// holdKey : le nom à donner à `unhold` : ce qui est vraiment en pause (la pile, le service ou son groupe).
func (u *Updater) holdKey(s *pageSvc) string {
	for _, k := range []string{appName(s.e), s.full, s.e.Svc.Group} {
		if k != "" && slices.Contains(u.state.Holds, k) {
			return k
		}
	}
	return s.full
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
