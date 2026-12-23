package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/tomlmini"
)

// ── questions ──

// prompter lit les réponses de l'utilisateur sur l'entrée standard (un tube dans les tests).
type prompter struct {
	r    *bufio.Reader
	out  io.Writer
	drop func() bool // oublie ce qui a été tapé avant la question (terminal seulement) ; vrai s'il l'a fait
}

func newPrompter(env *Env) *prompter {
	return &prompter{r: env.reader(), out: env.Stdout, drop: env.DropTypeAhead}
}

var errNoAnswer = errors.New("pas de réponse sur l'entrée standard")

func (p *prompter) ask(question string) (string, error) {
	// Une touche Entrée pressée pendant une attente (installation, détection) ne doit pas répondre à la question
	// suivante à la place de l'utilisateur.
	if p.drop != nil && p.drop() {
		_, _ = p.r.Discard(p.r.Buffered()) // ne peut pas échouer : on ne jette que ce qui est déjà en mémoire
	}
	fmt.Fprint(p.out, question)
	line, err := p.r.ReadString('\n')
	if err != nil && (err != io.EOF || line == "") {
		fmt.Fprintln(p.out)
		return "", errNoAnswer
	}
	return strings.TrimSpace(line), nil
}

// hidden lit une réponse sans l'afficher au terminal ; hors terminal, la ligne suivante de l'entrée standard.
func (p *prompter) hidden(env *Env, question string) (string, error) {
	if !env.IsTerminal(env.Stdin) {
		return p.ask(question)
	}
	if p.drop != nil && p.drop() {
		_, _ = p.r.Discard(p.r.Buffered()) // ne peut pas échouer : on ne jette que ce qui est déjà en mémoire
	}
	return env.ReadHidden(question)
}

func (p *prompter) yes(question string) bool {
	a, err := p.ask(question + " [o/N] ")
	if err != nil {
		return false
	}
	switch strings.ToLower(a) {
	case "o", "oui", "y", "yes":
		return true
	}
	return false
}

// ── écriture sûre du fichier de configuration ──

// unifiedDiff : un seul bloc qui couvre tout ce qui change (assez pour un ajout, un retrait ou une édition).
func unifiedDiff(name, a, b string) string {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	x, y := split(a), split(b)
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	if pre == len(x) && pre == len(y) {
		return ""
	}
	const ctx = 3
	from := max(0, pre-ctx)
	endX, endY := len(x)-suf+min(ctx, suf), len(y)-suf+min(ctx, suf)
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s (modifié)\n@@ -%d,%d +%d,%d @@\n", name, name, from+1, endX-from, from+1, endY-from)
	for _, l := range x[from:pre] {
		sb.WriteString(" " + l + "\n")
	}
	for _, l := range x[pre : len(x)-suf] {
		sb.WriteString("-" + l + "\n")
	}
	for _, l := range y[pre : len(y)-suf] {
		sb.WriteString("+" + l + "\n")
	}
	for _, l := range x[len(x)-suf : endX] {
		sb.WriteString(" " + l + "\n")
	}
	return sb.String()
}

// writeLike écrit un fichier de façon atomique avec les droits et le propriétaire d'un fichier de référence.
func writeLike(path string, data []byte, ref os.FileInfo) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".edit-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, ref.Mode().Perm()); err != nil {
		return err
	}
	if st, ok := ref.Sys().(*syscall.Stat_t); ok {
		if err := os.Chown(tmp, int(st.Uid), int(st.Gid)); err != nil && !errors.Is(err, syscall.EPERM) {
			return err
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// checkChoices relit un texte de configuration avec le même code que les passages.
func checkChoices(data []byte) (*config.Choices, error) {
	doc, err := tomlmini.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("configuration illisible : %w", err)
	}
	c, err := config.ParseChoices(doc)
	if err != nil {
		var ce *config.Error
		if errors.As(err, &ce) {
			return nil, errors.New(ce.Msg)
		}
		return nil, err
	}
	return c, nil
}

// applyEdit montre l'aperçu, demande confirmation, sauvegarde l'ancien fichier, écrit le nouveau, le relit et le valide ;
// si la relecture échoue, l'ancien fichier est remis en place. Renvoie le code de sortie.
func applyEdit(env *Env, g globals, path string, p *prompter, yes bool, oldData, newData []byte, log func(string)) (int, error) {
	return applyEditShown(env, g, path, p, yes, oldData, newData, log, nil, "Écrire ces changements ?")
}

// applyEditShown : applyEdit, l'aperçu donné par show à la place du diff (nil : le diff), avec sa propre question.
func applyEditShown(env *Env, g globals, path string, p *prompter, yes bool, oldData, newData []byte, log func(string), show func(), question string) (int, error) {
	if _, err := checkChoices(newData); err != nil {
		log("refusé : le fichier obtenu serait invalide, rien n'est écrit : " + err.Error())
		return 1, nil
	}
	diff := unifiedDiff(path, string(oldData), string(newData))
	if diff == "" {
		log("aucun changement")
		return 0, nil
	}
	if show != nil {
		show()
	} else {
		fmt.Fprint(env.Stdout, diff)
	}
	if g.dryRun {
		log("[simulation] rien n'est écrit")
		return 0, nil
	}
	if !yes && !p.yes(question) {
		log("annulé, rien n'est écrit")
		return 1, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	stamp := env.Now().Format("20060102-150405")
	backup := path + ".bak-" + stamp
	for i := 2; ; i++ {
		if _, err := os.Lstat(backup); errors.Is(err, os.ErrNotExist) {
			break
		}
		backup = fmt.Sprintf("%s.bak-%s-%d", path, stamp, i)
	}
	if err := writeLike(backup, oldData, info); err != nil {
		return 0, fmt.Errorf("sauvegarde impossible, rien n'est écrit : %w", err)
	}
	if err := writeLike(path, newData, info); err != nil {
		return 0, fmt.Errorf("écriture impossible (l'ancien fichier est intact) : %w", err)
	}
	if _, err := env.LoadChoices(path); err != nil {
		if rerr := writeLike(path, oldData, info); rerr != nil {
			return 0, fmt.Errorf("fichier écrit invalide et ancien fichier non remis : %w ; copie : %s", rerr, backup)
		}
		log("annulé : le fichier relu est invalide, l'ancien est remis en place : " + err.Error())
		return 1, nil
	}
	if show != nil { // init dit ensuite lui-même que c'est enregistré
		log("copie de l'ancien fichier : " + backup)
		return 0, nil
	}
	log(fmt.Sprintf("écrit : %s (sauvegarde : %s)", path, backup))
	return 0, nil
}

// withConfigLock prend le verrou de passage pendant la modification, puis relit le fichier sous le verrou.
func withConfigLock(p paths.Paths, log func(string), f func(data []byte) (int, error)) (int, error) {
	unlock, err := lock(p.Lock)
	if err != nil {
		if errors.Is(err, errBusy) {
			log("un passage est en cours : réessayez dans un instant, rien n'est modifié")
			return 1, nil
		}
		return 0, err
	}
	defer unlock()
	data, err := os.ReadFile(p.Config)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, config.Absent(p.Config)
		}
		return 0, err
	}
	return f(data)
}

func trusted(env *Env, g globals, p paths.Paths) error {
	if g.allowUntrusted {
		return nil
	}
	if _, err := os.Stat(p.Config); err != nil {
		return nil // absent : dit plus loin
	}
	return env.CheckTrusted(p.Config)
}

// ── texte des tables de pile ──

var headerRE = regexp.MustCompile(`^\s*\[\s*("[^"]*"|[A-Za-z0-9_-]+)\s*(?:\.\s*("[^"]*"|[A-Za-z0-9_-]+)\s*)?\]\s*(?:#.*)?$`)

func unquote(k string) string {
	if strings.HasPrefix(k, `"`) {
		if u, err := strconv.Unquote(k); err == nil {
			return u
		}
	}
	return k
}

// removeStacks retire les tables [pile] et [pile.service] des piles nommées, avec les commentaires collés au-dessus de
// chaque en-tête et les lignes vides qui les séparent de la table suivante. Le reste du fichier est conservé tel quel.
func removeStacks(text string, names []string) string {
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	type section struct {
		start, header int
		stack         string
	}
	var secs []section
	for i, l := range lines {
		m := headerRE.FindStringSubmatch(strings.TrimRight(l, "\r\n"))
		if m == nil {
			continue
		}
		start := i
		for start > 0 && strings.HasPrefix(strings.TrimSpace(lines[start-1]), "#") {
			start--
		}
		secs = append(secs, section{start: start, header: i, stack: unquote(m[1])})
	}
	drop := make([]bool, len(lines))
	for i, s := range secs {
		if !slices.Contains(names, s.stack) {
			continue
		}
		end := len(lines)
		if i+1 < len(secs) {
			end = secs[i+1].start
		}
		for j := s.start; j < end; j++ { // avec la ligne vide d'avant la table suivante : la séparation reste
			drop[j] = true
		}
	}
	// fin de fichier retirée : les lignes vides qui la précédaient partent aussi (add puis delete rend le fichier d'origine)
	if n := len(lines); n > 0 && drop[n-1] {
		j := n - 1
		for j >= 0 && drop[j] {
			j--
		}
		for j >= 0 && strings.TrimSpace(lines[j]) == "" {
			drop[j] = true
			j--
		}
	}
	var sb strings.Builder
	for i, l := range lines {
		if !drop[i] {
			sb.WriteString(l)
		}
	}
	return sb.String()
}

// tomlQuote : chaîne TOML entre guillemets.
func tomlQuote(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			sb.WriteByte('\\')
			sb.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&sb, "\\u%04X", r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// stackBlock : texte d'une table de pile ajoutée par add / init.
func stackBlock(name, mode string) string {
	if mode == "" || mode == "notify" {
		return "\n[" + name + "]\n"
	}
	return "\n[" + name + "]\nmode = " + tomlQuote(mode) + "\n"
}

// ── edit ──

// defaultEditors : éditeurs essayés quand ni $VISUAL ni $EDITOR n'est défini (sudo les retire souvent). nano d'abord (choix du
// propriétaire) ; « editor » est celui choisi par le système sur Debian et Ubuntu.
var defaultEditors = []string{"nano", "editor", "vi"}

// defaultEditor : le premier éditeur installé ("" : aucun).
func defaultEditor() string {
	for _, e := range defaultEditors {
		if _, err := exec.LookPath(e); err == nil {
			return e
		}
	}
	return ""
}

// runEditor ouvre un fichier dans l'éditeur de l'utilisateur ($VISUAL, puis $EDITOR, puis nano à défaut), branché sur
// son terminal. La variable est découpée en mots (« code -w ») ; aucun shell n'est lancé.
func (e *Env) runEditor(path string) error {
	spec := e.Getenv("VISUAL")
	if strings.TrimSpace(spec) == "" {
		spec = e.Getenv("EDITOR")
	}
	argv := strings.Fields(spec)
	if len(argv) == 0 {
		def := defaultEditor()
		if def == "" {
			return errors.New("aucun éditeur trouvé (" + strings.Join(defaultEditors, ", ") + ") : installer nano, ou « sudo env EDITOR=<éditeur> dockbump edit »")
		}
		argv = []string{def}
	}
	cmd := exec.Command(argv[0], append(argv[1:], path)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, e.Stdout, e.Stderr
	return cmd.Run()
}

// editCmd ouvre une copie de la configuration dans l'éditeur, puis applique le résultat : validation, aperçu,
// confirmation, sauvegarde, écriture atomique, relecture. Si le fichier a changé pendant l'édition, rien n'est écrit.
// Au terminal, `edit` ouvre plutôt le menu ; --fichier garde l'éditeur.
func editCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	if env.EditMenu != nil && !sub.flags["--fichier"] {
		return menuCmd(env, g, sub, log)
	}
	if len(sub.names) > 0 {
		return 0, usagef("edit PILE ouvre le menu, qui demande un terminal ; le fichier s'ouvre en entier : edit --fichier")
	}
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
	dir, err := os.MkdirTemp("", "dockbump-edit-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(tmp, orig, 0o600); err != nil {
		return 0, err
	}
	pr := newPrompter(env)
	var edited []byte
	for {
		if err := env.Edit(tmp); err != nil {
			log("éditeur terminé en erreur, rien n'est écrit : " + err.Error())
			return 1, nil
		}
		if edited, err = os.ReadFile(tmp); err != nil {
			return 0, err
		}
		_, cerr := checkChoices(edited)
		if cerr == nil {
			break
		}
		log("le fichier édité est invalide : " + cerr.Error())
		if !pr.yes("Rouvrir l'éditeur ?") {
			log("annulé, rien n'est écrit")
			return 1, nil
		}
	}
	return withConfigLock(p, log, func(now []byte) (int, error) {
		if string(now) != string(orig) {
			log("refusé : la configuration a changé pendant l'édition, rien n'est écrit (relancez edit)")
			return 1, nil
		}
		return withHint(env, g, now, p.Config, log)(applyEdit(env, g, p.Config, pr, sub.flags["--yes"], now, edited, log))
	})
}

// ── add ──

// addCmd suit une ou plusieurs piles de plus : une table [pile] (mode notify par défaut ; auto seulement si demandé).
// La pile doit exister sur l'hôte (projet Compose détecté).
func addCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	mode := "notify"
	if v := sub.values["--mode"]; len(v) > 0 {
		mode = v[len(v)-1]
	}
	if !slices.Contains(config.Modes, mode) {
		return 0, usagef("add : --mode doit être l'un de : %s", strings.Join(config.Modes, ", "))
	}
	for _, n := range sub.names {
		if !config.StackNameRE.MatchString(n) {
			return 0, usagef("add : %s n'est pas un nom de pile (projet Compose : minuscules, chiffres, « - », « _ »)", textutil.CleanText(n, 64))
		}
	}
	p := toolPaths(env, g)
	if err := trusted(env, g, p); err != nil {
		return 0, err
	}
	run := env.NewRunner(g.dryRun, log)
	detected, err := env.Detect(run, nil)
	if err != nil {
		return 0, err
	}
	known := map[string]bool{}
	var all []string
	for _, s := range detected {
		known[s.Name] = true
		all = append(all, s.Name)
	}
	for _, n := range sub.names {
		if !known[n] {
			log(fmt.Sprintf("refusé : aucun projet Compose « %s » sur l'hôte (piles détectées : %s) ; rien n'est écrit", n, strings.Join(all, ", ")))
			return 1, nil
		}
	}
	return withConfigLock(p, log, func(data []byte) (int, error) {
		ch, err := checkChoices(data)
		if err != nil {
			return 0, &config.Error{Msg: err.Error()}
		}
		text := string(data)
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		for _, n := range sub.names {
			if ch.Stack(n) != nil {
				log(fmt.Sprintf("%s est déjà suivie (réglages : sudo dockbump edit)", n))
				continue
			}
			text += stackBlock(n, mode)
		}
		return withHint(env, g, data, p.Config, log)(applyEdit(env, g, p.Config, newPrompter(env), sub.flags["--yes"], data, []byte(text), log))
	})
}

// ── delete ──

// deleteCmd : ne plus suivre des piles. Retire leurs tables du fichier et, sauf --keep-state, ce que l'état retenait
// d'elles (pauses, erreurs, alertes, dépôts détectés, services connus). Aucun conteneur ni image n'est touché.
func deleteCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	p := toolPaths(env, g)
	if err := trusted(env, g, p); err != nil {
		return 0, err
	}
	return withConfigLock(p, log, func(data []byte) (int, error) {
		ch, err := checkChoices(data)
		if err != nil {
			return 0, &config.Error{Msg: err.Error()}
		}
		for _, n := range sub.names {
			if ch.Stack(n) == nil {
				log(fmt.Sprintf("refusé : %s n'est pas suivie ; rien n'est écrit", textutil.CleanText(n, 64)))
				return 1, nil
			}
		}
		out := removeStacks(string(data), sub.names)
		code, err := applyEdit(env, g, p.Config, newPrompter(env), sub.flags["--yes"], data, []byte(out), log)
		if err != nil || code != 0 || g.dryRun || sub.flags["--keep-state"] {
			return code, err
		}
		if c, _ := env.LoadChoices(p.Config); c != nil {
			for _, n := range sub.names {
				if c.Stack(n) != nil {
					return code, nil // annulé à la confirmation : rien à purger
				}
			}
		}
		return code, purgeState(p.State, sub.names, log)
	})
}

// purgeState retire de l'état ce qui ne concerne que les piles retirées. Les compteurs d'images se purgent au
// prochain passage complet.
func purgeState(path string, removed []string, log func(string)) error {
	st, err := state.Load(path)
	if err != nil {
		return err
	}
	ofRemoved := func(name string) bool {
		stack, _, _ := strings.Cut(name, "/")
		return slices.Contains(removed, stack)
	}
	changed := 0
	holds := []string{}
	for _, h := range st.Holds {
		if ofRemoved(h) {
			changed++
			continue
		}
		holds = append(holds, h)
	}
	st.Holds = holds
	for n := range st.Errors {
		if ofRemoved(n) {
			delete(st.Errors, n)
			changed++
		}
	}
	for n := range st.Repos {
		if ofRemoved(n) {
			delete(st.Repos, n)
			changed++
		}
	}
	for k := range st.Alerts {
		if parts := strings.SplitN(k, ":", 3); len(parts) >= 2 && ofRemoved(parts[1]) {
			delete(st.Alerts, k)
			changed++
		}
	}
	for _, n := range removed {
		if _, ok := st.Stacks[n]; ok {
			delete(st.Stacks, n)
			changed++
		}
	}
	if changed == 0 {
		return nil
	}
	if err := st.Save(); err != nil {
		return err
	}
	log(fmt.Sprintf("état : %d entrée(s) retirée(s) (pauses, erreurs, alertes, dépôts, services connus)", changed))
	return nil
}
