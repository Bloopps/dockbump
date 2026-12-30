package cli

import (
	"os"
	"regexp"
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

// edge : la marge de tout ce qui s'écrit au terminal, celle du bord gauche des cadres.
func (p palette) edge() string {
	if p.tty {
		return " "
	}
	return ""
}

// indented donne cette marge à chaque ligne d'un texte.
func (p palette) indented(s string) string {
	lines := strings.SplitAfter(s, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			lines[i] = p.edge() + l
		}
	}
	return strings.Join(lines, "")
}

// aligned donne cette marge à ce qui est écrit tel quel. Un texte qui en a déjà une n'est pas décalé.
func (p palette) aligned(log func(string)) func(string) {
	return func(s string) {
		if !strings.HasPrefix(ansi.ReplaceAllString(s, ""), " ") {
			s = p.indented(s)
		}
		log(s)
	}
}

// webAddress : une adresse dans un texte. Seuls les caractères permis dans une adresse sont pris : jamais un caractère de contrôle.
var webAddress = regexp.MustCompile(`https?://[A-Za-z0-9\[][A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]*`)

// clickable fait de chaque adresse un lien du terminal (séquence OSC 8, que les autres terminaux ignorent). L'adresse reste écrite en
// entier : elle se copie toujours. À n'appeler qu'au moment d'écrire, une fois le texte replié et mis en forme.
func (p palette) clickable(s string) string {
	if !p.links {
		return s
	}
	var out strings.Builder
	end := 0
	for _, m := range webAddress.FindAllStringIndex(s, -1) {
		url := strings.TrimRight(s[m[0]:m[1]], ".,;:!?')")
		stop := m[0] + len(url)
		if rest := s[stop:]; strings.HasPrefix(rest, "<") || strings.HasPrefix(rest, "…") { // un modèle à remplir, ou une adresse coupée
			continue
		}
		out.WriteString(s[end:m[0]] + "\x1b]8;;" + url + "\x07" + url + "\x1b]8;;\x07")
		end = stop
	}
	return out.String() + s[end:]
}

// linked : les lignes d'un écran, avec leurs liens.
func (p palette) linked(lines []string) []string {
	for i, l := range lines {
		lines[i] = p.clickable(l)
	}
	return lines
}

func (p palette) message(mark, msg string) string {
	var out []string
	first, margin := p.edge()+mark+" ", p.edge()+"  "
	if mark == "" {
		first, margin = p.edge(), p.edge()
	}
	for _, line := range strings.Split(strings.TrimRight(msg, "\n"), "\n") {
		if cmd, ok := strings.CutPrefix(line, "  "); ok {
			out = append(out, margin+"  "+p.strong(cmd))
			continue
		}
		width := 0
		if p.width > 0 {
			width = max(20, min(p.width-1, wideFrame)-2-len(p.edge()))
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
