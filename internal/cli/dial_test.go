package cli

import (
	"slices"
	"strings"
	"testing"
)

// dialed tape ce texte ; + - < > : les flèches.
func dialed(d *dial, text string) {
	for _, r := range text {
		k := string(r)
		if a, ok := map[string]string{"+": keyUp, "-": keyDown, "<": keyLeft, ">": keyRight}[k]; ok {
			k = a
		}
		d.key(k)
	}
}

func TestDialSetsHours(t *testing.T) {
	for typed, want := range map[string]string{"": "23h-6h",
		"+": "0h-6h", "--": "21h-6h", ">+": "23h-7h", ">--<-": "22h-4h", // les flèches
		"\t+\t+": "0h-7h",
		"12h 1":  "12h-1h", "2h 5": "2h-5h", "2 5": "2h-5h", "de 22h à 7h": "22h-7h", "22:00 à 6:00": "22h-6h", "22:30 5:45": "22h-5h", "224": "22h-4h", "7": "7h-6h", // les chiffres
		"30": "3h-0h", "1h 25": "1h-5h", "20h>21": "20h-21h", ">12": "23h-12h", ">123": "23h-3h", "zut": "23h-6h", "\x7f": "23h-6h"} {
		d := newDial(true, "")
		dialed(d, typed)
		if got := d.text(); got != want {
			t.Errorf("%q : %s, attendu %s", typed, got, want)
		}
	}
	d := newDial(true, "")
	if d.key("\x1bOC"); d.at != 1 { // la même flèche, sur d'autres terminaux
		t.Error("→")
	}
	d = newDial(true, "05:00-07:00") // une plage vide n'est jamais atteinte par les flèches
	for range 60 {
		d.key(keyUp)
		if _, err := readHours(d.text()); err != nil {
			t.Fatalf("%s : %v", d.text(), err)
		}
	}
	for current, want := range map[string]string{"02:00-05:00": "2h-5h", "22:30-01:00": "22h-1h", "03:00-03:30": "23h-6h", "?": "23h-6h"} {
		if got := newDial(true, current).text(); got != want {
			t.Errorf("à partir de %q : %s, attendu %s", current, got, want)
		}
	}
}

func TestDialSetsADelay(t *testing.T) {
	for typed, want := range map[string]string{"": "3 jours", "+": "4 jours", "---": "1 jour", ">+": "3 semaines", ">-": "3 heures", ">++": "3 heures",
		"5": "5 jours", "12h": "12 heures", "12 heures": "12 heures", "5 jours": "5 jours", "5j": "5 jours", "2 semaines": "2 semaines", "1 semaine": "1 semaine", "h": "3 heures",
		"10": "10 jours", "0": "1 jour", "05": "5 jours", "365": "365 jours", "366": "6 jours", "60 s": "52 semaines", ">8": "8 jours", "4>5": "5 jours", "2 mois": "2 jours"} {
		d := newDial(false, "3d")
		dialed(d, typed)
		if got := d.text(); got != want {
			t.Errorf("%q : %s, attendu %s", typed, got, want)
		} else if _, err := readDelay(got); err != nil {
			t.Errorf("%s : %v", got, err)
		}
	}
	d := newDial(false, "365d")
	if d.key(keyUp); d.text() != "365 jours" {
		t.Errorf("un an au plus : %s", d.text())
	}
	if dialed(d, ">8"); d.at != 0 { // un chiffre ramène au nombre
		t.Error("les flèches changent ce qui vient d'être tapé")
	}
	for current, want := range map[string]string{"14d": "14 jours", "36h": "36 heures", "24h": "1 jour", "1w": "7 jours", "90m": "5 jours", "0": "5 jours", "999d": "5 jours", "": "5 jours"} {
		if got := newDial(false, current).text(); got != want {
			t.Errorf("à partir de %q : %s, attendu %s", current, got, want)
		}
	}
}

// Dans edit, les délais et les heures se règlent, le reste s'écrit.
func TestMenuDialsDelaysAndHours(t *testing.T) {
	for _, s := range settingsList {
		m := testMenu(t, menuFile, "")
		if m.ask(s, "", nil); (m.input.dial != nil) != slices.Contains([]string{"delai", "delai_securite", "fenetre"}, s.key) {
			t.Errorf("%s : réglé = %v", s.key, m.input.dial != nil)
		}
	}
	if v, err := settingOf(keyFast).parse("2 jours"); err != nil || v[0] != "2d" {
		t.Errorf("délai de sécurité : %q, %v", v, err)
	}
}

func TestDialScreen(t *testing.T) {
	in := &secretInput{step: progress{4, 7}, title: qHours, back: true, dial: newDial(true, "")}
	show := func() string { return screenOf(strings.Join(in.lines(ttyPalette(100), 100), "\n")) }
	mustHave(t, show(), "▌ De ‹ 23:00 › à   06:00", "↑↓  changer", "←→  début ou fin", "Entrée  valider", "Échap  retour", "q  quitter")
	if in.key("q") != keyQuit || in.key(keyEsc) != keyPrev || in.key(keyRight) != keyContinue {
		t.Fatal("q quitte, Échap revient, → passe à la fin")
	}
	mustHave(t, show(), "▌ De   23:00   à ‹ 06:00 ›")
	if in.key("\r") != keyDone || in.buf != "23h-6h" {
		t.Fatalf("Entrée : %q", in.buf)
	}
	in = &secretInput{title: qDelay, dial: newDial(false, "3d")}
	if s := show(); !strings.Contains(s, "▌ ‹ 3 ›  jours") || strings.Contains(s, "Échap") {
		t.Fatalf("délai :\n%s", s)
	}
	if strings.Contains(show(), "│\n │                                                                           │\n │                                                                           │\n") {
		t.Fatalf("une seule ligne vide sous le titre :\n%s", show())
	}
}
