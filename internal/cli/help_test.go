package cli

import (
	"slices"
	"strings"
	"testing"
)

// Chaque commande a sa fiche, chaque option y est décrite, et rien n'y est décrit qui n'existe pas.
func TestEveryCommandAndOptionIsInTheHelp(t *testing.T) {
	names := commandNames()
	for cmd, spec := range subcommands {
		e := helpFor(cmd)
		if e == nil {
			t.Errorf("%s : absente de l'aide", cmd)
			continue
		}
		var told []string
		for _, o := range e.opts {
			told = append(told, strings.Fields(o[0])[0])
		}
		for _, f := range slices.Concat(spec.flags, spec.valued, spec.optBool) {
			if !slices.Contains(told, f) {
				t.Errorf("%s : option %s absente de l'aide", cmd, f)
			}
		}
		for _, f := range told {
			if !slices.Contains(spec.flags, f) && !slices.Contains(spec.valued, f) && !slices.Contains(spec.optBool, f) {
				t.Errorf("%s : l'aide décrit %s, qui n'existe pas", cmd, f)
			}
		}
		if (spec.names == "") != (e.args == "") {
			t.Errorf("%s : l'aide et la commande ne s'accordent pas sur les noms (%q, %q)", cmd, spec.names, e.args)
		}
	}
	for _, n := range names {
		if _, ok := subcommands[n]; !ok && n != "help" {
			t.Errorf("l'aide décrit %s, qui n'existe pas", n)
		}
	}
	for i, n := range names {
		if slices.Contains(names[:i], n) {
			t.Errorf("%s : deux fiches", n)
		}
	}
}

// Les textes de l'aide : une ligne sans point pour chaque commande, des phrases complètes et courtes ailleurs.
func TestHelpTextsAreShortAndComplete(t *testing.T) {
	for _, g := range helpGroups {
		for _, e := range g.entries {
			if n := visible(e.brief); n > 72 || strings.HasSuffix(e.brief, ".") {
				t.Errorf("%s : résumé de %d colonnes : %q", e.name, n, e.brief)
			}
			for _, s := range e.text {
				if visible(s) > 125 || !strings.HasSuffix(s, ".") {
					t.Errorf("%s : %q", e.name, s)
				}
			}
			for _, o := range e.opts {
				if visible(o[1]) > 80 || strings.HasSuffix(o[1], ".") {
					t.Errorf("%s %s : %q", e.name, o[0], o[1])
				}
			}
		}
	}
	for _, l := range strings.Split(helpOverview(palette{}, false), "\n") {
		if visible(l) > 90 {
			t.Errorf("aide courte, ligne de %d colonnes : %q", visible(l), l)
		}
	}
}

func TestHelpIsFoundWhereverItIsAsked(t *testing.T) {
	short, full, detail := "Toutes les commandes : dockbump help --all", "Options générales", "Utilisation : sudo dockbump check [NOM…] [OPTIONS]"
	for _, c := range []struct{ args, want, not string }{
		{"help", short, full}, {"--help", short, full}, {"-h", short, full},
		{"help --all", full, short},
		{"help check", detail, short}, {"check --help", detail, short}, {"check -h", detail, short}, {"--help check", detail, short},
		{"set-webhook --help", "Configurer les notifications.", short},
	} {
		r := newRig(t, "")
		if code := r.run(strings.Fields(c.args)...); code != 0 || !strings.Contains(r.out.String(), c.want) || strings.Contains(r.out.String(), c.not) {
			t.Errorf("%s : code %d\n%s%s", c.args, code, r.out, r.errOut)
		}
	}
	r := newRig(t, "")
	if code := r.run("hold", "--", "--help"); code == 0 {
		t.Error("après --, c'est un nom")
	}
}

func TestATypoGetsASuggestionNotAList(t *testing.T) {
	for args, want := range map[string]string{
		"chek":             "✗ Commande inconnue : chek\n  Vouliez-vous dire « check » ?\n  Aide : dockbump help\n",
		"explose":          "✗ Commande inconnue : explose\n  Aide : dockbump help\n",
		"help chek":        "✗ Commande inconnue : chek\n  Vouliez-vous dire « check » ?\n  Aide : dockbump help\n",
		"update --chek":    "✗ Option inconnue pour la commande update : --chek\n  Vouliez-vous dire « --check » ?\n  Aide : dockbump help update\n",
		"check --dry-run":  "✗ Option inconnue pour la commande check : --dry-run\n  Elle se place avant la commande :\n    sudo dockbump --dry-run check\n  Aide : dockbump help check\n",
		"now app --yes=no": "✗ L'option --yes n'accepte pas de valeur\n  Aide : dockbump help now\n",
		"hold":             "✗ Il manque un nom\n  Utilisation : sudo dockbump hold NOM…\n  Aide : dockbump help hold\n",
		"list app":         "✗ La commande list n'accepte pas d'argument\n  Aide : dockbump help list\n",
	} {
		r := newRig(t, "[app]\n")
		if code := r.run(strings.Fields(args)...); code != 2 || r.errOut.String() != want || r.out.Len() > 0 {
			t.Errorf("%s : code %d\n%s%s\nattendu :\n%s", args, code, r.out, r.errOut, want)
		}
	}
	r := newRig(t, "[app]\n[edge]\n")
	if code := r.run("hold", "edeg"); code != 1 {
		t.Errorf("code %d", code)
	}
	r.must("✗ Application ou service inconnu : edeg\n  Vouliez-vous dire « edge » ?\n  Pour afficher les applications suivies :\n    sudo dockbump list\n")
}

// Une ligne trop longue se replie sous son début ; une commande, jamais.
func TestAMessageWrapsItsTextNotItsCommands(t *testing.T) {
	long := "sudo dockbump " + strings.Repeat("x", 60)
	got := palette{width: 40}.failure("Une phrase assez longue pour ne pas tenir sur une seule ligne\nÀ lancer :\n  " + long)
	want := "✗ Une phrase assez longue pour ne pas\n  tenir sur une seule ligne\n  À lancer :\n    " + long
	if got != want {
		t.Errorf("obtenu :\n%s", got)
	}
}
