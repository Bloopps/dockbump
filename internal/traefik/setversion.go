package traefik

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// VersionRE : forme d'une version de plugin que SetVersion accepte d'écrire (aucun guillemet, blanc ni « # »).
var VersionRE = regexp.MustCompile(`^v?[0-9][0-9A-Za-z.+-]{0,39}$`)

// SetVersion renvoie le contenu du fichier où seule la valeur `version` du plugin name devient version. Seule la forme
// simple est prise en charge : une ligne `version: …` dans le bloc du plugin (YAML), `version = "…"` dans la table
// [experimental.plugins.<nom>] (TOML). Indentation, guillemets, commentaire de fin de ligne et fin de ligne (CRLF) sont
// gardés. Le résultat est relu : tous les plugins doivent être identiques, sauf cette version ; sinon erreur. Une version
// absente, écrite deux fois ou en forme « flux » ou en ligne est refusée (mise à jour à la main).
func SetVersion(data []byte, filename, name, version string) ([]byte, error) {
	if !VersionRE.MatchString(version) {
		return nil, fmt.Errorf("version %q refusée", version)
	}
	before, err := parse(data, filename)
	if err != nil {
		return nil, err
	}
	if _, ok := before.by[name]; !ok {
		return nil, fmt.Errorf("plugin %q absent de la configuration", name)
	}
	if before.inline[name] {
		return nil, fmt.Errorf("plugin %q : version écrite en ligne ({ … }), à modifier à la main", name)
	}
	at := before.versionLines[name]
	if len(at) != 1 {
		return nil, fmt.Errorf("plugin %q : %d lignes « version » (une seule attendue)", name, len(at))
	}
	lines := bytes.Split(data, []byte("\n"))
	if at[0] >= len(lines) {
		return nil, fmt.Errorf("plugin %q : ligne %d introuvable", name, at[0]+1)
	}
	toml := strings.ToLower(filepath.Ext(filename)) == ".toml"
	line, err := replaceValue(string(lines[at[0]]), version, toml)
	if err != nil {
		return nil, fmt.Errorf("ligne %d : %w", at[0]+1, err)
	}
	lines[at[0]] = []byte(line)
	out := bytes.Join(lines, []byte("\n"))
	// relecture : seule cette version a changé
	after, err := parse(out, filename)
	if err != nil {
		return nil, fmt.Errorf("fichier modifié illisible : %w", err)
	}
	if err := SameExceptVersion(before.list(), after.list(), name, version); err != nil {
		return nil, fmt.Errorf("fichier modifié : %w", err)
	}
	return out, nil
}

// SameExceptVersion vérifie qu'une relecture donne les mêmes plugins, dans le même ordre, sauf la version de name qui
// vaut version.
func SameExceptVersion(before, after []Plugin, name, version string) error {
	if len(after) != len(before) {
		return fmt.Errorf("%d plugins au lieu de %d", len(after), len(before))
	}
	for i, want := range before {
		if want.Name == name {
			want.Version = version
		}
		if after[i] != want {
			return fmt.Errorf("plugin %s inattendu", after[i].Name)
		}
	}
	return nil
}

// replaceValue remplace la valeur d'une affectation `clé: valeur` (YAML) ou `clé = "valeur"` (TOML) sur une ligne,
// sans toucher au reste.
func replaceValue(line, version string, toml bool) (string, error) {
	cr := strings.HasSuffix(line, "\r")
	body := strings.TrimSuffix(line, "\r")
	sep := byte(':')
	if toml {
		sep = '='
	}
	// fin de la clé (entre guillemets ou non), puis le séparateur
	i := len(body) - len(strings.TrimLeft(body, " \t\ufeff"))
	if i < len(body) && (body[i] == '"' || body[i] == '\'') {
		end, err := quotedEnd(body, i)
		if err != nil {
			return "", err
		}
		i = end + 1
	}
	j := strings.IndexByte(body[i:], sep)
	if j < 0 {
		return "", fmt.Errorf("séparateur « %c » introuvable", sep)
	}
	start := i + j + 1
	for start < len(body) && (body[start] == ' ' || body[start] == '\t') {
		start++
	}
	if start >= len(body) {
		return "", fmt.Errorf("valeur vide")
	}
	var end int // fin (exclue) de la partie remplacée
	switch q := body[start]; {
	case q == '"' || q == '\'':
		e, err := quotedEnd(body, start)
		if err != nil {
			return "", err
		}
		if inner := body[start+1 : e]; strings.ContainsAny(inner, `\'"`) {
			return "", fmt.Errorf("valeur entre guillemets avec échappement : à modifier à la main")
		}
		start, end = start+1, e
	case toml:
		return "", fmt.Errorf("valeur TOML sans guillemets")
	default:
		// sans guillemets, YAML lirait « 1.10 » comme un nombre : seule une version « v… » s'écrit ainsi
		if version[0] != 'v' {
			return "", fmt.Errorf("version %q sans « v » : à écrire entre guillemets", version)
		}
		rest := strings.TrimRight(stripComment(body[start:]), " \t")
		if rest == "" {
			return "", fmt.Errorf("valeur vide")
		}
		end = start + len(rest)
	}
	out := body[:start] + version + body[end:]
	if cr {
		out += "\r"
	}
	return out, nil
}
