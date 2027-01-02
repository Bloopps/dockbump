package cli

import (
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/plan"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/updater"
)

// Dessin du menu de `edit`, et la commande elle-même.

func padTo(s string, w int) string { return s + strings.Repeat(" ", max(0, w-visible(s))) }

// title : le fil des écrans (« Réglages › traefik › avancés »).
func (m *menu) title() string {
	parts := []string{"Réglages"}
	for _, sc := range m.screens[1:] {
		switch sc.kind {
		case screenTarget:
			switch {
			case sc.t.stack == "":
				parts = append(parts, "communs")
			case len(sc.t.services) == 0:
				parts = append(parts, sc.t.stack)
			default:
				parts = append(parts, strings.Join(sc.t.services, " + "))
			}
		case screenAdvanced:
			parts = append(parts, "avancés")
		case screenServices:
			parts = append(parts, "services")
		case screenAdd:
			parts = append(parts, "suivre une autre application")
		case screenList:
			parts = append(parts, strings.ToLower(sc.set.label))
		}
	}
	return strings.Join(parts, " › ")
}

// keysHelp : les touches utiles sur la ligne r.
func (m *menu) keysHelp(r menuRow) string {
	sc := m.top()
	keys := []string{"↑↓ naviguer"}
	add := func(s string) { keys = append(keys, s) }
	switch {
	case !r.pick:
	case r.act != nil:
		add("Entrée valider")
	case sc.kind == screenHome && r.stack != nil && r.stack.on:
		add("Entrée ouvrir")
		add("m mode")
		add("x ne plus suivre")
	case sc.kind == screenHome && r.stack != nil:
		add("x suivre de nouveau")
	case sc.kind == screenAdd:
		add("Entrée suivre")
	case sc.kind == screenList && r.item >= 0:
		add("Entrée modifier")
		add("x retirer")
	case sc.kind == screenList:
		add("Entrée ajouter")
	case r.sub != nil:
		if r.open != nil {
			add("Entrée ouvrir")
			add("m mode")
		}
		add("Espace suivre ou non")
	case r.open != nil:
		add("Entrée ouvrir")
	case r.set != nil:
		free := len(r.set.opts) == 0 && r.set.kind != kindBool
		if !free {
			add("←→ changer")
		}
		if r.set.ask != "" {
			add(map[bool]string{true: "Entrée saisir", false: "Entrée autre valeur"}[free])
		}
	}
	if r.set != nil && sc.kind != screenHome && sc.kind != screenList && m.cur[r.t.scopes()[0]][r.set.key] != nil {
		add("r valeur par défaut")
	}
	add("s enregistrer")
	if len(m.screens) > 1 {
		add("Échap retour")
	} else {
		add("q quitter")
	}
	return strings.Join(keys, " · ")
}

func (m *menu) lines(p palette, width int) []string {
	p = p.screen(width, wideFrame)
	inner := p.room(width, 5)
	out := []string{fit(p.title(m.title(), ""), "", width), p.bar("")}
	if p.frame {
		out[0] = p.top(p.badge()+" "+p.wrap("1", m.title()), "")
	}
	sc := m.top()
	rows := m.rows()
	sc.cur = m.valid(rows, sc.cur, 1)
	labelW, valueW := 0, 0
	for _, r := range rows {
		if r.value != "" || r.note != "" {
			labelW = max(labelW, utf8.RuneCountInString(r.label))
		}
		if r.note != "" { // une valeur longue sans note ne pousse pas les notes des autres hors du cadre
			valueW = max(valueW, utf8.RuneCountInString(textutil.CleanText(r.value, 200)))
		}
	}
	labelW, valueW = min(labelW, 30), min(valueW, 34)
	curLine := 2
	var cur menuRow
	for i, r := range rows {
		if r.label == "" {
			out = append(out, p.bar(""))
			continue
		}
		here, label := i == sc.cur && r.pick, textutil.CleanText(r.label, 200)
		value := textutil.CleanText(r.value, 200)
		changeable := r.set != nil && (len(r.set.opts) > 0 || r.set.kind == kindBool)
		if r.value != "" || r.note != "" {
			label = padTo(label, labelW)
		}
		shown := "  " + value + "  "
		if here {
			cur, curLine = r, len(out)
			label = p.picked(label)
			if changeable && sc.kind != screenHome {
				shown = "‹ " + value + " ›"
			}
		} else if !r.pick {
			label = p.dim(label)
		}
		if r.value == "" && r.note == "" {
			out = append(out, p.bar(p.row(here, fit(label, "", less(inner, 2)))))
			continue
		}
		pad := strings.Repeat(" ", max(0, valueW+4-visible(shown)))
		if r.set != nil && (r.set.key == keyMode || r.set.key == keyPlugins) || r.sub != nil {
			shown = p.valueColor(shown, value)
		}
		note := textutil.CleanText(r.note, 200)
		if strings.HasPrefix(note, unsavedMark) {
			note = p.warn(note)
		} else {
			note = p.dim(note)
		}
		out = append(out, p.bar(p.row(here, fit(label+" "+shown, pad+" "+note, less(inner, 2)))))
	}

	foot := []string{p.bar("")}
	wrap := func(s string, style func(string) string) {
		for _, l := range wrapWords(s, inner-1) { // fit coupe à inner-1
			foot = append(foot, p.bar(style(fit(l, "", inner))))
		}
	}
	if in := m.input; in != nil {
		wrap(in.ask+" :", p.accent)
		line, keys := tail(textutil.CleanText(in.buf, 500), inner-3)+p.wrap("7", " "), []string{"Entrée valider", "Échap annuler"}
		if in.dial != nil {
			line, keys = in.dial.line(p), append(in.dial.keys(), keys...)
		}
		foot = append(foot, p.bar(line))
		if in.dial != nil && in.dial.hours {
			wrap(hourlyNote, p.dim)
		}
		if in.err != "" {
			wrap("✗ "+in.err, p.bad)
		}
		return scrollWindow(p, m.height, 2, out, curLine, m.keysFoot(p, foot, keys, inner))
	}
	if h := cur.help; h != "" {
		if cur.set == nil || sc.kind == screenHome || sc.kind == screenList {
			wrap(h, p.dim)
		} else {
			if cur.set.adv { // la clé sert à qui modifie aussi le fichier
				h += " (" + cur.set.key + " dans le fichier de réglages)"
			}
			wrap(h, p.dim)
			if o := cur.set.optionHelp(m.value(m.cur, cur.t.scopes()[0], cur.set)); o != cur.set.help {
				wrap("→ "+cur.value+" : "+lowerFirst(o), p.accent)
			}
			if cur.set.key == keyGithub && m.github != "" {
				wrap(m.github, p.accent)
			}
			if why := m.blocked(cur.t, cur.set, "auto"); why != "" && m.msg != why {
				wrap(why, p.dim)
			}
		}
	}
	if m.msg != "" {
		if m.leaving { // une question : à part de l'aide
			foot = append(foot, p.bar(""))
		}
		wrap(m.msg, p.warn)
	}
	if n := m.pending(); n != "" && !m.leaving { // toujours visible : Échap revient en arrière sans enregistrer ni annuler
		foot = append(foot, p.bar(""))
		wrap("● "+n+". Pour enregistrer : touche s", p.warn)
	}
	foot = append(foot, p.bar(""))
	return scrollWindow(p, m.height, 2, out, curLine, m.keysFoot(p, foot, strings.Split(m.keysHelp(cur), " · "), inner))
}

// keysFoot termine l'écran par les touches utiles.
func (m *menu) keysFoot(p palette, foot, names []string, inner int) []string {
	if p.frame && m.input != nil {
		foot = append(foot, p.bar(""))
	}
	ks := p.keys(names, inner-1)
	for i, l := range ks {
		if l = fit(l, "", inner); i < len(ks)-1 || p.frame {
			foot = append(foot, p.bar(l))
		} else {
			foot = append(foot, p.end(l))
		}
	}
	if p.frame {
		foot = append(foot, p.end(""))
	}
	return foot
}

func lowerFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return strings.ToLower(string(r)) + s[n:]
}

// tail : la fin d'un texte trop long pour la ligne (là où l'on tape).
func tail(s string, width int) string {
	if r := []rune(s); width > 0 && len(r) > width {
		return "…" + string(r[len(r)-width+1:])
	}
	return s
}

// paint : un texte dans la couleur de son mode : prévenir en bleu, installer en jaune, ignorer estompé.
func (p palette) paint(mode, s string) string {
	switch mode {
	case "notify":
		return p.accent(s)
	case "auto":
		return p.warn(s)
	}
	return p.dim(s)
}

// valueColor : prévenir en bleu, auto en jaune (il installe), le reste estompé.
func (p palette) valueColor(s, value string) string {
	switch value {
	case "Prévenir", "Prévenir, sans contrôles":
		return p.accent(s)
	case "Installer automatiquement":
		return p.warn(s)
	}
	return p.dim(s)
}

// ── commande ──

// traefikInfos : par pile, les services Traefik dont la configuration est connue, et pourquoi leurs plugins ne peuvent pas
// passer en auto.
func traefikInfos(env *Env, run dockerx.Runner, detected []*stacks.Stack) map[string]traefikInfo {
	all := &config.Choices{}
	for _, st := range detected {
		all.Stacks = append(all.Stacks, &config.StackChoice{Name: st.Name, Services: map[string]*config.Rules{}})
	}
	out := map[string]traefikInfo{}
	for _, s := range plan.Build(all, detected, func(id string) stacks.TraefikInfo { return env.Traefik(run, id) }).Services {
		if s.TraefikConfig == "" {
			continue
		}
		i := out[s.Stack]
		i.services = append(i.services, s.Service)
		if i.problem == "" {
			i.problem = updater.TraefikAPIProblem(run, s)
		}
		out[s.Stack] = i
	}
	return out
}

// githubHint : le conseil pour « Lecture de GitHub », d'après la dernière vérification complète.
func githubHint(p paths.Paths) string {
	lists := 0
	if st, err := state.Load(p.State); err == nil && st.Github != nil {
		lists = st.Github.Lists
	}
	return updater.GithubHint(lists, hasGithubToken(p))
}

func hasGithubToken(p paths.Paths) bool {
	b, err := os.ReadFile(p.GithubToken)
	return err == nil && strings.TrimSpace(string(b)) != ""
}

// menuCmd : `edit` au terminal. Le menu, le résumé, la confirmation, puis la même écriture que les autres commandes
// (sauvegarde, relecture, ancien fichier remis si elle échoue).
func menuCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	p := toolPaths(env, g)
	if err := trusted(env, g, p); err != nil {
		return 0, err
	}
	orig, err := os.ReadFile(p.Config)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, config.Absent(p.Config)
		}
		return 0, err
	}
	if _, err := checkChoices(orig); err != nil {
		log(newPalette(env).failure("Le fichier de réglages n'est pas valide.\n" + err.Error() + "\nPour le corriger :\n  sudo dockbump edit --fichier"))
		return 1, nil
	}
	pal := newPalette(env)
	log(pal.dim(" Détection des applications…"))
	run := env.NewRunner(g.dryRun, func(string) {})
	detected, err := env.Detect(run, nil)
	if err != nil {
		return 0, err
	}
	m, err := newMenu(string(orig), detected, traefikInfos(env, run, detected))
	if err != nil {
		return 0, err
	}
	m.github = githubHint(p)
	if len(sub.names) > 0 {
		if !m.openStack(sub.names[0]) {
			name := textutil.CleanText(sub.names[0], 64)
			log(pal.failure("L'application " + name + " n'est pas suivie.\nPour la suivre :\n  sudo dockbump add " + name))
			return 1, nil
		}
	}
	pr := newPrompter(env)
	for {
		if err := env.EditMenu(pal, m); err != nil {
			if !errors.Is(err, errQuit) {
				return 0, err
			}
			log(" Rien n'a été modifié.")
			return 0, nil
		}
		text, err := m.apply(string(orig))
		if err == nil {
			_, err = checkChoices([]byte(text))
		}
		if err != nil {
			m.msg = "Rien n'a été enregistré : " + err.Error()
			continue
		}
		log("")
		for _, l := range m.summary(pal) {
			log(l)
		}
		if !g.dryRun && !sub.flags["--yes"] && !pr.yes("Enregistrer ?") {
			m.msg = "Rien n'a été enregistré. Vos changements sont toujours là."
			continue
		}
		locked := false
		code, err := withConfigLock(p, func(string) {}, func(now []byte) (int, error) {
			locked = true
			if string(now) != string(orig) {
				log(pal.failure(changedText + "\nPour recommencer :\n  sudo dockbump edit"))
				return 1, nil
			}
			code, err := applyEdit(env, g, p.Config, pr, true, now, []byte(text), log, func() {})
			if gone := m.removed(); err == nil && code == 0 && !g.dryRun && len(gone) > 0 {
				err = purgeState(p.State, gone)
			}
			return code, err
		})
		if err != nil {
			return 0, err
		}
		if !locked {
			m.msg = "Une vérification est en cours. Appuyez de nouveau sur s dans un instant."
			continue
		}
		if code == 0 && !g.dryRun {
			log(pal.success(savedText))
			scheduleHint(env, run, pal, log)
			if added := m.added(); len(added) > 0 {
				offerLogins(env, p, run, detected, added, !sub.flags["--yes"], log)
			}
		}
		return code, nil
	}
}

// openStack ouvre directement l'écran d'une pile suivie.
func (m *menu) openStack(name string) bool {
	st := m.stackOf(name)
	if st == nil || !st.orig {
		return false
	}
	for i, r := range m.rows() {
		if r.stack == st {
			m.top().cur = i
		}
	}
	m.screens = append(m.screens, &screen{kind: screenTarget, t: target{stack: name}})
	return true
}
