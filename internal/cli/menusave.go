package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// Ce que le menu de `edit` enregistre : le résumé en clair, et le nouveau texte du fichier (seules les clés changées
// bougent).

// change : un réglage changé, en clair.
type change struct {
	label, before, after string
}

func (c change) String() string { return c.label + " : " + c.before + " → " + c.after }

// changesOf : les réglages changés d'une cible.
func (m *menu) changesOf(t target) []change {
	var out []change
	for _, s := range settingsList {
		if len(t.services) > 1 && (s.key == keyURL || s.key == keyCodes) {
			continue // propres à chaque service : voir stackChanges
		}
		diff := false
		for _, sc := range t.scopes() {
			diff = diff || !s.same(m.orig[sc][s.key], m.cur[sc][s.key])
		}
		if !diff {
			continue
		}
		before, _ := m.text(m.orig, t, s)
		after, _ := m.text(m.cur, t, s)
		if sc := t.scopes()[0]; m.cur[sc][s.key] == nil {
			_, from := m.inherited(m.cur, sc, s)
			after += " (" + from + ")"
		}
		out = append(out, change{s.label, before, after})
	}
	return out
}

// serviceTargets : les services d'une pile, groupés comme à l'écran, puis ceux du fichier que rien ne détecte.
func (st *menuStack) serviceTargets() []target {
	var out []target
	seen := map[string]bool{}
	for _, sr := range st.subs() {
		out = append(out, target{st.name, sr.names})
		for _, n := range sr.names {
			seen[n] = true
		}
	}
	for _, n := range st.services {
		if !seen[n] {
			out = append(out, target{st.name, []string{n}})
		}
	}
	return out
}

// stackChanges : ce qui change dans une pile suivie avant et après, services compris.
func (m *menu) stackChanges(st *menuStack) []string {
	if st.orig != st.on {
		if !st.on {
			return []string{"ne sera plus suivie. Ses conteneurs ne sont pas modifiés."}
		}
	} else if !st.on {
		return nil
	}
	var out []string
	if !st.orig {
		mode, _ := m.text(m.cur, target{stack: st.name}, settingOf(keyMode))
		out = append(out, "sera suivie. Mode : "+mode)
	}
	for _, c := range m.changesOf(target{stack: st.name}) {
		if !st.orig && c.label == settingOf(keyMode).label {
			continue // déjà dit
		}
		out = append(out, c.String())
	}
	for _, n := range st.ign {
		if !slices.Contains(st.ignOrig, n) {
			l := n + " : ne sera plus suivi"
			if len(m.orig[scope{st.name, n}]) > 0 {
				l += ", ses réglages sont supprimés"
			}
			out = append(out, l)
		}
	}
	for _, n := range st.ignOrig {
		if !slices.Contains(st.ign, n) {
			if st.known(n) {
				out = append(out, n+" : sera suivi")
			} else {
				out = append(out, n+" : retiré de la liste des services non suivis")
			}
		}
	}
	for _, t := range st.serviceTargets() {
		if slices.ContainsFunc(t.services, func(n string) bool { return slices.Contains(st.ign, n) }) {
			continue
		}
		name := strings.Join(t.services, " + ")
		if m.orig[t.scopes()[0]] != nil && m.cur[t.scopes()[0]] == nil {
			out = append(out, name+" : ses réglages sont supprimés")
			continue
		}
		for _, c := range m.changesOf(t) {
			out = append(out, name+" · "+c.String())
		}
		if len(t.services) == 1 {
			continue
		}
		for _, n := range t.services {
			for _, c := range m.changesOf(target{st.name, []string{n}}) {
				if c.label == settingOf(keyURL).label || c.label == settingOf(keyCodes).label {
					out = append(out, n+" · "+c.String())
				}
			}
		}
	}
	return out
}

func (m *menu) changeCount() int {
	n := len(m.changesOf(target{}))
	for _, st := range m.stacks {
		n += len(m.stackChanges(st))
	}
	return n
}

// autoServices : les services suivis dont le mode (ou celui des plugins) est « auto », par « pile/service » (ou la pile,
// si ses services ne sont pas connus). before : selon le fichier.
func (m *menu) autoServices(key string, before bool) map[string]string {
	out := map[string]string{}
	vs := m.cur
	if before {
		vs = m.orig
	}
	for _, st := range m.stacks {
		on, ign := st.on, st.ign
		if before {
			on, ign = st.orig, st.ignOrig
		}
		if !on {
			continue
		}
		names := map[string]scope{}
		for _, sr := range st.subs() {
			for _, n := range sr.names {
				if !slices.Contains(ign, n) {
					names[n] = scope{st.name, n}
				}
			}
		}
		if len(names) == 0 {
			names[""] = scope{stack: st.name}
		}
		for n, sc := range names {
			if key == keyPlugins && !slices.Contains(st.traefik, n) {
				continue
			}
			if m.value(vs, sc, settingOf(key))[0] != "auto" {
				continue
			}
			label := st.name
			if len(names) > 1 {
				label += "/" + n
			}
			d, h := settingOf(keyDelay), settingOf(keyHours)
			out[label] = "après " + d.show(m.value(vs, sc, d)) + ", " + lowerFirst(h.show(m.value(vs, sc, h)))
		}
	}
	return out
}

// summary : le résumé montré avant d'écrire.
func (m *menu) summary(p palette) []string {
	p = p.screen(p.width, wideFrame)
	out := []string{p.title("Changements", ""), p.bar("")}
	add := func(l string, style func(string) string) {
		if !p.frame {
			out = append(out, p.bar("  "+style(l)))
			return
		}
		for _, t := range wrapWords(l, p.text()-2) {
			out = append(out, p.bar("  "+style(t)))
		}
	}
	section := func(name string, lines []string) {
		if len(lines) == 0 {
			return
		}
		out = append(out, p.bar(p.accent(name)))
		for _, l := range lines {
			add(textutil.CleanText(l, 300), func(s string) string { return s })
		}
	}
	var root []string
	for _, c := range m.changesOf(target{}) {
		root = append(root, c.String())
	}
	section(commonLabel, root)
	for _, st := range m.stacks {
		section(st.name, m.stackChanges(st))
	}
	was, now := m.autoServices(keyMode, true), m.autoServices(keyMode, false)
	var auto []string
	for _, n := range slices.Sorted(maps.Keys(now)) {
		if _, ok := was[n]; !ok {
			auto = append(auto, n+", "+now[n])
		}
	}
	pw, pn := m.autoServices(keyPlugins, true), m.autoServices(keyPlugins, false)
	for _, n := range slices.Sorted(maps.Keys(pn)) {
		if _, ok := pw[n]; !ok {
			auto = append(auto, "plugins de "+n+", si les contrôles réussissent (Traefik redémarre)")
		}
	}
	if t := settingOf(keyTool); m.value(m.cur, scope{}, t)[0] == "auto" && m.value(m.orig, scope{}, t)[0] != "auto" {
		auto = append(auto, "les corrections de dockbump lui-même")
	}
	if len(auto) > 0 {
		out = append(out, p.bar(""), p.bar(p.warn("⚠ Seront désormais installés automatiquement :")))
		for _, l := range auto {
			add(l, p.warn)
		}
	}
	return append(out, p.end(""))
}

// removed : les piles qui ne seront plus suivies.
func (m *menu) removed() []string {
	var out []string
	for _, st := range m.stacks {
		if st.orig && !st.on {
			out = append(out, st.name)
		}
	}
	return out
}

// added : les piles que ce menu commence à suivre.
func (m *menu) added() []string {
	var out []string
	for _, st := range m.stacks {
		if st.on && !st.orig {
			out = append(out, st.name)
		}
	}
	return out
}

// apply : le nouveau texte du fichier.
func (m *menu) apply(text string) (string, error) {
	var err error
	step := func(f func(string) (string, error)) {
		if err == nil {
			var next string
			if next, err = f(text); err == nil {
				text = next
			}
		}
	}
	if gone := m.removed(); len(gone) > 0 {
		text = removeStacks(text, gone)
	}
	write := func(sc scope) {
		for _, s := range settingsList { // d'abord ce qui s'écrit : une table qui garde une clé n'est pas recréée
			if v := m.cur[sc][s.key]; v != nil && !s.same(v, m.orig[sc][s.key]) {
				step(func(t string) (string, error) { return setKey(t, sc, s.key, s.encode(v)) })
			}
		}
		for _, s := range settingsList {
			if m.cur[sc][s.key] == nil && m.orig[sc][s.key] != nil {
				step(func(t string) (string, error) { return unsetKey(t, sc, s.key) })
			}
		}
	}
	write(scope{})
	for _, st := range m.stacks {
		if !st.on {
			continue
		}
		sc := scope{stack: st.name}
		if !st.orig {
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
			text += "\n" + sc.header() + "\n"
		}
		write(sc)
		for _, n := range st.services { // tables retirées avant « ignorer » : les deux ensemble seraient refusés
			if m.orig[scope{st.name, n}] != nil && (m.cur[scope{st.name, n}] == nil || slices.Contains(st.ign, n)) {
				step(func(t string) (string, error) { return removeTable(t, scope{st.name, n}) })
			}
		}
		if !slices.Equal(st.ign, st.ignOrig) {
			step(func(t string) (string, error) {
				if len(st.ign) == 0 {
					return unsetKey(t, sc, "ignorer")
				}
				return setKey(t, sc, "ignorer", tomlList(st.ign))
			})
		}
		for _, t := range st.serviceTargets() {
			for _, ssc := range t.scopes() {
				if m.cur[ssc] != nil && !slices.Contains(st.ign, ssc.service) {
					write(ssc)
				}
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("modification impossible : %w", err)
	}
	return text, nil
}
