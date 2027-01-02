package cli

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/state"
)

// Menu de `edit`, touche par touche, sans terminal.

const menuFile = `# mes choix
delai = "3d"   # commun

# la boutique
[app]
mode = "notify"  # pour l'instant
ignorer = [
  "cron", # trop bavard
]

[app.web]
# la nuit
fenetre = "02:00-05:00"

[edge]
`

// menuWorld : « app » (web, worker et api liés, cron, base écartée), « edge » (Traefik), « other » (non suivie).
func menuWorld() []*stacks.Stack {
	db := stackSvc("app", "db", "postgres")
	db.Excluded = "base de données sans version précise : avec le tag « latest »"
	api, worker := stackSvc("app", "api", "ghcr.io/acme/back:1"), stackSvc("app", "worker", "ghcr.io/acme/back:1")
	api.Group, worker.Group = "g", "g"
	return []*stacks.Stack{
		{Name: "app", Services: []*stacks.Service{db, stackSvc("app", "web", "ghcr.io/acme/app:1"), api, worker, stackSvc("app", "cron", "ghcr.io/acme/cron:1")}},
		{Name: "edge", Services: []*stacks.Service{stackSvc("edge", "traefik", "traefik:v3.6")}},
		{Name: "other", Services: []*stacks.Service{stackSvc("other", "x", "nginx:1")}},
	}
}

func testMenu(t *testing.T, text, noAPI string) *menu {
	t.Helper()
	m, err := newMenu(text, menuWorld(), map[string]traefikInfo{"edge": {services: []string{"traefik"}, problem: noAPI}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func press(m *menu, ks ...string) int {
	r := keyContinue
	for _, k := range ks {
		r = m.key(k)
	}
	return r
}

func typed(m *menu, text string) {
	for _, r := range text {
		m.key(string(r))
	}
	m.key(keyEnter)
}

// goTo met le curseur sur la ligne dont le libellé commence par label.
func goTo(t *testing.T, m *menu, label string) {
	t.Helper()
	for i, r := range m.rows() {
		if r.pick && strings.HasPrefix(r.label, label) {
			m.top().cur = i
			return
		}
	}
	t.Fatalf("ligne « %s » absente :\n%s", label, screenText(m))
}

func openRow(t *testing.T, m *menu, labels ...string) {
	t.Helper()
	for _, l := range labels {
		goTo(t, m, l)
		m.key(keyEnter)
	}
}

func screenText(m *menu) string { return strings.Join(m.lines(palette{}, 120), "\n") }

func applied(t *testing.T, m *menu, text string) string {
	t.Helper()
	out, err := m.apply(text)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checkChoices([]byte(out)); err != nil {
		t.Fatalf("fichier invalide : %v\n%s", err, out)
	}
	return out
}

func mustHave(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("« %s » absent de :\n%s", w, text)
		}
	}
}

func TestMenuChangesOneValueAndNothingElse(t *testing.T) {
	m := testMenu(t, menuFile, "")
	goTo(t, m, "app")
	press(m, "m")
	want := strings.Replace(menuFile, `mode = "notify"`, `mode = "auto"`, 1)
	if got := applied(t, m, menuFile); got != want {
		t.Fatalf("obtenu :\n%s", got)
	}
	mustHave(t, screenText(m), "● 1 changement non enregistré. Pour enregistrer : touche s", "● avant : Prévenir")
	// revenu à la valeur du fichier : plus aucun changement
	press(m, "m", "m")
	if m.changeCount() != 0 || strings.Contains(screenText(m), "non enregistré") || applied(t, m, menuFile) != menuFile {
		t.Fatalf("%d changement(s)\n%s", m.changeCount(), applied(t, m, menuFile))
	}
	if press(m, "s") != keyContinue || m.msg != "Aucun changement à enregistrer." {
		t.Fatalf("s sans changement : %q", m.msg)
	}
}

func TestMenuHomeAndStackScreens(t *testing.T) {
	m := testMenu(t, menuFile, "réponse illisible")
	home := screenText(m)
	mustHave(t, home, "Réglages communs", "plugins : Prévenir", "+ Suivre une autre application")
	if strings.Contains(home, "other") {
		t.Fatal("une pile non suivie n'est pas dans la liste")
	}
	openRow(t, m, "app")
	mustHave(t, screenText(m), "Réglages › app", "‹ Prévenir ›", "3 suivis", "Ne plus suivre app")
	openRow(t, m, "Services")
	if strings.Contains(screenText(m), "réglage à part") {
		t.Fatal("les heures de web, en « Prévenir », ne comptent pas")
	}
	m = testMenu(t, strings.Replace(menuFile, `mode = "notify"`, `mode = "auto"`, 1), "réponse illisible")
	openRow(t, m, "app")
	s := screenText(m)
	mustHave(t, s, "‹ Installer automatiquement ›", "réglage commun · sauf web")
	if strings.Contains(s, "Plugins Traefik") {
		t.Fatal("plugins montrés sans Traefik")
	}
	openRow(t, m, "Services")
	mustHave(t, screenText(m), "[x] web", "1 réglage à part", "[x] api + worker", "même image : mis à jour ensemble", "[ ] cron", "non suivi", "non suivi : base sans version précise")
	press(m, keyEsc, "q")
	if len(m.screens) != 1 {
		t.Fatal("Échap et q reviennent en arrière")
	}
	if press(m, "q") != keyQuit {
		t.Fatal("q quitte sans question quand rien n'a changé")
	}
}

func TestMenuPluginsAutoNeedsTheTraefikAPI(t *testing.T) {
	m := testMenu(t, menuFile, "réponse illisible")
	openRow(t, m, "edge")
	goTo(t, m, "Plugins")
	mustHave(t, screenText(m), "Installation automatique impossible pour l'instant")
	for _, k := range []string{keyRight, " ", keyEnter, keyRight} {
		press(m, k)
		if v := m.cur[scope{stack: "edge"}][keyPlugins]; v != nil && v[0] == "auto" {
			t.Fatalf("%q : auto sans API", k)
		}
	}
	m = testMenu(t, menuFile, "")
	openRow(t, m, "edge")
	goTo(t, m, "Plugins")
	press(m, keyRight)
	mustHave(t, applied(t, m, menuFile), "[edge]\nplugins = \"auto\"\n")
	mustHave(t, strings.Join(m.summary(palette{}), "\n"), "Seront désormais installés automatiquement", "plugins de edge")
}

func TestMenuTypedValuesAreCheckedLikeTheFile(t *testing.T) {
	m := testMenu(t, menuFile, "")
	m.set(target{stack: "edge"}, settingOf(keyMode), []string{"auto"})
	openRow(t, m, "edge")
	goTo(t, m, "Délai")
	press(m, keyEnter)
	mustHave(t, screenText(m), "Autre délai :", "‹3› jours", "←→ nombre ou unité", "Échap annuler") // part de la valeur en place
	typed(m, "12 jours")
	if m.input != nil || m.cur[scope{stack: "edge"}]["delai"][0] != "12d" {
		t.Fatalf("saisie : %+v", m.cur)
	}
	press(m, keyEnter)
	typed(m, "36h")
	if m.input != nil || m.cur[scope{stack: "edge"}]["delai"][0] != "36h" {
		t.Fatalf("saisie : %+v", m.cur)
	}
	mustHave(t, screenText(m), "‹ 36 h ›", "r valeur par défaut")
	goTo(t, m, "Heures")
	press(m, keyEnter)
	mustHave(t, screenText(m), "Autre plage :", "De ‹23›:00 à 06:00", "←→ heures ou minutes", hourlyNote)
	typed(m, "3h-3h")
	mustHave(t, m.input.err, "identiques")
	press(m, keyUp)
	if m.input.err != "" {
		t.Fatal("la raison s'efface dès que la plage change")
	}
	press(m, keyEsc)
	if m.input != nil || len(m.screens) != 2 {
		t.Fatal("Échap annule la saisie seulement")
	}
	openRow(t, m, "Réglages avancés", "Adresse")
	typed(m, "exemple.fr")
	mustHave(t, m.input.err, "adresse non valide")
	press(m, "\x15")
	typed(m, "https://exemple.fr/ok")
	openRow(t, m, "Codes")
	press(m, "\x15")
	typed(m, "20")
	mustHave(t, m.input.err, "n'est pas un code HTTP")
	press(m, "\x15")
	typed(m, "700")
	mustHave(t, m.input.err, "100 à 599")
	press(m, "\x15")
	typed(m, "200, 302")
	openRow(t, m, "Dépôt GitHub", "+ Ajouter")
	typed(m, "pas un dépôt")
	mustHave(t, m.input.err, "propriétaire/dépôt")
	press(m, "\x15")
	typed(m, "acme/edge")
	want := menuFile + "mode = \"auto\"\ndelai = \"36h\"\ndepot = \"acme/edge\"\n\n[edge.traefik]\nverifier_url = \"https://exemple.fr/ok\"\ncodes_attendus = [200, 302]\n"
	if got := applied(t, m, menuFile); got != want {
		t.Fatalf("obtenu :\n%s", got)
	}
	// retirer l'adresse retire ses codes, et la table avec
	press(m, keyEsc)
	goTo(t, m, "Adresse")
	press(m, "r")
	mustHave(t, applied(t, m, menuFile), "depot = ")
	if strings.Contains(applied(t, m, menuFile), "traefik") {
		t.Fatal("codes restés sans adresse")
	}
}

func TestMenuListsAddEditAndRemoveItems(t *testing.T) {
	m := testMenu(t, menuFile, "")
	openRow(t, m, "app", "Réglages avancés", "Notes à ignorer", "+ Ajouter")
	typed(m, `^chore\b`)
	openRow(t, m, "+ Ajouter")
	typed(m, "(")
	mustHave(t, m.input.err, "expression non valide")
	press(m, "\x15")
	typed(m, "docs?, tests")
	mustHave(t, applied(t, m, menuFile), `notes_ignorer = ["^chore\\b", "docs?, tests"]`)
	goTo(t, m, "^chore")
	press(m, "x")
	mustHave(t, applied(t, m, menuFile), `notes_ignorer = ["docs?, tests"]`)
	press(m, "x")
	if m.changeCount() != 0 || applied(t, m, menuFile) != menuFile {
		t.Fatalf("liste vidée :\n%s", applied(t, m, menuFile))
	}
}

func TestMenuServicesOfTheSameImageStayTogether(t *testing.T) {
	m := testMenu(t, menuFile, "")
	openRow(t, m, "app", "Services", "[x] api + worker")
	goTo(t, m, "Mode")
	press(m, keyRight)
	openRow(t, m, "Réglages avancés", "Adresse à tester (worker)")
	typed(m, "http://worker/ok")
	got := applied(t, m, menuFile)
	mustHave(t, got, "[app.api]\nmode = \"auto\"\n", "[app.worker]\nmode = \"auto\"\nverifier_url = \"http://worker/ok\"\ncodes_attendus = [200]\n")
	sum := strings.Join(m.summary(palette{}), "\n")
	mustHave(t, sum, "api + worker · Mode : Prévenir → Installer automatiquement", "worker · Adresse à tester : Aucune → http://worker/ok", "app/api, après 3 jours", "app/worker, après 3 jours")
	if strings.Contains(sum, "app/web,") || strings.Contains(sum, "différent") {
		t.Fatalf("résumé :\n%s", sum)
	}
	// écarter le groupe : ses deux membres, et leurs réglages
	press(m, keyEsc, keyEsc)
	goTo(t, m, "[x] api")
	press(m, " ")
	got = applied(t, m, menuFile)
	mustHave(t, got, "# trop bavard\nignorer = [\"cron\", \"api\", \"worker\"]\n")
	if strings.Contains(got, "[app.api]") {
		t.Fatal("réglages d'un service écarté")
	}
	// le dernier service suivi ne peut pas être écarté
	goTo(t, m, "[x] web")
	press(m, " ")
	mustHave(t, m.msg, "dernier service suivi")
	// cron suivi de nouveau ; web garde sa table et son commentaire
	goTo(t, m, "[ ] cron")
	press(m, " ")
	goTo(t, m, "[x] web")
	press(m, " ")
	got = applied(t, m, menuFile)
	mustHave(t, got, `ignorer = ["api", "worker", "web"]`)
	if strings.Contains(got, "[app.web]") || strings.Contains(got, "la nuit") {
		t.Fatalf("table de web restée :\n%s", got)
	}
	mustHave(t, strings.Join(m.summary(palette{}), "\n"), "web : ne sera plus suivi, ses réglages sont supprimés", "cron : sera suivi")
}

func TestMenuFollowsAndStopsFollowing(t *testing.T) {
	m := testMenu(t, menuFile, "")
	openRow(t, m, "+ Suivre", "other")
	if r := m.rows()[m.top().cur]; r.label != "other" {
		t.Fatalf("curseur sur %q", r.label)
	}
	press(m, "m")
	goTo(t, m, "app")
	press(m, "x")
	mustHave(t, screenText(m), "ne sera plus suivie")
	got := applied(t, m, menuFile)
	if got != "# mes choix\ndelai = \"3d\"   # commun\n\n[edge]\n\n[other]\nmode = \"auto\"\n" {
		t.Fatalf("obtenu :\n%s", got)
	}
	mustHave(t, strings.Join(m.summary(palette{}), "\n"), "ne sera plus suivie. Ses conteneurs ne sont pas modifiés.", "sera suivie. Mode : Installer automatiquement", "other, après 3 jours, à toute heure")
	press(m, "x") // de nouveau suivie
	goTo(t, m, "other")
	press(m, "x") // ajoutée puis retirée
	if m.changeCount() != 0 || applied(t, m, menuFile) != menuFile {
		t.Fatalf("restes :\n%s", applied(t, m, menuFile))
	}
	openRow(t, m, "+ Suivre", "other") // reprise : sans l'auto choisi avant
	if got := applied(t, m, menuFile); got != menuFile+"\n[other]\n" {
		t.Fatalf("obtenu :\n%s", got)
	}
}

func TestMenuStaleServicesCanBeForgotten(t *testing.T) {
	text := "[app]\nignorer = [\"parti\"]\n\n[app.vieux]\nmode = \"auto\"\n"
	m := testMenu(t, text, "")
	openRow(t, m, "app", "Services")
	mustHave(t, screenText(m), "n'existe plus")
	for _, n := range []string{"    vieux", "    parti"} {
		goTo(t, m, n)
		press(m, "x")
	}
	if got := applied(t, m, text); strings.TrimSpace(got) != "[app]" {
		t.Fatalf("obtenu :\n%s", got)
	}
	mustHave(t, strings.Join(m.summary(palette{}), "\n"), "vieux : ses réglages sont supprimés", "parti : retiré de la liste")
}

func TestMenuLeavingWithChangesAsksFirst(t *testing.T) {
	m := testMenu(t, menuFile, "")
	goTo(t, m, "app")
	press(m, "m")
	if press(m, "q") != keyContinue || !strings.Contains(m.msg, "1 changement non enregistré. Quitter sans enregistrer ?") {
		t.Fatalf("q : %q", m.msg)
	}
	if n := strings.Count(screenText(m), "changement non enregistré"); n != 1 {
		t.Fatalf("la question suffit, dit %d fois :\n%s", n, screenText(m))
	}
	if press(m, "n") != keyContinue || m.changeCount() != 1 {
		t.Fatal("non : on reste")
	}
	if press(m, "q", "s") != keyDone || press(m, keyEsc, "S") != keyDone {
		t.Fatal("s : on enregistre")
	}
	if press(m, "q", "o") != keyQuit {
		t.Fatal("oui : on quitte")
	}
	if press(testMenu(t, menuFile, ""), "\x03") != keyQuit {
		t.Fatal("Ctrl-C")
	}
}

func TestMenuInheritedValuesAreNotWrittenTwice(t *testing.T) {
	file := menuFile + "mode = \"auto\"\n"
	m := testMenu(t, file, "")
	openRow(t, m, "edge")
	goTo(t, m, "Délai")
	press(m, keyLeft) // 1 jour
	mustHave(t, applied(t, m, file), "[edge]\nmode = \"auto\"\ndelai = \"1d\"\n")
	press(m, keyRight) // 3 jours, comme toutes
	if m.changeCount() != 0 {
		t.Fatalf("écrit pour rien :\n%s", applied(t, m, file))
	}
	press(m, keyLeft, keyLeft, keyLeft) // ne boucle pas : reste à 1 jour
	if v := m.cur[scope{stack: "edge"}]["delai"]; v == nil || v[0] != "1d" {
		t.Fatalf("obtenu %v", v)
	}
}

func TestMenuFitsEveryTerminal(t *testing.T) {
	for _, w := range []int{30, 40, 60, 100} {
		for _, h := range []int{12, 24} {
			m := testMenu(t, menuFile+"mode = \"auto\"\n", "réponse illisible")
			m.height = h
			check := func() {
				t.Helper()
				ls := m.lines(palette{on: true}, w)
				for _, l := range ls {
					if visible(l) > w {
						t.Fatalf("ligne de %d colonnes dans %d : %q", visible(l), w, l)
					}
				}
				if w >= 60 && h == 24 && len(ls) >= h {
					t.Fatalf("%d lignes dans %d", len(ls), h)
				}
			}
			check()
			openRow(t, m, "edge")
			goTo(t, m, "Plugins")
			check()
			goTo(t, m, "Délai")
			press(m, keyEnter)
			typed(m, strings.Repeat("très long ", 12))
			check()
		}
	}
}

// Des touches au hasard : le fichier obtenu est toujours valide, dit exactement ce que montre l'écran, et garde les
// commentaires des piles restées suivies.
func TestMenuRandomKeysAlwaysGiveAFaithfulFile(t *testing.T) {
	keys := []string{keyUp, keyDown, keyDown, keyDown, keyLeft, keyRight, keyRight, keyEnter, keyEnter, " ", "m", "x", "r", keyEsc, "s"}
	inputs := []string{"2d", "36h", "01:00-04:30", "acme/x", "^doc", "https://exemple.fr/a", "200, 404", "n'importe quoi"}
	files := []string{menuFile, "[app]\n[edge]", "", "delai = '24h'\n[app]\nmode='auto'\n[app.api]\nmode='auto'\n[app.worker]\nmode='auto'\n",
		strings.ReplaceAll(menuFile, "\n", "\r\n"), "# intro\n[edge]\n[edge.traefik]\nplugins = \"auto\"\nverifier_url = \"http://a\"\ncodes_attendus = [\n200, # ok\n302]\n"}
	for seed := range int64(500) {
		rnd := rand.New(rand.NewSource(seed))
		text := files[seed%int64(len(files))]
		m := testMenu(t, text, map[bool]string{true: "", false: "non"}[rnd.Intn(2) == 0])
		for range 60 {
			if m.input != nil {
				press(m, "\x15")
				typed(m, inputs[rnd.Intn(len(inputs))])
				if m.input != nil {
					press(m, keyEsc)
				}
				continue
			}
			if m.leaving {
				press(m, "n")
			}
			m.key(keys[rnd.Intn(len(keys))])
			m.lines(palette{}, 80)
		}
		out := applied(t, m, text)
		again := testMenu(t, out, "")
		for _, st := range m.stacks {
			b := again.stackOf(st.name)
			if b.orig != st.on {
				t.Fatalf("graine %d : %s suivie %v, écran %v\n%s", seed, st.name, b.orig, st.on, out)
			}
			if !st.on {
				continue
			}
			if !slices.Equal(b.ign, st.ign) && len(b.ign)+len(st.ign) > 0 {
				t.Fatalf("graine %d : ignorer %v, écran %v", seed, b.ign, st.ign)
			}
		}
		for sc, kv := range m.cur {
			if st := m.stackOf(sc.stack); st != nil && !st.on {
				continue
			}
			for _, s := range settingsList {
				if !s.same(kv[s.key], again.orig[sc][s.key]) {
					t.Fatalf("graine %d : %v %s = %v dans le fichier, %v à l'écran\navant :\n%s\naprès :\n%s", seed, sc, s.key, again.orig[sc][s.key], kv[s.key], text, out)
				}
			}
		}
		for sc, kv := range again.orig {
			if m.cur[sc] == nil && len(kv) > 0 {
				t.Fatalf("graine %d : %v resté dans le fichier\n%s", seed, sc, out)
			}
		}
		if m.changeCount() == 0 && out != text {
			t.Fatalf("graine %d : aucun changement annoncé, mais le fichier change\n%q\n%q", seed, text, out)
		}
		if m.changeCount() > 0 && out == text {
			t.Fatalf("graine %d : changements annoncés, fichier identique : %s", seed, strings.Join(m.summary(palette{}), "\n"))
		}
		if seed%int64(len(files)) == 0 {
			mustHave(t, out, "# mes choix", "# commun")
			if m.stackOf("app").on {
				mustHave(t, out, "# la boutique", "# pour l'instant", "# trop bavard")
			}
		}
		if t.Failed() {
			t.Fatalf("graine %d", seed)
		}
	}
}

func TestMenuKeepsWhatWasWrittenInTheFile(t *testing.T) {
	// une valeur écrite égale à celle par défaut (racine), ou à celle de toutes (pile), reste écrite telle quelle
	text := "delai = \"24h\" # exprès\n\n[app]\ndelai = \"7d\" # exprès aussi\n\n[edge]\nmode = \"auto\"\n"
	m := testMenu(t, text, "")
	openRow(t, m, "Réglages communs")
	goTo(t, m, "Délai")
	press(m, keyRight, keyLeft)
	if m.changeCount() != 0 || applied(t, m, text) != text {
		t.Fatalf("aller-retour :\n%s", applied(t, m, text))
	}
	m = testMenu(t, "delai = \"3d\" # exprès\n\n[edge]\nmode = \"auto\"\n", "")
	openRow(t, m, "Réglages communs")
	goTo(t, m, "Délai")
	press(m, keyRight, keyLeft)
	if m.changeCount() != 0 || applied(t, m, "delai = \"3d\" # exprès\n\n[edge]\nmode = \"auto\"\n") != "delai = \"3d\" # exprès\n\n[edge]\nmode = \"auto\"\n" {
		t.Fatal("la valeur par défaut écrite dans le fichier a été retirée")
	}
	text = strings.Replace(text, "[app]\n", "[app]\nmode = \"auto\"\n", 1)
	m = testMenu(t, text, "")
	openRow(t, m, "app")
	goTo(t, m, "Délai")
	press(m, keyLeft, keyLeft)
	mustHave(t, applied(t, m, text), "delai = \"24h\" # exprès\n\n[app]\nmode = \"auto\"\n# exprès aussi\n") // 1 jour = 24h : comme toutes
	// un mode écrit reste écrit, même égal à celui par défaut
	text = "[app]\nmode = \"auto\" # voulu\n"
	m = testMenu(t, text, "")
	goTo(t, m, "app")
	press(m, "m", "m")
	if got := applied(t, m, text); got != "[app]\nmode = \"notify\" # voulu\n" {
		t.Fatalf("obtenu :\n%s", got)
	}
}

func TestMenuServiceFollowedAgainGetsItsSettingsBack(t *testing.T) {
	m := testMenu(t, menuFile, "")
	openRow(t, m, "app", "Services")
	goTo(t, m, "[x] web")
	press(m, " ")
	goTo(t, m, "[ ] web")
	press(m, " ")
	if m.changeCount() != 0 || applied(t, m, menuFile) != menuFile {
		t.Fatalf("obtenu :\n%s", applied(t, m, menuFile))
	}
	// suivi de nouveau dans une pile en auto : il s'installera seul, le résumé le dit
	text := "[app]\nmode = \"auto\"\nignorer = [\"web\"]\n"
	m = testMenu(t, text, "")
	openRow(t, m, "app", "Services")
	goTo(t, m, "[ ] web")
	press(m, " ")
	sum := strings.Join(m.summary(palette{}), "\n")
	mustHave(t, sum, "Seront désormais installés automatiquement", "app/web, après")
	if strings.Contains(sum, "app/cron, après") {
		t.Fatalf("cron s'installait déjà seul :\n%s", sum)
	}
}

func TestTomlEditKeepsCommentsAndLineEndings(t *testing.T) {
	sc := scope{"app", "web"}
	got, err := unsetKey("[app]\n\n[app.web]\nmode = \"auto\" # la nuit\n", sc, keyMode)
	if err != nil || got != "[app]\n\n[app.web]\n# la nuit\n" {
		t.Fatalf("%v\n%s", err, got)
	}
	got, err = setKey("[app]\r\n", sc, keyMode, `"auto"`)
	if err != nil || got != "[app]\r\n\r\n[app.web]\r\nmode = \"auto\"\r\n" {
		t.Fatalf("%v\n%q", err, got)
	}
}

// ── la commande ──

func menuRig(t *testing.T, text string, steps ...func(*menu) error) *rig {
	t.Helper()
	r := newRig(t, text)
	r.world = menuWorld()
	i := 0
	r.env.EditMenu = func(_ palette, m *menu) error {
		if i >= len(steps) {
			return errQuit
		}
		i++
		return steps[i-1](m)
	}
	r.env.Edit = func(string) error { t.Fatal("éditeur ouvert"); return nil }
	return r
}

func autoApp(m *menu) error {
	for i, x := range m.rows() {
		if x.label == "app" {
			m.top().cur = i
		}
	}
	m.key("m")
	return nil
}

func TestEditMenuShowsTheSummaryThenWritesWithABackup(t *testing.T) {
	r := menuRig(t, menuFile, autoApp)
	r.env.Stdin = strings.NewReader("o\n")
	if code := r.run("edit"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.out, r.errOut)
	}
	r.must("Mode : Prévenir → Installer automatiquement")
	r.must("Seront désormais installés automatiquement")
	r.must("Réglages enregistrés. Ils s'appliquent dès la prochaine vérification.")
	if r.read() != strings.Replace(menuFile, `mode = "notify"`, `mode = "auto"`, 1) || len(r.backups()) != 1 {
		t.Fatalf("fichier :\n%s\n%v", r.read(), r.backups())
	}
}

func TestEditMenuWritesNothingWithoutAYes(t *testing.T) {
	kept := false
	r := menuRig(t, menuFile, autoApp, func(m *menu) error {
		kept = m.changeCount() == 1 && strings.Contains(m.msg, "Rien n'a été enregistré")
		return errQuit
	})
	r.env.Stdin = strings.NewReader("\n")
	if code := r.run("edit"); code != 0 || !kept {
		t.Fatalf("code %d, changements gardés %v\n%s", code, kept, r.out)
	}
	if r.read() != menuFile || len(r.backups()) != 0 {
		t.Fatal("écrit sans accord")
	}
	r = menuRig(t, menuFile, autoApp)
	if code := r.run("--dry-run", "edit"); code != 0 || r.read() != menuFile {
		t.Fatalf("simulation : code %d", code)
	}
}

func TestEditMenuKeepsTheChangesWhileAPassIsRunning(t *testing.T) {
	msg := ""
	r := menuRig(t, menuFile, autoApp, func(m *menu) error { msg = m.msg; return errQuit })
	f, err := os.OpenFile(filepath.Join(r.stateDir, "lock"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	r.run("edit", "--yes")
	if !strings.Contains(msg, "Une vérification est en cours") || r.read() != menuFile {
		t.Fatalf("message %q", msg)
	}
}

func TestEditMenuRefusesWhenTheFileChangedMeanwhile(t *testing.T) {
	var r *rig
	r = menuRig(t, menuFile, func(m *menu) error { r.writeCfg("[edge]\n"); return autoApp(m) })
	if code := r.run("edit", "--yes"); code != 1 || r.read() != "[edge]\n" {
		t.Fatalf("code %d\n%s", code, r.read())
	}
	r.must("Le fichier de réglages a été modifié entre-temps")
}

func TestEditMenuPurgesTheStateOfAStackNoLongerFollowed(t *testing.T) {
	r := menuRig(t, menuFile, func(m *menu) error {
		for i, x := range m.rows() {
			if x.label == "app" {
				m.top().cur = i
			}
		}
		m.key("x")
		return nil
	})
	st := r.state()
	st.Holds = []string{"app", "edge"}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if code := r.run("edit", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s", code, r.out)
	}
	if h := r.state().Holds; !slices.Equal(h, []string{"edge"}) {
		t.Fatalf("pauses : %v", h)
	}
}

func TestEditMenuOpensOneStackAndHandsAnInvalidFileToTheEditor(t *testing.T) {
	title := ""
	r := menuRig(t, menuFile, func(m *menu) error { title = m.title(); return errQuit })
	r.run("edit", "edge")
	if title != "Réglages › edge" {
		t.Fatalf("écran %q", title)
	}
	if code := r.run("edit", "absente"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("absente n'est pas suivie")
	if code := r.run("edit", "other"); code != 1 { // détectée, pas suivie
		t.Fatalf("code %d", code)
	}
	r.must("other n'est pas suivie")
	if code := r.run("edit", "a", "b"); code != 2 {
		t.Fatalf("deux noms : code %d", code)
	}
	r.writeCfg("[app]\nmode = \"turbo\"\n")
	if code := r.run("edit"); code != 1 {
		t.Fatalf("code %d", code)
	}
	r.must("sudo dockbump edit --fichier")
	opened := false
	r.env.Edit = func(string) error { opened = true; return fmt.Errorf("fermé") }
	r.run("edit", "--fichier")
	if !opened {
		t.Fatal("--fichier n'ouvre pas l'éditeur")
	}
}

func TestTraefikInfosTellWhyPluginsCannotBeAuto(t *testing.T) {
	r := newRig(t, "[edge]\n")
	r.traefik["edge-traefik-id"] = stacks.TraefikInfo{ConfigFile: "/srv/traefik.yml"}
	var run dockerx.Runner = r.docker
	i := traefikInfos(r.env, run, r.world)
	if len(i) != 1 || !slices.Equal(i["edge"].services, []string{"traefik"}) || i["edge"].problem == "" {
		t.Fatalf("obtenu %+v", i)
	}
}

func TestListWithoutRightsSaysSudoNotToMoveTheState(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lit tout")
	}
	p := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(p, []byte("{}"), 0o000); err != nil {
		t.Fatal(err)
	}
	_, err := state.Load(p)
	if err == nil || !strings.Contains(err.Error(), "Relancez la commande avec sudo") || strings.Contains(err.Error(), "sudo mv") {
		t.Fatalf("obtenu %v", err)
	}
}

func TestMenuGithubIntervalShowsTheAdvice(t *testing.T) {
	m := testMenu(t, menuFile, "")
	m.github = "Conseillé : 2 h. Vos applications demandent 80 requêtes."
	openRow(t, m, "Réglages communs", "Réglages avancés")
	goTo(t, m, "Lecture de GitHub")
	mustHave(t, screenText(m), "Lecture de GitHub", "1 h", "Conseillé : 2 h. Vos applications demandent 80 requêtes.", "lecture_github dans le fichier de réglages")
	if n := strings.Count(strings.ToLower(screenText(m)), "intervalle entre deux lectures"); n != 1 {
		t.Errorf("explication écrite %d fois :\n%s", n, screenText(m))
	}
	press(m, keyRight)
	if got := applied(t, m, menuFile); !strings.Contains(got, "\nlecture_github = \"2h\"\n") || strings.Index(got, "lecture_github") > strings.Index(got, "[app]") {
		t.Fatalf("obtenu :\n%s", got)
	}
	goTo(t, m, "Gravité minimale")
	if strings.Contains(screenText(m), "Conseillé") {
		t.Error("le conseil ne concerne que son réglage")
	}
}

func TestGithubHintComesFromTheLastCheck(t *testing.T) {
	r := newRig(t, "lecture_github = \"3h\"\n[app]\n")
	p := toolPaths(r.env, globals{config: r.cfg})
	if got := githubHint(p); got != "" {
		t.Fatalf("rien n'a été compté : %q", got)
	}
	st, err := state.Load(p.State)
	if err != nil {
		t.Fatal(err)
	}
	st.Github = &state.GithubUse{Lists: 80}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if got := githubHint(p); !strings.HasPrefix(got, "Conseillé : 2 h. Vos applications demandent 80 requêtes") {
		t.Fatalf("%q", got)
	}
	_, deps := r.record()
	if code := r.run("check"); code != 0 || deps.Cfg.Settings.AdvisoryPoll != 3*3600 {
		t.Fatalf("code %d, intervalle %d : %s", code, deps.Cfg.Settings.AdvisoryPoll, r.errOut)
	}
}

// Échap revient en arrière : le changement reste, et tous les écrans disent qu'il n'est pas enregistré.
func TestMenuSaysEverywhereThatAChangeIsNotSaved(t *testing.T) {
	const line = "● 1 changement non enregistré. Pour enregistrer : touche s"
	file := strings.Replace(menuFile, `mode = "notify"`, `mode = "auto"`, 1)
	m := testMenu(t, file, "")
	if strings.Contains(screenText(m), "non enregistré") {
		t.Fatal("rien n'a changé")
	}
	openRow(t, m, "app")
	goTo(t, m, "Délai")
	press(m, keyRight)
	mustHave(t, screenText(m), line, "7 jours", "● avant : 3 jours")
	press(m, keyEsc)
	mustHave(t, screenText(m), line)
	for _, r := range m.rows() {
		if got := strings.HasPrefix(r.note, "●"); got != (r.label == "app") {
			t.Errorf("accueil, %s : %q", r.label, r.note)
		}
	}

	// dans un service, ou dans les réglages avancés : le chemin est marqué
	marks := func() (out []string) {
		for _, r := range m.rows() {
			if strings.HasPrefix(r.note, "●") {
				out = append(out, r.label)
			}
		}
		return out
	}
	m = testMenu(t, menuFile, "")
	openRow(t, m, "app", "Services", "[x] web", "Réglages avancés")
	goTo(t, m, "Gravité minimale")
	press(m, keyRight)
	for i, want := range []string{"Gravité minimale", "Réglages avancés", "[x] web", "Services", "app"} {
		if got := marks(); len(got) != 1 || !strings.HasPrefix(got[0], want) {
			t.Errorf("écran %d : %q marqué, attendu %q", i, got, want)
		}
		mustHave(t, screenText(m), line)
		press(m, keyEsc)
	}
	m = testMenu(t, menuFile, "")
	openRow(t, m, "app", "Services")
	goTo(t, m, "[x] web")
	press(m, " ")
	if got := marks(); len(got) != 1 || got[0] != "[ ] web" {
		t.Errorf("service écarté : %q", got)
	}
}

// Le délai et les heures ne servent qu'à l'installation automatique : ils n'apparaissent qu'avec elle.
func TestMenuShowsTheDelayOnlyWhereItCounts(t *testing.T) {
	labels := func(m *menu) string {
		var out []string
		for _, r := range m.rows() {
			if r.set != nil {
				out = append(out, r.label)
			}
		}
		return strings.Join(out, ", ")
	}
	const file = "delai = \"3d\"\n\n[app]\ndelai = \"7d\"\n\n[edge]\n"
	m := testMenu(t, file, "")
	mustNot := func(where string, words ...string) {
		t.Helper()
		for _, w := range words {
			if strings.Contains(screenText(m), w) {
				t.Errorf("%s : « %s » affiché :\n%s", where, w, screenText(m))
			}
		}
	}
	mustNot("accueil, tout en « Prévenir »", "3 jours", "7 jours", "à toute heure")
	mustHave(t, screenText(m), "apparaissent dès qu'une application s'installe automatiquement")
	openRow(t, m, "Réglages communs")
	if got := labels(m); got != "Mises à jour de dockbump, Conserver l'ancienne image" {
		t.Errorf("réglages communs : %s", got)
	}
	press(m, keyEsc)
	openRow(t, m, "app")
	if got := labels(m); got != "Mode, Conserver l'ancienne image" {
		t.Errorf("app : %s", got)
	}
	openRow(t, m, "Réglages avancés")
	if got := labels(m); strings.Contains(got, "Correctifs") || strings.Contains(got, "Délai de sécurité") || !strings.Contains(got, "Gravité minimale") {
		t.Errorf("app, avancés : %s", got)
	}

	// en automatique, ils apparaissent aussitôt, avec ce que dit le fichier
	press(m, keyEsc)
	goTo(t, m, "Mode")
	press(m, keyRight)
	if got := labels(m); got != "Mode, Délai, Heures d'installation, Conserver l'ancienne image" {
		t.Errorf("app en auto : %s", got)
	}
	mustHave(t, screenText(m), "7 jours")
	for _, l := range m.lines(palette{tty: true, flat: true, width: 110}, 110) {
		if strings.Contains(l, "Installer automatiquement ›") && !strings.Contains(l, "avant : Prévenir") {
			t.Errorf("l'ancienne valeur doit tenir sur la ligne : %q", l)
		}
	}
	press(m, keyEsc)
	mustHave(t, screenText(m), "Délai 3 jours · à toute heure", "7 jours")

	// un seul service en automatique suffit pour l'application, pas pour ses voisins
	m = testMenu(t, file+"\n[app.web]\nmode = \"auto\"\n", "")
	openRow(t, m, "app")
	mustHave(t, labels(m), "Délai")
	openRow(t, m, "Services", "[x] web")
	mustHave(t, labels(m), "Délai")
	press(m, keyEsc)
	openRow(t, m, "[x] cron")
	mustNot("service voisin", "Heures d'installation")
	press(m, keyEsc)
	goTo(t, m, "[x] web")
	press(m, " ", keyEsc)
	mustNot("ce service n'est plus suivi", "Heures d'installation")

	// Traefik : les heures valent aussi pour ses plugins ; les correctifs, même pour prévenir. Le curseur reste sur sa ligne.
	m = testMenu(t, file, "")
	openRow(t, m, "edge")
	goTo(t, m, "Plugins")
	press(m, keyRight)
	if got := labels(m); got != "Mode, Heures d'installation, Plugins Traefik, Conserver l'ancienne image" {
		t.Errorf("plugins en auto : %s", got)
	}
	if r := m.rows()[m.top().cur]; r.label != "Plugins Traefik" {
		t.Errorf("curseur sur %q", r.label)
	}
	openRow(t, m, "Réglages avancés")
	mustHave(t, labels(m), "Correctifs de sécurité, Délai de sécurité")

	// un changement pas encore enregistré reste visible, même devenu sans effet
	m = testMenu(t, strings.Replace(file, "[app]\n", "[app]\nmode = \"auto\"\n", 1), "")
	openRow(t, m, "app")
	goTo(t, m, "Délai")
	press(m, keyRight)
	goTo(t, m, "Mode")
	press(m, keyLeft)
	mustHave(t, labels(m), "Délai")
	mustNot("heures, inchangées", "Heures d'installation")

	// dockbump qui se met à jour seul suit le délai commun
	m = testMenu(t, "maj_dockbump = \"auto\"\n"+file, "")
	openRow(t, m, "Réglages communs")
	mustHave(t, labels(m), "Délai, Heures d'installation")
}
