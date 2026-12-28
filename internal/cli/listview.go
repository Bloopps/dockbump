package cli

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Bloopps/dockbump/internal/sources"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Affichage de `list`. Par défaut, une ligne par application : son mode et ce qui sort de l'ordinaire (services non suivis ou
// d'un autre mode, pause, erreur). Avec --details, chaque service : image, dépôt GitHub, dossier. Hors terminal, les mêmes
// textes sans cadre ni couleur.

func renderList(p palette, out []listStack, details, all bool, log func(string)) {
	p = p.screen(p.width, wideFrame)
	var on, off []listStack
	for _, s := range out {
		if s.Followed {
			on = append(on, s)
		} else {
			off = append(off, s)
		}
	}
	log = spaced(p, log)
	switch {
	case len(on) == 0:
		log(p.message(p.dim("·"), "Aucune application n'est suivie.\nPour en suivre une :\n  sudo dockbump add APPLICATION"))
	case details:
		for _, s := range on {
			detailBlock(p, s, log)
		}
	default:
		rows := make([]listRow, len(on))
		for i, s := range on {
			rows[i] = summaryRow(s)
		}
		listBlock(p, "Applications suivies", rows, log)
	}
	if all && len(off) > 0 {
		rows := make([]listRow, len(off))
		for i, s := range off {
			rows[i] = listRow{name: s.Name, notes: []string{offNote(s)}}
		}
		listBlock(p, "Applications non suivies", rows, log)
	}
	if !p.tty {
		return
	}
	hint := func(label, cmd string) { log(" " + p.dim(padRight(label, 30)) + p.strong(cmd)) }
	log("")
	if !details && len(on) > 0 {
		hint("Détail de chaque service", "sudo dockbump list --details")
	}
	if !all {
		hint("Applications non suivies", "sudo dockbump list --all")
	} else if len(off) > 0 {
		hint("Suivre une application", "sudo dockbump add APPLICATION")
	}
}

// spaced : au terminal, une ligne vide avant la première.
func spaced(p palette, log func(string)) func(string) {
	first := p.tty
	return func(s string) {
		if first {
			first = false
			log("")
		}
		log(s)
	}
}

type listRow struct {
	name, mode string
	notes      []string
	problems   []string
}

// summaryRow : une application en une ligne. Son mode est celui de la plupart de ses services ; les autres sont nommés.
func summaryRow(s listStack) listRow {
	r := listRow{name: s.Name}
	if s.Problem != "" {
		r.problems = append(r.problems, s.Problem)
	}
	count, held, followed, off := map[string]int{}, []string{}, []listService{}, 0
	for _, v := range s.Services {
		name := strings.TrimPrefix(v.Name, s.Name+"/")
		switch {
		case v.Error:
			r.problems = append(r.problems, name+" : "+v.Reason)
			continue
		case !v.Followed:
			off++
			continue
		}
		followed = append(followed, v)
		count[v.Mode]++
		if v.Held {
			held = append(held, name)
		}
		if v.LastError != "" {
			r.problems = append(r.problems, name+" : "+v.LastError)
		}
	}
	if len(followed) == 0 {
		if off > 0 {
			r.notes = append(r.notes, "aucun service suivi")
		}
		return r
	}
	mode := followed[0].Mode
	for _, m := range []string{"notify", "auto", "manual"} {
		if count[m] > count[mode] {
			mode = m
		}
	}
	r.mode = mode
	n := fmt.Sprintf("%d %s", len(followed), plural(len(followed), "service", "services"))
	if off > 0 {
		n += fmt.Sprintf(", %d %s", off, plural(off, "non suivi", "non suivis"))
	}
	if len(held) == len(followed) {
		r.notes = append(r.notes, "en pause")
	} else if len(held) > 0 {
		r.notes = append(r.notes, "en pause : "+strings.Join(held, ", "))
	}
	r.notes = append(r.notes, n)
	for _, m := range []string{"notify", "auto", "manual"} {
		if m == mode || count[m] == 0 {
			continue
		}
		var names []string
		for _, v := range followed {
			if v.Mode == m {
				names = append(names, strings.TrimPrefix(v.Name, s.Name+"/"))
			}
		}
		r.notes = append(r.notes, modeWord(m)+" : "+strings.Join(names, ", "))
	}
	return r
}

// offNote : ce que contient une application non suivie, ou pourquoi elle ne peut pas l'être.
func offNote(s listStack) string {
	var reasons []string
	for _, v := range s.Services {
		if v.Reason == "" {
			return fmt.Sprintf("%d %s", len(s.Services), plural(len(s.Services), "service", "services"))
		}
		if r := shortReason(v.Reason); !slices.Contains(reasons, r) {
			reasons = append(reasons, r)
		}
	}
	return "ne peut pas être suivie : " + cmp.Or(strings.Join(reasons, ", "), "aucun service")
}

func listBlock(p palette, title string, rows []listRow, log func(string)) {
	if !p.tty {
		log(fmt.Sprintf("%s : %d", title, len(rows)))
		for _, r := range rows {
			parts := slices.Clone(r.notes)
			if r.mode != "" {
				parts = append([]string{modeWord(r.mode)}, parts...)
			}
			log(strings.TrimSuffix("  "+r.name+" : "+strings.Join(parts, " · "), " : "))
			for _, pb := range r.problems {
				log("    ✗ " + pb)
			}
		}
		return
	}
	nameW, modeW := 0, 0
	for _, r := range rows {
		nameW, modeW = max(nameW, visible(r.name)), max(modeW, visible(modeWord(r.mode)))
	}
	nameW = min(nameW, 26)
	log(p.title(title, strconv.Itoa(len(rows))))
	for _, r := range rows {
		head := padTo(clip(r.name, nameW), nameW)
		if modeW > 0 {
			head += "  " + padTo(p.paint(r.mode, modeWord(r.mode)), modeW)
		}
		for i, l := range wrapItems(r.notes, " · ", max(20, p.inner()-visible(head)-2)) {
			if i > 0 {
				head = strings.Repeat(" ", visible(head))
			}
			log(p.bar(head + "  " + p.dim(l)))
		}
		if len(r.notes) == 0 {
			log(p.bar(head))
		}
		for _, pb := range r.problems {
			problemLine(p, "  ", pb, log)
		}
	}
	log(p.end(""))
}

// problemLine : « ✗ ce qui ne va pas », replié sous lui-même.
func problemLine(p palette, margin, text string, log func(string)) {
	for i, l := range wrapWords(textutil.CleanText(text, 600), max(20, p.inner()-visible(margin)-2)) {
		mark := "  "
		if i == 0 {
			mark = p.bad("✗") + " "
		}
		log(p.bar(margin + mark + l))
	}
}

// detailBlock : tout ce qui est connu d'une application, service par service.
func detailBlock(p palette, s listStack, log func(string)) {
	if !p.tty {
		log(s.Name)
		if s.Dir != "" {
			log("  dossier " + s.Dir)
		}
		if s.Problem != "" {
			log("  ✗ " + s.Problem)
		}
		for _, v := range s.Services {
			head, lines, problem := serviceLines(v)
			log("  " + strings.TrimPrefix(v.Name, s.Name+"/") + " : " + head)
			for _, l := range lines {
				log("      " + l)
			}
			if problem != "" {
				log("      ✗ " + problem)
			}
		}
		return
	}
	log(p.title(s.Name, ""))
	if s.Dir != "" {
		log(p.bar(p.dim("dossier " + s.Dir)))
	}
	if s.Problem != "" {
		problemLine(p, "", s.Problem, log)
	}
	nameW := 0
	for _, v := range s.Services {
		nameW = max(nameW, visible(strings.TrimPrefix(v.Name, s.Name+"/")))
	}
	nameW = min(nameW, 24)
	for _, v := range s.Services {
		head, lines, problem := serviceLines(v)
		name := strings.TrimPrefix(v.Name, s.Name+"/")
		room := max(20, p.inner()-nameW-2)
		for i, l := range wrapWords(head, room) {
			if i > 0 {
				name = ""
			}
			if v.Followed {
				l = p.paint(v.Mode, l)
			} else {
				l = p.dim(l)
			}
			log(p.bar(padTo(clip(name, nameW), nameW) + "  " + l))
		}
		margin := strings.Repeat(" ", nameW+2)
		for _, l := range lines {
			for _, w := range wrapWords(l, room) {
				log(p.bar(margin + p.dim(w)))
			}
		}
		if problem != "" {
			problemLine(p, margin, problem, log)
		}
	}
	log(p.end(""))
}

// serviceLines : un service : son mode, ses détails, et ce qui ne va pas.
func serviceLines(v listService) (head string, lines []string, problem string) {
	switch {
	case v.Error:
		return "ne peut pas être vérifié", nil, v.Reason
	case !v.Followed:
		return "non suivi : " + v.Reason, nil, ""
	}
	parts := []string{modeWord(v.Mode)}
	if v.Mode == "auto" { // délai et plage ne jouent que sur les installations faites par l'outil
		parts = append(parts, "délai "+textutil.FmtDuration(v.DelaySeconds), v.Window)
	}
	if v.Held {
		parts = append(parts, "en pause")
	}
	if v.Image != "" {
		lines = append(lines, "image "+v.Image)
	}
	switch {
	case v.Repo != "" && v.RepoSource == "":
		lines = append(lines, "dépôt GitHub "+v.Repo+" (choisi dans les réglages)")
	case v.Repo != "" && v.RepoLevel == string(sources.Certain):
		lines = append(lines, "dépôt GitHub "+v.Repo)
	case v.Repo != "":
		lines = append(lines, "dépôt GitHub "+v.Repo+" (à confirmer, trouvé par : "+v.RepoSource+")")
	case v.RepoLevel != "":
		lines = append(lines, "dépôt GitHub introuvable")
	default:
		lines = append(lines, "dépôt GitHub recherché à la prochaine vérification")
	}
	if !v.Notes {
		lines = append(lines, "notes de version non lues")
	}
	if v.TraefikConfig != "" {
		lines = append(lines, "configuration Traefik "+v.TraefikConfig)
	}
	if v.Group != "" {
		lines = append(lines, "mis à jour avec les services de la même image ("+v.Group+")")
	}
	if len(v.OtherDirs) > 0 {
		lines = append(lines, "autres conteneurs du même nom, non suivis : "+strings.Join(v.OtherDirs, ", "))
	}
	return strings.Join(parts, " · "), lines, v.LastError
}
