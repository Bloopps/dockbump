package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestReadDelay(t *testing.T) {
	for text, want := range map[string]string{"5": "5d", " 5 jours ": "5d", "1 jour": "1d", "5j": "5d", "5D": "5d", "12h": "12h", "12 heures": "12h", "1 heure": "1h",
		"48h": "2d", "36 h": "36h", "2 semaines": "14d", "1w": "7d", "0": "0", "0 jour": "0", "365": "365d", "52 semaines": "364d", "007": "7d"} {
		if got, err := readDelay(text); err != nil || got != want {
			t.Errorf("%q : %q, %v ; attendu %q", text, got, err, want)
		} else if _, err := checkChoices([]byte("delai = " + tomlQuote(got) + "\n")); err != nil {
			t.Errorf("%q : %q refusé dans le fichier : %v", text, got, err)
		}
	}
	// 1m : une minute ou un mois ? Une durée mal comprise installerait trop tôt.
	for _, text := range []string{"", " ", "1m", "1 mois", "30 min", "90s", "2 s", "-1", "1,5", "1.5", "trois", "5 jours 12h", "366", "53w", "9000h", "99999999999999999999", "5\n6"} {
		if got, err := readDelay(text); err == nil {
			t.Errorf("%q : accepté, %q", text, got)
		}
	}
}

func TestDelayTexts(t *testing.T) {
	for d, want := range map[string][3]string{"1d": {"1 jour", "après 1 jour", "1 j"}, "7d": {"7 jours", "après 7 jours", "7 j"}, "1w": {"7 jours", "après 7 jours", "7 j"},
		"1h": {"1 heure", "après 1 heure", "1 h"}, "12h": {"12 heures", "après 12 heures", "12 h"}, "90m": {"90 min", "après 90 min", "90 min"}, "0": {"Aucun délai", "sans délai", "aucun"}} {
		if got := [3]string{humanDelay(d), afterDelay(d), shortDelay(d)}; got != want {
			t.Errorf("%s : %q, attendu %q", d, got, want)
		}
	}
	if got := delayOptions("24h", "12h", "3d", "30d"); !slices.Equal(got, []string{"12h", "1d", "3d", "7d", "14d", "30d"}) {
		t.Errorf("délais proposés : %q", got)
	}
}

const otherDelay = 4 // « Autre délai », après 1, 3, 7 et 14 jours

// Un délai saisi se corrige sur place, est proposé d'avance quand on y revient, et arrive dans le fichier.
func TestInitTakesAnyDelay(t *testing.T) {
	r := newInitRig(t)
	recap, screen := r.recap(turn{qApps, nothing}, turn{qMode, 1},
		turn{qDelay, otherDelay}, turn{qDelay, goBack{}}, // Échap revient aux délais proposés
		turn{qDelay, enter(otherDelay)}, turn{qDelay, "bientôt"}, turn{qDelay, "5 jours"},
		turn{qHours, goBack{}}, turn{qDelay, enter(2)}, // 1, 3, puis 5 jours
		turn{qHours, goBack{}}, turn{qDelay, otherDelay + 1}, turn{qDelay, "demain"}, turn{qDelay, "6"}, turn{qHours, 0}, turn{qTell, byNothing}, turn{qRecap, 0})
	mustHave(t, recap, "Nouvelles versions installées automatiquement après 6 jours Sécurité ")
	if got := r.read(); !strings.Contains(got, "\ndelai = \"6d\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	if got := screen; strings.Count(got, "✓ Délai 6 jours ") != 1 || strings.Contains(got, "Autre délai") || strings.Contains(got, "demain") {
		t.Fatalf("écran :\n%s", got)
	}
}

// Un délai court : la ligne des correctifs de sécurité, qui n'attendent pas plus longtemps, n'a plus lieu d'être.
func TestInitRecapWithAShortDelay(t *testing.T) {
	for typed, want := range map[string]string{"2h": "installées automatiquement après 2 heures Vérification", "0": "installées automatiquement, sans délai Vérification"} {
		r := newInitRig(t)
		recap, _ := r.recap(turn{qApps, nothing}, turn{qMode, 1}, turn{qDelay, otherDelay}, turn{qDelay, typed}, turn{qHours, 0}, turn{qTell, byNothing}, turn{qRecap, 0})
		mustHave(t, recap, want)
	}
}

// La seule application installée automatiquement a un délai court : même chose, le délai commun ne lui sert pas.
func TestInitRecapFollowsTheDelayOfTheApplication(t *testing.T) {
	r := newInitRig(t)
	recap, _ := r.recap(turn{qApps, nothing}, turn{qMode, 2}, turn{qEach, func(l *pickList) { keys(l, " "); wait(t, l, "2h") }}, turn{qHours, 0},
		turn{qTell, byNothing}, turn{qRecap, 0})
	mustHave(t, recap, "Installer après 2 heures : app Vérification")
}

// Au terminal : la touche d, une durée saisie, puis la liste à la même place.
func TestInitAsksADelayAtARealTerminal(t *testing.T) {
	got := newInitRig(t).atTerminal([]touch{
		{"3 applications sélectionnées", "\r"}, {qMode, "\x1b[B"}, {"▌ L'installer", "\x1b[B"}, {"▌ Choisir", "\r"}, {"▌ app", "\x1b[B"}, {"▌ edge", " "},
		{"dont 1 en", "d"}, {"Délai pour edge", "\x1b[A"}, {"▌ 1 jour", "\x1b[A"}, {"▌ Autre délai", "\r"}, {"Par exemple", "10\r"},
		{"Installer   10 j", "\r"}, {qHours, "\r"}, {qTell, "\x1b[A"}, {"▌ Plus tard", "\r"}, {"▌ Enregistrer", "\r"},
	}, func(i int, got string) {
		if i > 6 && strings.Contains(got, qEach) != (i == 11) || strings.Contains(got, "✓ Délai") {
			t.Errorf("touche %d, écran :\n%s", i, got)
		}
	})
	mustHave(t, got, "après 10 jours : edge")
}

// d ouvre la question du délai pour la ligne, avec celui qui s'y applique ; la liste revient ensuite, telle quelle.
func TestInitAsksTheDelayOfOneApplication(t *testing.T) {
	r := newInitRig(t)
	one := "Délai pour edge"
	at := func(want string, ks ...string) func(*pickList) int {
		return func(l *pickList) int {
			if c := l.rows[1]; c.mode+c.delay != want || len(ks) > 0 && ks[0] == "d" && l.cur != 1 {
				t.Errorf("edge %q (ligne %d), attendu %q", c.mode+c.delay, l.cur, want)
			}
			return keys(l, ks...)
		}
	}
	recap, screen := r.recap(turn{qApps, nothing}, turn{qMode, 2},
		turn{qEach, at("notify", "\x1b[B", " ", "d")}, turn{one, goBack{}}, // Échap : rien n'est changé
		turn{qEach, at("auto", "d")}, turn{one, enter(1)}, turn{qEach, at("auto", "d")}, turn{one, otherDelay}, turn{one, "10"},
		turn{qEach, at("auto10d", "d")}, turn{one, enter(3)}, // 1, 3, 7, puis 10 jours
		turn{qEach, at("auto10d")}, turn{qHours, 0}, turn{qTell, byNothing}, turn{qRecap, 0})
	mustHave(t, recap, "Installer après 10 jours : edge")
	if got := r.read(); !strings.Contains(got, "\n[edge]\nmode = \"auto\"\ndelai = \"10d\"\n") || !strings.Contains(got, "\ndelai = \"3d\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	if strings.Contains(screen, "✓ Délai") {
		t.Fatalf("la réponse se lit dans la liste :\n%s", screen)
	}
}

// Hors terminal : le numéro, puis la durée ; Entrée revient aux délais proposés.
func TestInitTakesAnyDelayWithoutATerminal(t *testing.T) {
	r := newInitRig(t)
	r.env.Stdin = lines("", "2", "5", "", "5", "1m", "12 heures", "", "", "", "")
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if got := r.read(); !strings.Contains(got, "\ndelai = \"12h\"\n") {
		t.Fatalf("fichier :\n%s", got)
	}
	mustHave(t, r.out.String(), "5. Autre délai (en heures, en jours ou en semaines)", "Durée non reconnue. Exemples : 5 jours, 12 heures, 2 semaines.", "✓ 12 heures\n")
}
