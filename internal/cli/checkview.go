package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/updater"
)

// Vue d'un passage (check, run) : ce qui demande une action, par rubrique, puis les services à jour et ceux écartés
// d'office. Au terminal, en bandeau (comme init) ; ailleurs (journal systemd, tube), la même chose en clair, une ligne
// par fait, chaque ligne commençant par sa rubrique. Rien n'est réservé à une autre option.

type viewSection struct {
	title, plain string // « Nouvelles versions » au terminal, « nouvelle version » en tête de ligne dans le journal
	facts        []updater.Fact
	order        []string // ordre des marques ; les autres viennent après, dans l'ordre d'arrivée
}

func renderView(pal palette, v *updater.View, cmd string, at time.Time, dockerConfig string, width int, log func(string)) {
	login := func(host string) string {
		return "sudo env DOCKER_CONFIG=" + dockerConfig + " docker login " + host + " -u <compte> --password-stdin"
	}
	sections := []viewSection{
		{"Faites", "fait", v.Done, []string{updater.MarkFail, updater.MarkOK}},
		{"Nouvelles versions", "nouvelle version", v.New, []string{updater.MarkReady, updater.MarkWarn, updater.MarkWait}},
		{"À lire", "à lire", v.Read, []string{updater.MarkSec, updater.MarkPlugin, updater.MarkWeak}},
		{"À vérifier", "à vérifier", v.Check, []string{updater.MarkErr, updater.MarkWarn, updater.MarkGuess, updater.MarkInfo}},
	}
	for i := range sections {
		s := &sections[i]
		s.facts = mergeFacts(s.facts)
		for j, f := range s.facts {
			if f.Login != "" {
				s.facts[j].More = append(slices.Clone(f.More), login(f.Login))
			}
		}
		slices.SortStableFunc(s.facts, func(a, b updater.Fact) int { return rank(s.order, a.Mark) - rank(s.order, b.Mark) })
	}
	upToDate := upToDateItems(v.UpToDate)
	excluded := excludedGroups(v.Excluded)
	when := frenchTime(at)
	if !pal.on && !pal.tty {
		var counts []string
		for _, s := range sections {
			if n := len(s.facts); n > 0 {
				counts = append(counts, countOf(s, n))
			}
		}
		counts = append(counts, fmt.Sprintf("%d à jour", len(v.UpToDate)))
		head := fmt.Sprintf("%s : %d %s · %s", cmd, v.Services, plural(v.Services, "service", "services"), strings.Join(counts, " · "))
		if len(v.Scope) > 0 {
			head += " · limité à " + strings.Join(v.Scope, ", ")
		}
		if !v.Apply {
			head += " (observation : rien n'est installé)"
		}
		log(head)
		for _, s := range sections {
			for _, f := range s.facts {
				rubric := s.plain
				if f.Mark == updater.MarkFail {
					rubric = "échec"
				}
				line := rubric + " : " + f.Who + " " + f.Text
				if len(f.More) > 0 {
					line += " · " + strings.Join(f.More, " · ")
				}
				log(line)
			}
		}
		if len(upToDate) > 0 {
			log("à jour : " + strings.Join(upToDate, ", "))
		}
		if len(excluded) > 0 {
			log("écartés d'office : " + strings.Join(excluded, " ; "))
		}
		return
	}

	if pal.tty {
		renderFrames(pal.screen(width, wideFrame), v, cmd, when, sections, upToDate, excluded, log)
		return
	}
	head := " " + pal.strong("dockbump") + pal.dim(" · "+cmd) + "   " + pal.dim(fmt.Sprintf("%d %s · %s", v.Services, plural(v.Services, "service", "services"), when))
	if len(v.Scope) > 0 {
		head += pal.dim(" · limité à " + strings.Join(v.Scope, ", "))
	}
	if !v.Apply {
		note := pal.dim(" · observation : rien n'est installé")
		if width > 0 && visible(head+note) > width {
			log(head)
			head = " " + strings.Repeat(" ", visible("dockbump · "+cmd)+3) + pal.dim("observation : rien n'est installé") // sous le nombre de services
		} else {
			head += note
		}
	}
	log(head)
	for _, s := range sections {
		if len(s.facts) == 0 {
			continue
		}
		log("")
		log(pal.title(s.title, ""))
		whoW := 0
		for _, f := range s.facts {
			whoW = max(whoW, utf8.RuneCountInString(f.Who))
		}
		whoW = min(whoW, 26)
		for _, f := range s.facts {
			factLines(pal, f, whoW, width, log)
		}
		log(pal.end(""))
	}
	log("")
	if len(upToDate) > 0 {
		label := fmt.Sprintf("À jour (%d)", len(upToDate))
		for i, l := range wrapItems(colorVersions(pal, upToDate), " · ", width-26) {
			if i == 0 {
				log(" " + pal.ok("✓") + "  " + padRight(label, 22) + l)
			} else {
				log("    " + strings.Repeat(" ", 22) + l)
			}
		}
	} else if v.Services > 0 {
		log(" " + pal.dim("aucun service à jour"))
	}
	if len(excluded) > 0 {
		label := fmt.Sprintf("Écartés d'office (%d)", len(v.Excluded))
		first := true
		for _, e := range excluded {
			for _, l := range wrapWords(e, width-26) {
				if first {
					log(" " + pal.dim("·") + "  " + pal.dim(padRight(label, 22)+l))
					first = false
				} else {
					log("    " + pal.dim(strings.Repeat(" ", 22)+l))
				}
			}
		}
	}
}

// renderFrames : la même vue au terminal, un cadre par rubrique, le nombre de lignes à droite.
func renderFrames(p palette, v *updater.View, cmd, when string, sections []viewSection, upToDate, excluded []string, log func(string)) {
	about := []string{cmd, fmt.Sprintf("%d %s", v.Services, plural(v.Services, "service", "services")), when}
	if len(v.Scope) > 0 {
		about = append(about, "limité à "+strings.Join(v.Scope, ", "))
	}
	if !v.Apply {
		about = append(about, "rien n'est installé")
	}
	log("")
	for i, l := range wrapItems(about, " · ", p.cols-14) {
		head := strings.Repeat(" ", visible(p.badge()))
		if i == 0 {
			head = p.badge()
		}
		log(" " + head + "  " + p.dim(l))
	}
	log("")
	colors := map[string]string{"Faites": p.green(), "À vérifier": p.amber()}
	for _, s := range sections {
		if len(s.facts) == 0 {
			continue
		}
		color := colors[s.title]
		if color == "" {
			color = p.blue()
		}
		log(p.titled(color, s.title, strconv.Itoa(len(s.facts))))
		whoW := 0
		for _, f := range s.facts {
			whoW = max(whoW, visible(f.Who))
		}
		for _, f := range s.facts {
			factLines(p, f, min(whoW, 26), p.width, log)
		}
		log(p.end(""))
	}
	if len(upToDate) > 0 {
		log(p.titled(p.green(), "À jour", strconv.Itoa(len(upToDate))))
		for _, l := range wrapItems(colorVersions(p, upToDate), p.dim(" · "), p.inner()) {
			log(p.bar(l))
		}
		log(p.end(""))
	} else if v.Services > 0 {
		log(" " + p.dim("aucun service à jour"))
	}
	if len(excluded) > 0 {
		log(p.titled(p.grey(), "Écartés d'office", strconv.Itoa(len(v.Excluded))))
		for _, e := range excluded {
			for _, l := range wrapWords(e, p.inner()) {
				log(p.bar(p.dim(l)))
			}
		}
		log(p.end(""))
	}
}

// factLines : « icône  qui  texte », puis les lignes de suite sous le texte ; tout est replié à la largeur du terminal.
func factLines(pal palette, f updater.Fact, whoW, width int, log func(string)) {
	if pal.frame && pal.inner()-whoW < 34 { // cadre étroit : le texte passe sous le nom
		whoW = 0
	}
	indent := 3 + whoW + 2 // icône (2 colonnes) + espace, qui, deux espaces
	room := 0
	if width > 0 {
		room = max(30, width-4-indent) // - 4 : la barre du bandeau
	}
	if pal.frame {
		room = max(10, pal.inner()-indent)
	}
	first := markIcon(pal, f.Mark) + " "
	text := wrapWords(f.Text, room)
	if utf8.RuneCountInString(f.Who) > whoW { // nom trop long : le texte passe dessous
		log(pal.bar(first + f.Who))
		first = strings.Repeat(" ", indent)
	} else {
		first += padRight(f.Who, whoW) + "  "
	}
	for i, t := range text {
		if i == 0 {
			log(pal.bar(first + t))
		} else {
			log(pal.bar(strings.Repeat(" ", indent) + t))
		}
	}
	for _, m := range f.More {
		wrap := room
		if strings.HasPrefix(m, "http") || strings.HasPrefix(m, "sudo ") {
			wrap = 0 // une commande ou un lien se copie d'un seul tenant : jamais replié
		}
		for _, t := range wrapWords(m, wrap) {
			log(pal.bar(strings.Repeat(" ", indent) + moreColor(pal, m, t)))
		}
	}
}

// moreColor : liens et commandes en bleu gras (à copier), le reste en gris.
func moreColor(pal palette, whole, part string) string {
	if strings.HasPrefix(whole, "http") || strings.HasPrefix(whole, "sudo ") {
		return pal.strong(part)
	}
	return pal.dim(part)
}

func markIcon(pal palette, mark string) string {
	switch mark {
	case updater.MarkOK, updater.MarkReady:
		return pal.ok("✓") + " "
	case updater.MarkFail, updater.MarkErr:
		return pal.bad("✗") + " "
	case updater.MarkWait:
		return "⏳"
	case updater.MarkSec:
		return "🔒"
	case updater.MarkPlugin:
		return "🧩"
	case updater.MarkWarn:
		return pal.warn("⚠") + " "
	case updater.MarkGuess:
		return pal.warn("?") + " "
	}
	return pal.dim("·") + " "
}

func rank(order []string, mark string) int {
	if i := slices.Index(order, mark); i >= 0 {
		return i
	}
	return len(order)
}

func countOf(s viewSection, n int) string {
	switch s.title {
	case "Faites":
		fails := 0
		for _, f := range s.facts {
			if f.Mark == updater.MarkFail {
				fails++
			}
		}
		var parts []string
		if ok := n - fails; ok > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", ok, plural(ok, "mise à jour faite", "mises à jour faites")))
		}
		if fails > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", fails, plural(fails, "échec", "échecs")))
		}
		return strings.Join(parts, " · ")
	case "Nouvelles versions":
		return fmt.Sprintf("%d %s", n, plural(n, "nouvelle version", "nouvelles versions"))
	}
	return fmt.Sprintf("%d %s", n, s.plain)
}

// mergeFacts : les lignes identiques de plusieurs services d'une même pile n'en font qu'une, « pile (n services) »,
// avec la liste des services en première ligne de suite.
func mergeFacts(facts []updater.Fact) []updater.Fact {
	type group struct {
		f     updater.Fact
		names []string
	}
	var out []*group
	index := map[string]*group{}
	for _, f := range facts {
		stack, svc, ok := strings.Cut(f.Who, "/")
		if !ok {
			stack, svc = f.Who, ""
		}
		key := strings.Join(append([]string{stack, f.Mark, f.Text, f.Login}, f.More...), "\x00")
		if g := index[key]; g != nil {
			if !slices.Contains(g.names, svc) { // la même ligne deux fois (même service) n'est dite qu'une fois
				g.names = append(g.names, svc)
			}
			continue
		}
		g := &group{f: f, names: []string{svc}}
		index[key] = g
		out = append(out, g)
	}
	res := make([]updater.Fact, len(out))
	for i, g := range out {
		res[i] = g.f
		if len(g.names) > 1 && !slices.Contains(g.names, "") {
			stack, _, _ := strings.Cut(g.f.Who, "/")
			res[i].Who = fmt.Sprintf("%s (%d services)", stack, len(g.names))
			res[i].More = append([]string{strings.Join(g.names, " · ")}, g.f.More...)
		}
	}
	return res
}

// upToDateItems : « nom version » ; le nom court quand le service porte le nom de sa pile (beszel, beszel-agent),
// sinon pile/service (traefik/crowdsec).
func upToDateItems(facts []updater.Fact) []string {
	out := make([]string, len(facts))
	for i, f := range facts {
		name := f.Who
		if stack, svc, ok := strings.Cut(f.Who, "/"); ok && strings.HasPrefix(svc, stack) {
			name = svc
		}
		out[i] = strings.TrimSpace(name + " " + f.Text)
	}
	return out
}

func colorVersions(pal palette, items []string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		if name, v, ok := strings.Cut(it, " "); ok {
			out[i] = name + " " + pal.dim(v)
		} else {
			out[i] = it
		}
	}
	return out
}

// excludedGroups : « base de données : immich/database, portabase/db », une entrée par raison, dans l'ordre d'arrivée.
func excludedGroups(facts []updater.Fact) []string {
	var reasons []string
	names := map[string][]string{}
	for _, f := range facts {
		if _, ok := names[f.Text]; !ok {
			reasons = append(reasons, f.Text)
		}
		names[f.Text] = append(names[f.Text], f.Who)
	}
	out := make([]string, len(reasons))
	for i, r := range reasons {
		out[i] = r + " : " + strings.Join(names[r], ", ")
	}
	return out
}

// wrapWords replie un texte à width colonnes (0 : pas de repli) ; un mot plus long qu'une ligne reste entier.
func wrapWords(s string, width int) []string {
	if width <= 0 || visible(s) <= width {
		return []string{s}
	}
	var lines []string
	line := ""
	for _, w := range strings.Fields(s) {
		if line != "" && visible(line)+1+visible(w) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	return append(lines, line)
}

// wrapItems : des éléments séparés par sep, repliés à width colonnes sans couper un élément.
func wrapItems(items []string, sep string, width int) []string {
	if len(items) == 0 {
		return nil
	}
	var lines []string
	line := items[0]
	for _, it := range items[1:] {
		if width > 0 && visible(line+sep+it) > width {
			lines = append(lines, line)
			line = it
			continue
		}
		line += sep + it
	}
	return append(lines, line)
}

func padRight(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-visible(s)))
}

var frenchMonths = []string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}

func frenchTime(t time.Time) string {
	return strconv.Itoa(t.Day()) + " " + frenchMonths[t.Month()-1] + " " + t.Format("15:04")
}
