package cli

import (
	"fmt"
	"strings"

	"github.com/Bloopps/dockbump/internal/tomlmini"
)

// Modification du fichier de choix par son texte, une clé à la fois : la place exacte de chaque valeur vient du lecteur
// TOML. Tout le reste (commentaires, mise en forme, ordre) est gardé octet pour octet.

// scope : où un réglage est écrit : la racine (vide), une pile, ou un service d'une pile.
type scope struct{ stack, service string }

func (s scope) header() string {
	if s.service == "" {
		return "[" + tomlKey(s.stack) + "]"
	}
	return "[" + tomlKey(s.stack) + "." + tomlKey(s.service) + "]"
}

// tomlKey : un nom dans un en-tête, entre guillemets s'il le faut (« my.service »).
func tomlKey(name string) string {
	if bareName.MatchString(name) {
		return name
	}
	return tomlQuote(name)
}

func findTable(doc *tomlmini.Document, s scope) *tomlmini.Table {
	switch {
	case s.stack == "":
		return doc.Root
	case s.service == "":
		return doc.Tables[s.stack]
	}
	return doc.Sub[s.stack][s.service]
}

// tableEnd : juste après la dernière clé de la table, ou après son en-tête.
func tableEnd(t *tomlmini.Table) int {
	end := t.HeadEnd
	for _, k := range t.Keys() {
		if sp, ok := t.Span(k); ok {
			end = max(end, sp.Next)
		}
	}
	return end
}

// lineStart : début de la ligne où se trouve pos ; blockStart : le même, commentaires collés au-dessus compris.
func lineStart(text string, pos int) int { return strings.LastIndexByte(text[:pos], '\n') + 1 }

func blockStart(text string, pos int) int {
	pos = lineStart(text, pos)
	for pos > 0 {
		prev := lineStart(text, pos-1)
		if !strings.HasPrefix(strings.TrimSpace(text[prev:pos]), "#") {
			break
		}
		pos = prev
	}
	return pos
}

func eol(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// insertAt ajoute des lignes entières à pos (un début de ligne, ou la fin d'un fichier sans saut de ligne final).
func insertAt(text string, pos int, lines string) string {
	if pos > 0 && text[pos-1] != '\n' {
		lines = eol(text) + lines
	}
	return text[:pos] + lines + text[pos:]
}

// setKey écrit une clé (lit : sa valeur en TOML) : sur place si elle existe, sinon après la dernière clé de sa table. La
// table d'un service est créée après les autres tables de sa pile.
func setKey(text string, s scope, key, lit string) (string, error) {
	doc, err := tomlmini.Parse([]byte(text))
	if err != nil {
		return "", err
	}
	nl := eol(text)
	line := key + " = " + lit + nl
	t := findTable(doc, s)
	if t == nil {
		parent := doc.Tables[s.stack]
		if s.service == "" || parent == nil {
			return "", fmt.Errorf("%s : pile absente du fichier", s.header())
		}
		end := tableEnd(parent)
		for _, sub := range doc.Sub[s.stack] {
			end = max(end, tableEnd(sub))
		}
		block := nl + s.header() + nl + line
		if end < len(text) && text[end] != '\n' && text[end] != '\r' {
			block += nl
		}
		return insertAt(text, end, block), nil
	}
	if sp, ok := t.Span(key); ok {
		// les commentaires à l'intérieur d'une liste sur plusieurs lignes passent au-dessus de la clé
		out := text[:sp.Val] + lit + text[sp.End:]
		if cs := innerComments(text[sp.Val:sp.End]); len(cs) > 0 {
			at := lineStart(text, sp.Key)
			out = out[:at] + strings.Join(cs, nl) + nl + out[at:]
		}
		return out, nil
	}
	if s.stack == "" && len(t.Keys()) == 0 { // racine sans aucune clé : avant la première table
		at := len(text)
		if len(doc.Order) > 0 {
			at = blockStart(text, headerPos(text, doc.Order[0].HeadEnd))
			line += nl
		}
		return insertAt(text, at, line), nil
	}
	return insertAt(text, tableEnd(t), line), nil
}

// headerPos : début de la ligne de l'en-tête qui finit à headEnd.
func headerPos(text string, headEnd int) int {
	return lineStart(text, len(strings.TrimRight(text[:headEnd], "\r\n")))
}

// innerComments : les commentaires écrits dans une valeur (liste sur plusieurs lignes).
func innerComments(val string) []string {
	var out []string
	var quote byte
	for i := 0; i < len(val); i++ {
		c := val[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			end := i + strings.IndexByte(val[i:]+"\n", '\n')
			out = append(out, strings.TrimSpace(val[i:end]))
			i = end
		}
	}
	return out
}

// unsetKey retire une clé. Ses commentaires (au bout de la ligne, dans une liste) restent, sur leur propre ligne. La table d'un service qui n'a alors plus ni clé ni commentaire part aussi.
func unsetKey(text string, s scope, key string) (string, error) {
	doc, err := tomlmini.Parse([]byte(text))
	if err != nil {
		return "", err
	}
	t := findTable(doc, s)
	if t == nil {
		return text, nil
	}
	sp, ok := t.Span(key)
	if !ok {
		return text, nil
	}
	cs := innerComments(text[sp.Val:sp.Next])
	if s.service != "" && len(t.Keys()) == 1 && len(cs) == 0 && !strings.Contains(text[t.HeadEnd:lineStart(text, sp.Key)], "#") {
		at := headerPos(text, t.HeadEnd)
		if blockStart(text, at) == at {
			return removeTable(text, s)
		}
	}
	keep := ""
	if len(cs) > 0 {
		keep = strings.Join(cs, eol(text)) + eol(text)
	}
	return text[:lineStart(text, sp.Key)] + keep + text[sp.Next:], nil
}

// removeTable retire une table de service, avec les commentaires collés à son en-tête et la ligne vide d'avant.
func removeTable(text string, s scope) (string, error) {
	doc, err := tomlmini.Parse([]byte(text))
	if err != nil {
		return "", err
	}
	t := findTable(doc, s)
	if t == nil || s.service == "" {
		return text, nil
	}
	start, end := blockStart(text, headerPos(text, t.HeadEnd)), tableEnd(t)
	if prev := lineStart(text, max(0, start-1)); start > 0 && strings.TrimSpace(text[prev:start]) == "" {
		start = prev
	}
	return text[:start] + text[end:], nil
}
