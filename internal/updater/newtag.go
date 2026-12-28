package updater

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Le tag à écrire à la place de l'actuel, pour la page : lequel, dans quel fichier, et la commande qui suit. Tout est trouvé
// par l'outil : rien n'est demandé à l'utilisateur. Un tag n'est proposé que si le registre le connaît et s'il donne bien la
// version annoncée ; sinon la page dit seulement que le tag est à changer.

// nextTag : le tag qui donne la version `release`, ou une plus récente, et la version qu'il donne vraiment. Même forme que
// le tag actuel : v1.8.1 → v1.8.3, mais 8 → 9 (qui peut donner une 9.2 quand une 9.1 suffisait). "" : rien de sûr à proposer.
func (u *Updater) nextTag(e *Eval, release string) (tag, version string) {
	repo, cur, _ := textutil.SplitRef(e.Ref)
	need, ok := textutil.ParseReleaseVersion(release)
	if !ok {
		return "", ""
	}
	for _, t := range registry.NextTags(cur, release) {
		if t == cur {
			continue
		}
		digest, err := u.registry.TagDigest(repo + ":" + t)
		if err != nil {
			return "", "" // panne : la prochaine vérification le dira
		}
		if digest == "" {
			continue
		}
		if registry.TagForm(t) == registry.TagFull {
			return t, stripV(release)
		}
		got := u.branchVersion(e, repo, t, digest, release)
		if v, ok := textutil.ParseReleaseVersion(got); ok && v.Compare(need) >= 0 {
			return t, stripV(got)
		}
		return "", "" // une branche qui n'a pas encore cette version, ou dont la version est illisible
	}
	return "", ""
}

// branchVersion : la version que donne un tag de branche (« v4 »). D'abord les releases connues, dont le tag complet doit
// avoir la même empreinte : une seule question, et sûre même quand le dépôt a des milliers de tags. Sinon, la recherche
// générale par empreinte.
func (u *Updater) branchVersion(e *Eval, repo, tag, digest, release string) string {
	known := []string{release}
	if m := e.TagWatch.Major; m != nil && stripV(m.Tag) != stripV(release) {
		known = append(known, m.Tag)
	}
	for _, r := range known {
		full := registry.FullTag(tag, r)
		if full == "" || registry.TagForm(full) == registry.TagForm(tag) {
			continue
		}
		if d, err := u.registry.TagDigest(repo + ":" + full); err == nil && d == digest {
			return r
		}
	}
	return u.digestVersion(repo+":"+tag, digest)
}

// ── où il s'écrit ───────────────────────────────────────────────────────────

// tagMove : un tag à remplacer.
type tagMove struct{ from, to string }

// rawImages : la ligne « image » de chaque service telle qu'elle est écrite dans le compose, variables comprises (nil :
// illisible). Lue une fois par application et par instantané ; la sortie de compose n'est jamais journalisée.
func (c *composer) rawImages(svc *config.Service) map[string]string {
	argv := with(base(svc), "config", "--no-interpolate", "--format", "json")
	key := strings.Join(argv, "\x00")
	if m, ok := c.raws[key]; ok {
		return m
	}
	var doc struct {
		Services map[string]struct {
			Image string `json:"image"`
		} `json:"services"`
	}
	var out map[string]string
	if r := c.u.run.Run(argv, false, dockerx.DefaultRunTimeout); r.RC == 0 && json.Unmarshal([]byte(r.Out), &doc) == nil {
		out = map[string]string{}
		for name, s := range doc.Services {
			out[name] = s.Image
		}
	}
	if c.raws == nil {
		c.raws = map[string]map[string]string{}
	}
	c.raws[key] = out
	return out
}

// varTagRE : un tag donné par une seule variable : « app:${VERSION} », « app:v${VERSION:-1}-alpine », « app:$VERSION ».
var varTagRE = regexp.MustCompile(`^[^$]*:([^$:/]*)\$(?:\{([A-Za-z_][A-Za-z0-9_]*)(?::?(?:-([^${}]*)|\?[^${}]*))?\}|([A-Za-z_][A-Za-z0-9_]*))([^$:/]*)$`)

// swapOf : ce qu'il faut changer, où, et la commande qui suit.
func (c *composer) swapOf(n *unit) *page.Swap {
	svc := n.svcs[0].e.Svc
	raw := c.rawImages(svc)
	names := make([]string, len(n.svcs))
	for i, s := range n.svcs {
		names[i] = s.short
	}
	sw := &page.Swap{Label: "Changer le tag", From: n.move.from, To: n.move.to}
	image := raw[svc.Service]
	v := varTag(image, *n.move)
	env := ""
	if v.name != "" {
		env = envFileOf(svc, v.name, v.from)
	}
	switch file := fileWith(svc, image); {
	case v.name != "" && (env != "" || v.byDefault != v.from): // la variable existe déjà : c'est elle qui change
		sw.Label, sw.From, sw.To = "Changer "+v.name, v.from, v.to
		if env != "" {
			sw.Label += " dans " + env
		}
		names = c.usersOf(svc, raw, v.name)
	case v.name != "": // personne ne la définit : c'est sa valeur par défaut, écrite dans le compose, qui change
		sw.From, sw.To = v.from, v.to
		fallthrough
	case !strings.Contains(image, "$"):
		if file != "" {
			sw.Label += " dans " + file
		}
	}
	sw.Cmd = shownCompose(svc, append([]string{"up", "-d"}, names...)...)
	return sw
}

// tagVar : la variable qui donne un tag, ce qu'elle vaut avant et après, et sa valeur par défaut dans le compose.
type tagVar struct{ name, from, to, byDefault string }

// varTag : la variable qui donne le tag dans image (nom vide : le tag est écrit en clair, ou la ligne est trop particulière pour
// le dire à coup sûr).
func varTag(image string, mv tagMove) tagVar {
	m := varTagRE.FindStringSubmatch(image)
	if m == nil {
		return tagVar{}
	}
	cut := func(tag string) (string, bool) {
		v, ok := strings.CutPrefix(tag, m[1])
		w, ok2 := strings.CutSuffix(v, m[5])
		return w, ok && ok2 && w != ""
	}
	from, ok := cut(mv.from)
	to, ok2 := cut(mv.to)
	if !ok || !ok2 {
		return tagVar{}
	}
	return tagVar{name: m[2] + m[4], from: from, to: to, byDefault: m[3]}
}

// maxEnvFile : un fichier d'environnement plus gros n'est pas lu.
const maxEnvFile = 1 << 20

// envFileOf : le fichier d'environnement où la variable vaut cette valeur ("" : ailleurs, ou plusieurs). Ces fichiers contiennent
// des secrets : seule la ligne de cette variable est comparée, et rien n'en est gardé.
func envFileOf(svc *config.Service, name, value string) string {
	files := svc.EnvFiles
	if len(files) == 0 {
		files = []string{filepath.Join(svc.ComposeDir, ".env")}
	}
	found := ""
	for _, f := range files {
		for _, line := range strings.Split(readSmall(f), "\n") {
			k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
			if !ok || strings.TrimSpace(k) != name {
				continue
			}
			v, _, _ = strings.Cut(v, " #")
			if strings.Trim(strings.TrimSpace(v), `"'`) != value {
				return ""
			}
			found = f
		}
	}
	if found == "" {
		return ""
	}
	return textutil.CleanText(filepath.Base(found), 60)
}

// fileWith : le seul fichier compose où cette image est écrite telle quelle ("" : aucun, plusieurs, ou un fichier inclus).
func fileWith(svc *config.Service, image string) string {
	if image == "" {
		return ""
	}
	found := ""
	for _, f := range svc.ComposeFiles {
		if strings.Contains(readSmall(f), image) {
			if found != "" {
				return ""
			}
			found = f
		}
	}
	if found == "" {
		return ""
	}
	return textutil.CleanText(filepath.Base(found), 60)
}

func readSmall(path string) string {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxEnvFile {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// usersOf : les services suivis et en marche de l'application dont l'image dépend de cette variable : ils changent ensemble.
func (c *composer) usersOf(svc *config.Service, raw map[string]string, name string) []string {
	use := regexp.MustCompile(`\$(?:\{` + name + `[}:?-]|` + name + `(?:[^A-Za-z0-9_]|$))`)
	var out []string
	for _, e := range c.u.lastEvals {
		if e.Svc.Stack == svc.Stack && e.Svc.ComposeDir == svc.ComposeDir && isActive(e) && use.MatchString(raw[e.Svc.Service]) {
			out = append(out, e.Svc.Service)
		}
	}
	if !slices.Contains(out, svc.Service) {
		out = append(out, svc.Service)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ── la commande ─────────────────────────────────────────────────────────────

// composeNames : les noms que Compose cherche tout seul dans un dossier, dans son ordre.
var composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

// shownCompose : une commande Compose à copier. La forme courte (« cd dossier && sudo docker compose … ») quand elle désigne
// exactement les mêmes fichiers et le même projet que ceux du conteneur ; sinon la forme complète.
func shownCompose(svc *config.Service, args ...string) string {
	if !plainCompose(svc) {
		return "sudo " + shownCmd(with(base(svc), args...))
	}
	return "cd " + shownArg(svc.ComposeDir) + " && sudo " + shownCmd(append([]string{"docker", "compose"}, args...))
}

var notProjectRE = regexp.MustCompile(`[^a-z0-9_-]`)

// plainCompose : `docker compose` lancé dans le dossier prend de lui-même ces fichiers et ce projet.
func plainCompose(svc *config.Service) bool {
	dir := svc.ComposeDir
	project := strings.TrimLeft(notProjectRE.ReplaceAllString(strings.ToLower(filepath.Base(dir)), ""), "_-")
	if svc.Project != project || len(svc.ComposeFiles) != 1 {
		return false
	}
	if n := len(svc.EnvFiles); n > 1 || (n == 1 && svc.EnvFiles[0] != filepath.Join(dir, ".env")) {
		return false
	}
	name := filepath.Base(svc.ComposeFiles[0])
	if svc.ComposeFiles[0] != filepath.Join(dir, name) || !slices.Contains(composeNames, name) {
		return false
	}
	for _, other := range composeNames {
		if other == name {
			break
		}
		if exists(filepath.Join(dir, other)) { // Compose prendrait celui-là
			return false
		}
	}
	for _, other := range composeNames { // un fichier « override » s'ajouterait
		ext := filepath.Ext(other)
		if exists(filepath.Join(dir, strings.TrimSuffix(other, ext)+".override"+ext)) {
			return false
		}
	}
	return exists(svc.ComposeFiles[0])
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
