package cli

import (
	"os"
	"strings"
	"testing"
)

// Au terminal, chaque adresse devient un lien, sans changer ce qui se lit ni sa largeur. Une adresse coupée ou un modèle à remplir n'en
// est pas un, et rien d'autre qu'une adresse n'entre dans le lien.
func TestAddressesAreClickableAtTheTerminal(t *testing.T) {
	link := func(u string) string { return "\x1b]8;;" + u + "\x07" + u + "\x1b]8;;\x07" }
	p := palette{on: true, tty: true, links: true}
	for in, want := range map[string]string{
		"sans adresse, commence par https:// ou http://.":        "",
		"  \x1b[1mhttps://github.com/a/b#installation\x1b[0m":    "  \x1b[1m" + link("https://github.com/a/b#installation") + "\x1b[0m",
		"Voir https://a.example/x, puis http://[fd00::1]:8095/.": "Voir " + link("https://a.example/x") + ", puis " + link("http://[fd00::1]:8095/") + ".",
		"(https://a.example/?a=1&b=2%20)":                        "(" + link("https://a.example/?a=1&b=2%20") + ")",
		"https://discord.example/api/<id>/<jeton>":               "", // un modèle
		"https://a.example/tres-lo…":                             "", // coupée
		"https://a.example/\x1b]0;titre\x07":                     link("https://a.example/") + "\x1b]0;titre\x07",
		"https://a.example/« suite »":                            link("https://a.example/") + "« suite »",
	} {
		if want == "" {
			want = in
		}
		got := p.clickable(in)
		if got != want {
			t.Errorf("%q :\n %q, attendu\n %q", in, got, want)
		}
		if visible(got) != visible(in) {
			t.Errorf("%q : largeur %d, au lieu de %d", in, visible(got), visible(in))
		}
		if off := (palette{on: true, tty: true}).clickable(in); off != in {
			t.Errorf("sans liens : %q", off)
		}
	}
	const install = "https://github.com/Bloopps/dockbump#installation"
	for _, c := range []struct {
		term string
		want bool
	}{{"xterm-256color", true}, {"linux", false}, {"dumb", false}} {
		r := uninstallRig(t)
		r.vars["TERM"] = c.term
		_, output := atTerminal(t, r, []int{0})
		if code := r.run("uninstall", "--yes"); code != 0 {
			t.Fatalf("%s : code %d", c.term, code)
		}
		raw, _ := os.ReadFile(r.env.Stdout.(*os.File).Name())
		if strings.Contains(string(raw), link(install)) != c.want || strings.Contains(string(raw), "\x1b]") != c.want || !strings.Contains(output(), install) {
			t.Errorf("TERM=%s : %q", c.term, raw)
		}
	}
	r := uninstallRig(t) // dans un tube : le texte seul
	r.run("uninstall", "--yes")
	r.must(install)
	r.mustNot("\x1b")
	if got := p.linked([]string{"a", "https://a.example/"}); got[0] != "a" || got[1] != link("https://a.example/") {
		t.Errorf("écran : %q", got)
	}
}
