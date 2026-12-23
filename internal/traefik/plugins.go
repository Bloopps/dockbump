// Package traefik lit la configuration statique de Traefik (YAML ou TOML) pour en extraire les plugins
// expérimentaux. Aucune dépendance tierce : le sous-ensemble lu est celui qui décrit `experimental.plugins`.
//
// Le fichier de configuration statique est une donnée locale (root:root), mais tout ce qui en sort est ensuite
// nettoyé et borné avant d'être journalisé ou notifié, comme les autres entrées extérieures.
package traefik

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// MaxConfigSize borne le fichier lu (une configuration statique de Traefik tient largement dessous).
const MaxConfigSize = 4 << 20

// Plugin est un plugin déclaré dans `experimental.plugins`.
type Plugin struct {
	Name       string // nom du plugin dans la configuration
	ModuleName string // moduleName (ex. github.com/owner/repo)
	Version    string // version demandée (ex. v1.8.1)
}

// ReadPlugins lit les plugins de la configuration statique de Traefik. Le format est choisi par l'extension :
// `.toml` pour TOML, `.yml`/`.yaml` (ou sans extension) pour YAML.
func ReadPlugins(path string) ([]Plugin, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("fichier introuvable ou illisible : %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("n'est pas un fichier de configuration")
	}
	if info.Size() > MaxConfigSize {
		return nil, fmt.Errorf("fichier trop grand (%d octets, maximum %d)", info.Size(), MaxConfigSize)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("fichier illisible : %w", err)
	}
	return Parse(data, path)
}

// Parse lit une configuration statique déjà en mémoire. filename sert seulement à choisir le format.
func Parse(data []byte, filename string) ([]Plugin, error) {
	c, err := parse(data, filename)
	if err != nil {
		return nil, err
	}
	return c.list(), nil
}

func parse(data []byte, filename string) (*collector, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".toml":
		return parseTOML(data)
	case ".yml", ".yaml", "":
		return parseYAML(data)
	default:
		return nil, fmt.Errorf("format inconnu %q (attendu .yml, .yaml ou .toml)", ext)
	}
}

// collector garde les plugins dans l'ordre du fichier, et où leur version est écrite (SetVersion) : line et block
// décrivent l'affectation en cours de lecture (block : forme simple, une affectation seule sur sa ligne).
type collector struct {
	order []string
	by    map[string]*Plugin
	line  int
	block bool
	// versionLines : lignes (à partir de 0) des affectations simples de `version` ; inline : plugins dont une version
	// est écrite en forme « flux » ou en table en ligne.
	versionLines map[string][]int
	inline       map[string]bool
}

func newCollector() *collector {
	return &collector{by: map[string]*Plugin{}, versionLines: map[string][]int{}, inline: map[string]bool{}}
}

func (c *collector) entry(name string) *Plugin {
	if p, ok := c.by[name]; ok {
		return p
	}
	p := &Plugin{Name: name}
	c.by[name] = p
	c.order = append(c.order, name)
	return p
}

func (c *collector) list() []Plugin {
	out := make([]Plugin, 0, len(c.order))
	for _, n := range c.order {
		out = append(out, *c.by[n])
	}
	return out
}

func (c *collector) set(name, key, value string) {
	p := c.entry(name)
	switch {
	case strings.EqualFold(key, "moduleName"):
		p.ModuleName = value
	case strings.EqualFold(key, "version"):
		p.Version = value
		if c.block {
			c.versionLines[name] = append(c.versionLines[name], c.line)
		} else {
			c.inline[name] = true
		}
	}
}

// pluginField dit si la clé est un champ lu d'un plugin. Comme Traefik, la casse des clés est ignorée
// (`modulename` vaut `moduleName`) ; seuls les noms de plugins gardent la leur.
func pluginField(key string) bool {
	return strings.EqualFold(key, "moduleName") || strings.EqualFold(key, "version")
}

// isPluginsPath dit si le chemin désigne `experimental.plugins` (casse ignorée, comme Traefik).
func isPluginsPath(path []string) bool {
	return len(path) >= 2 && strings.EqualFold(path[0], "experimental") && strings.EqualFold(path[1], "plugins")
}

// ── YAML ────────────────────────────────────────────────────────────────────

type yamlFrame struct {
	indent int
	key    string
}

// parseYAML lit le sous-ensemble bloc de YAML : les tables sont reconnues à l'indentation, les valeurs scalaires
// à `clé: valeur`. Les autres sections du fichier sont traversées sans être interprétées. Une table de plugins en
// syntaxe « flux » (`plugins: { nom: { moduleName: …, version: … } }`) est aussi acceptée.
func parseYAML(data []byte) (*collector, error) {
	src := strings.TrimPrefix(string(data), "\ufeff")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	c := newCollector()
	var stack []yamlFrame
	for i, raw := range strings.Split(src, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		body := strings.TrimLeft(line, " ")
		indent := len(line) - len(body)
		if strings.HasPrefix(body, "\t") {
			return nil, fmt.Errorf("ligne %d : tabulation dans l'indentation (YAML demande des espaces)", i+1)
		}
		body = strings.TrimRight(stripComment(body), " \t")
		if strings.TrimSpace(body) == "" {
			continue
		}
		if body == "---" || body == "..." {
			stack = nil
			continue
		}
		if strings.HasPrefix(body, "- ") || body == "-" {
			continue // liste : hors du chemin experimental.plugins.<nom>.moduleName/version
		}
		key, value, ok, err := splitYAMLKey(body)
		if err != nil {
			return nil, fmt.Errorf("ligne %d : %w", i+1, err)
		}
		if !ok {
			continue
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		path := make([]string, 0, len(stack)+1)
		for _, f := range stack {
			path = append(path, f.key)
		}
		path = append(path, key)
		flow := strings.TrimSpace(value)
		if name, ok := pluginPath(path); ok {
			c.entry(name)
			if len(path) == 4 {
				if strings.HasPrefix(flow, "|") || strings.HasPrefix(flow, ">") {
					// Sinon « >- » serait lu comme le module lui-même : plugin jamais comparé, sans alerte.
					return nil, fmt.Errorf("ligne %d : %s sur plusieurs lignes (| ou >) non pris en charge", i+1, path[3])
				}
				v, uerr := unquoteYAML(value)
				if uerr != nil {
					return nil, fmt.Errorf("ligne %d : %w", i+1, uerr)
				}
				c.line, c.block = i, true
				c.set(name, path[3], v)
				c.block = false
			}
			if len(path) == 3 && strings.HasPrefix(flow, "{") {
				// nom: { moduleName: …, version: … }
				if perr := parsePluginFields(c, name, value); perr != nil {
					return nil, fmt.Errorf("ligne %d : %w", i+1, perr)
				}
			}
		}
		if value == "" {
			stack = append(stack, yamlFrame{indent: indent, key: key})
			continue
		}
		if len(path) == 2 && isPluginsPath(path) && strings.HasPrefix(flow, "{") {
			if err := parseFlowPlugins(c, value); err != nil {
				return nil, fmt.Errorf("ligne %d : %w", i+1, err)
			}
		}
		if len(path) == 1 && strings.EqualFold(path[0], "experimental") && strings.HasPrefix(flow, "{") {
			if err := parseFlowExperimental(c, value); err != nil {
				return nil, fmt.Errorf("ligne %d : %w", i+1, err)
			}
		}
	}
	return c, nil
}

// pluginPath dit si le chemin désigne un plugin ou un champ d'un plugin.
func pluginPath(path []string) (string, bool) {
	if len(path) < 3 || !isPluginsPath(path) || path[2] == "" {
		return "", false
	}
	if len(path) == 3 {
		return path[2], true
	}
	if len(path) == 4 && pluginField(path[3]) {
		return path[2], true
	}
	return "", false
}

// splitYAMLKey coupe « clé: valeur ». Une clé entre guillemets est acceptée ; le séparateur est le premier « : »
// suivi d'un espace ou de la fin de ligne.
func splitYAMLKey(s string) (string, string, bool, error) {
	if s != "" && (s[0] == '"' || s[0] == '\'') {
		end, err := quotedEnd(s, 0)
		if err != nil {
			return "", "", false, err
		}
		i := end + 1
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != ':' {
			return "", "", false, nil
		}
		key, err := unquoteYAML(s[:end+1])
		if err != nil {
			return "", "", false, err
		}
		return key, strings.TrimSpace(s[i+1:]), true, nil
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ':' {
			continue
		}
		if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
			key := strings.TrimSpace(s[:i])
			if key == "" {
				return "", "", false, fmt.Errorf("clé vide")
			}
			return key, strings.TrimSpace(s[i+1:]), true, nil
		}
	}
	return "", "", false, nil
}

func unquoteYAML(v string) (string, error) {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		s, err := strconv.Unquote(v)
		if err != nil {
			return "", fmt.Errorf("chaîne entre guillemets illisible : %w", err)
		}
		return s, nil
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'"), nil
	}
	if strings.HasPrefix(v, `"`) || strings.HasPrefix(v, "'") {
		return "", fmt.Errorf("guillemet non fermé")
	}
	return v, nil
}

func quotedEnd(s string, start int) (int, error) {
	q := s[start]
	for i := start + 1; i < len(s); i++ {
		if q == '"' && s[i] == '\\' {
			i++
			continue
		}
		if s[i] != q {
			continue
		}
		if q == '\'' && i+1 < len(s) && s[i+1] == '\'' {
			i++
			continue
		}
		return i, nil
	}
	return 0, fmt.Errorf("guillemet non fermé")
}

// stripComment retire un commentaire « # » hors guillemets. Un « # » ne commence un commentaire que s'il est en
// début de texte ou précédé d'un blanc (règle YAML).
func stripComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' {
				i++
				continue
			}
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			if i == 0 || strings.ContainsRune(" \t:,{", rune(s[i-1])) {
				quote = c
			}
		case '#':
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return s[:i]
			}
		}
	}
	return s
}

// parseFlowPlugins lit `{ nom: { moduleName: …, version: … }, … }`.
func parseFlowPlugins(c *collector, value string) error {
	body := strings.TrimSpace(value)
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return fmt.Errorf("experimental.plugins doit être une table")
	}
	for _, part := range splitTopLevel(body[1:len(body)-1], ',') {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, rest, ok := cutYAMLColon(part)
		if !ok {
			return fmt.Errorf("plugin sans nom dans experimental.plugins")
		}
		name, err := unquoteYAML(name)
		if err != nil {
			return err
		}
		c.entry(name)
		if err := parsePluginFields(c, name, rest); err != nil {
			return err
		}
	}
	return nil
}

// parsePluginFields lit les champs d'un plugin écrit en table flux (`{ moduleName: …, version: … }`).
func parsePluginFields(c *collector, name, value string) error {
	rest := strings.TrimSpace(value)
	if rest == "" || rest == "{}" {
		return nil
	}
	if !strings.HasPrefix(rest, "{") || !strings.HasSuffix(rest, "}") {
		return fmt.Errorf("plugin %s : table attendue", name)
	}
	for _, field := range splitTopLevel(rest[1:len(rest)-1], ',') {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		k, v, ok := cutYAMLColon(field)
		if !ok {
			continue
		}
		v, err := unquoteYAML(v)
		if err != nil {
			return err
		}
		c.set(name, k, v)
	}
	return nil
}

// parseFlowExperimental lit `{ plugins: { … } }` (syntaxe flux au niveau de `experimental`).
func parseFlowExperimental(c *collector, value string) error {
	body := strings.TrimSpace(value)
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return fmt.Errorf("experimental doit être une table")
	}
	for _, part := range splitTopLevel(body[1:len(body)-1], ',') {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := cutYAMLColon(part)
		if !ok {
			continue
		}
		k, err := unquoteYAML(k)
		if err != nil {
			return err
		}
		if strings.EqualFold(k, "plugins") {
			return parseFlowPlugins(c, v)
		}
	}
	return nil
}

func cutYAMLColon(s string) (string, string, bool) {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' {
				i++
				continue
			}
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case ':':
			if depth == 0 {
				return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", "", false
}

func splitTopLevel(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' {
				i++
				continue
			}
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			depth--
		default:
			if c == sep && depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

// ── TOML ────────────────────────────────────────────────────────────────────

// parseTOML lit les tables `[experimental.plugins.<nom>]` (moduleName / version), y compris les clés entre
// guillemets et les tables de plugins en ligne sous `[experimental.plugins]`.
func parseTOML(data []byte) (*collector, error) {
	src := strings.TrimPrefix(string(data), "\ufeff")
	src = strings.ReplaceAll(src, "\r\n", "\n")
	c := newCollector()
	current := ""
	inPlugins := false
	for i, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(stripComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			current, inPlugins = "", false
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				current, inPlugins = "", false
				continue
			}
			segs, err := splitDotted(strings.TrimSpace(line[1 : len(line)-1]))
			if err != nil {
				return nil, fmt.Errorf("ligne %d : %w", i+1, err)
			}
			current, inPlugins = "", false
			if len(segs) == 3 && isPluginsPath(segs) {
				current, inPlugins = segs[2], true
				c.entry(current)
			} else if len(segs) == 2 && isPluginsPath(segs) {
				inPlugins = true
			}
			continue
		}
		key, value, ok := splitTOMLAssign(line)
		if !ok {
			continue
		}
		key, err := unquoteTOML(key)
		if err != nil {
			return nil, fmt.Errorf("ligne %d : %w", i+1, err)
		}
		if current != "" && pluginField(key) {
			v, err := tomlString(value)
			if err != nil {
				return nil, fmt.Errorf("ligne %d : %s : %w", i+1, key, err)
			}
			c.line, c.block = i, true
			c.set(current, key, v)
			c.block = false
			continue
		}
		if inPlugins && current == "" && strings.HasPrefix(strings.TrimSpace(value), "{") {
			// nom = { moduleName = "…", version = "…" }
			if err := parseInlinePlugin(c, key, value); err != nil {
				return nil, fmt.Errorf("ligne %d : %w", i+1, err)
			}
		}
	}
	return c, nil
}

// splitDotted découpe un chemin de table TOML en respectant les segments entre guillemets.
func splitDotted(s string) ([]string, error) {
	parts := splitTopLevel(s, '.')
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("chemin de table vide")
		}
		v, err := unquoteTOML(p)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// parseInlinePlugin lit une table de plugin en ligne (`nom = { moduleName = …, version = … }`).
func parseInlinePlugin(c *collector, name, value string) error {
	name, err := unquoteTOML(name)
	if err != nil {
		return err
	}
	body := strings.TrimSpace(value)
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return fmt.Errorf("plugin %s : table en ligne attendue", name)
	}
	c.entry(name)
	for _, field := range splitTopLevel(body[1:len(body)-1], ',') {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		k, v, ok := splitTOMLAssign(field)
		if !ok {
			continue
		}
		k, err := unquoteTOML(k)
		if err != nil {
			return err
		}
		if !pluginField(k) {
			continue
		}
		v, err = tomlString(v)
		if err != nil {
			return fmt.Errorf("%s : %w", k, err)
		}
		c.set(name, k, v)
	}
	return nil
}

func splitTOMLAssign(s string) (string, string, bool) {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' {
				i++
				continue
			}
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case '=':
			if depth == 0 {
				return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", "", false
}

// unquoteTOML accepte une clé TOML simple ou entre guillemets.
func unquoteTOML(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("clé vide")
	}
	if s[0] == '"' || s[0] == '\'' {
		return tomlString(s)
	}
	if strings.ContainsAny(s, " \t[]{}=") {
		return "", fmt.Errorf("clé TOML invalide %q", s)
	}
	return s, nil
}

// tomlString lit une chaîne TOML entre guillemets (échapements) ou littérale (apostrophes).
func tomlString(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("chaîne attendue")
	}
	switch s[0] {
	case '"':
		if strings.HasPrefix(s, `"""`) {
			return "", fmt.Errorf("chaîne multiligne non prise en charge")
		}
		v, err := strconv.Unquote(s)
		if err != nil {
			return "", fmt.Errorf("chaîne entre guillemets illisible : %w", err)
		}
		return v, nil
	case '\'':
		if strings.HasPrefix(s, "'''") {
			return "", fmt.Errorf("chaîne multiligne non prise en charge")
		}
		if len(s) < 2 || s[len(s)-1] != '\'' {
			return "", fmt.Errorf("chaîne littérale non fermée")
		}
		return s[1 : len(s)-1], nil
	default:
		return "", fmt.Errorf("chaîne entre guillemets attendue")
	}
}

var githubRepoRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// GitHubRepo extrait « propriétaire/dépôt » d'un moduleName Traefik. Un chemin Go plus profond
// (`github.com/owner/repo/v2`, sous-dossier) désigne le dépôt owner/repo. Un module hors GitHub donne false :
// l'outil ne compare qu'aux releases GitHub.
func GitHubRepo(module string) (string, bool) {
	s := strings.TrimSpace(module)
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	const host = "github.com/"
	if len(s) < len(host) || !strings.EqualFold(s[:len(host)], host) {
		return "", false
	}
	rest := strings.Trim(s[len(host):], "/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return "", false
	}
	repo := strings.TrimSuffix(parts[1], ".git")
	name := parts[0] + "/" + repo
	if !githubRepoRE.MatchString(name) {
		return "", false
	}
	return name, true
}
