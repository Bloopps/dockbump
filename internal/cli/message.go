package cli

import (
	"os"
	"strings"
)

// Une erreur a toujours la même forme : « ✗ ce qui s'est passé », puis, en retrait, ce qu'il faut faire. Le texte le dit par ses
// lignes : la première est l'erreur, les suivantes l'aide. Une ligne qui commence par deux espaces est une commande ou un lien à
// copier : jamais repliée.

func (p palette) failure(msg string) string { return p.message(p.bad("✗"), msg) }

// success : ce qui vient d'être fait.
func (p palette) success(msg string) string { return p.message(p.ok("✓"), msg) }

// caution : rien n'a échoué, mais il reste quelque chose à faire.
func (p palette) caution(msg string) string { return p.message(p.warn("⚠"), msg) }

// styled : les lignes du moteur de mise à jour. « ✓ … », « ✗ … » et « ⚠ … » disent un résultat, le reste est du texte ; dans tous les cas,
// une ligne en retrait est une commande.
func (p palette) styled(log func(string)) func(string) {
	return func(s string) {
		if t, ok := strings.CutPrefix(s, "✓ "); ok {
			log(p.success(t))
		} else if t, ok := strings.CutPrefix(s, "✗ "); ok {
			log(p.failure(t))
		} else if t, ok := strings.CutPrefix(s, "⚠ "); ok {
			log(p.caution(t))
		} else {
			log(p.message("", s))
		}
	}
}

func (p palette) message(mark, msg string) string {
	var out []string
	first, margin := mark+" ", "  "
	if mark == "" {
		first, margin = "", ""
	}
	for _, line := range strings.Split(strings.TrimRight(msg, "\n"), "\n") {
		if cmd, ok := strings.CutPrefix(line, "  "); ok {
			out = append(out, margin+"  "+p.strong(cmd))
			continue
		}
		width := 0
		if p.width > 0 {
			width = max(20, min(p.width-1, wideFrame)-2)
		}
		for _, l := range wrapWords(line, width) {
			out = append(out, first+l)
			first = margin
		}
	}
	return strings.Join(out, "\n")
}

// errPalette : les couleurs de la sortie d'erreur, qui peut aller ailleurs que la sortie normale.
func errPalette(env *Env) palette {
	if f, ok := env.Stderr.(*os.File); !ok || !env.IsTerminal(f) {
		return palette{}
	}
	return newPalette(env)
}
