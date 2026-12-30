package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/stacks"
)

// Ce que init dit avant l'accord : rien ne doit se découvrir après l'installation.

// flat : un écran en une seule ligne, sans couleurs ni repli.
func flat(lines ...string) string {
	return strings.Join(strings.Fields(ansi.ReplaceAllString(strings.Join(lines, "\n"), "")), " ")
}

// recap joue init au terminal et rend le dernier récapitulatif montré, puis toute la sortie.
func (r *rig) recap(turns ...turn) (recap, output string) {
	r.t.Helper()
	screen := r.plays(turns...)
	choose := r.env.Choose
	r.env.Choose = func(p palette, c *choice) error {
		if c.title == qRecap {
			recap = flat(c.body...)
		}
		return choose(p, c)
	}
	if code := r.run("init"); code != 0 {
		r.t.Fatalf("code %d\n%s", code, screen())
	}
	return recap, flat(strings.NewReplacer("│", " ").Replace(screen()))
}

func (r *rig) watchtower() {
	r.docker.reply["docker ps -q --no-trunc"] = dockerx.Result{Out: "a1\n"}
	r.docker.reply["docker inspect --format {{.Name}} {{.Config.Image}} a1"] = dockerx.Result{Out: "/tower ghcr.io/nicholas-fedor/watchtower:latest\n"}
}

func nothing(*pickList) {}

func TestInitSaysBeforeTheAgreementThatNobodyIsTold(t *testing.T) {
	url, _ := hookServer(t)
	for name, c := range map[string]struct {
		tell    int
		address []string // demandée seulement pour un message
		says    string
		warned  bool
	}{
		"plus tard":              {byNothing, nil, "Notifications à configurer plus tard Page web non activée", true},
		"message sans adresse":   {byMessage, []string{""}, "Notifications à configurer plus tard Page web non activée", true},
		"message":                {byMessage, []string{url}, "Notifications webhook Page web non activée", false},
		"page web":               {byPage, nil, "Notifications non activées Page web activée", false},
		"les deux":               {byBoth, []string{url}, "Notifications webhook Page web activée", false},
		"les deux, sans adresse": {byBoth, []string{""}, "Notifications à configurer plus tard Page web activée", false},
	} {
		r := newInitRig(t)
		turns := []turn{{qApps, nothing}, {qMode, 0}, {qTell, c.tell}}
		for _, a := range c.address {
			turns = append(turns, turn{qAlert, a})
		}
		recap, _ := r.recap(append(turns, turn{qRecap, 0})...)
		if strings.Contains(recap, "⚠ "+notTold+" Échap permet d'y revenir.") != c.warned || strings.Contains(recap, "annoncées,") == c.warned || !strings.Contains(recap, c.says) {
			t.Errorf("%s : %s", name, recap)
		}
	}
	r := newInitRig(t) // demandé : observer sans rien dire
	r.env.Stdin = lines("", "", "", "")
	r.run("init", "--passage", "check")
	r.mustNot("Sans notifications")
	r.mustNot("annoncées,")
}

func TestInitSpeaksOfWatchtowerOnlyWhenItWouldInterfere(t *testing.T) {
	r := newInitRig(t)
	r.watchtower()
	recap, output := r.recap(turn{qApps, nothing}, turn{qMode, 1}, turn{qDelay, 1}, turn{qHours, 0}, turn{qTell, byPage}, turn{qRecap, 0})
	mustHave(t, recap, "⚠ Watchtower est actif sur ce serveur")
	mustHave(t, output, "sudo docker update --restart=no tower sudo docker stop tower")
	r = newInitRig(t) // rien d'automatique : l'arrêter retirerait des mises à jour sans rien apporter
	r.watchtower()
	recap, output = r.recap(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byPage}, turn{qRecap, 0})
	if strings.Contains(recap+output, "Watchtower") {
		t.Errorf("%s\n%s", recap, output)
	}
}

func TestInitNeverPresentsAFailedTestAsDone(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer refusing.Close()
	url, _ := hookServer(t)
	r := newInitRig(t)
	recap, output := r.recap(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byMessage}, turn{qAlert, refusing.URL + "/SECRET-TOKEN"}, turn{qAlert, ""}, turn{qRecap, 0})
	mustHave(t, recap, "Notifications webhook, message de test non envoyé")
	mustHave(t, output, "⚠ Notifications adresse conservée, message de test non envoyé", "⚠ Adresse des notifications enregistrée, message de test non envoyé",
		"⚠ Le message de test n'a pas pu être envoyé", "sudo dockbump notify-test")
	for _, no := range []string{"✓ Notifications", "Notifications configurées", "SECRET"} {
		if strings.Contains(recap+output, no) {
			t.Errorf("%q dans :\n%s\n%s", no, recap, output)
		}
	}
	r = newInitRig(t) // la bonne adresse, ensuite : plus de doute
	recap, output = r.recap(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byMessage}, turn{qAlert, refusing.URL}, turn{qAlert, url}, turn{qRecap, 0})
	if mustHave(t, output, "✓ Notifications configurées"); strings.Contains(recap+output, "non envoyé") || strings.Contains(output, "notify-test") {
		t.Errorf("%s\n%s", recap, output)
	}
	var in *secretInput // la raison est dite une seule fois, en clair
	r = newInitRig(t)
	r.plays(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byMessage}, turn{qAlert, refusing.URL}, turn{qAlert, ""}, turn{qRecap, 0})
	secret := r.env.AskSecret
	r.env.AskSecret = func(p palette, x *secretInput) error {
		if in = x; x.warn != "" && x.warn != "Le message de test n'a pas pu être envoyé : refusé par le serveur (HTTP 404)." {
			t.Errorf("raison : %q", x.warn)
		}
		return secret(p, x)
	}
	if r.run("init"); in == nil || in.warn == "" {
		t.Error("la raison doit être dite")
	}
}

// Tout décocher ne fait pas quitter init : Entrée dit ce qui manque.
func TestInitListNeedsAnApplication(t *testing.T) {
	l := newPickList(pickCands(), defaultDelay)
	l.simple = true
	screen := func() string { return strings.Join(l.lines(palette{}, 80), "\n") }
	mustHave(t, screen(), "a tout décocher")
	if keys(l, "a"); l.key("\r") != keyContinue {
		t.Fatal("rien n'est coché : Entrée ne valide pas, et ne quitte pas")
	}
	mustHave(t, screen(), "⚠ Cochez au moins une application. Pour quitter : q.", "a tout cocher")
	if keys(l, " "); strings.Contains(screen(), "Cochez au moins") || !strings.Contains(screen(), "a tout cocher") {
		t.Fatalf("une application est cochée :\n%s", screen())
	}
	if l.key("\r") != keyDone {
		t.Fatal("une application suffit")
	}
	l = newPickList(groupedCands(), defaultDelay) // tous ses services laissés de côté : la même chose
	l.simple = true
	keys(l, "a", "\x1b[B", " ")
	l.rows[1].subs[0].follow, l.rows[1].subs[1].follow = false, false
	if l.key("\r") != keyContinue {
		t.Fatal("aucun service suivi")
	}
}

func TestInitRecapNamesEachApplicationOnce(t *testing.T) {
	r := privateRig(t)
	web, db := stackSvc("notes", "web", "ghcr.io/acme/notes:1"), stackSvc("notes", "db", "postgres:17")
	db.Database = true
	r.world = append(r.world, &stacks.Stack{Name: "notes", Services: []*stacks.Service{db, web}})
	recap, _ := r.recap(turn{qApps, nothing}, turn{qMode, 2},
		turn{qEach, func(l *pickList) { keys(l, "\x1b[B", " ", "\x1b[B", " "); wait(t, l, "7d"); keys(l, "\x1b[B", " ") }}, // edge, other (7 jours) et notes en auto
		turn{qHours, 1}, turn{qTell, byPage}, turn{qConnect, 2}, turn{qRecap, 0})
	for name, n := range map[string]int{"edge": 1, "other": 1, "notes": 2, "app": 2} { // la base de notes ; l'image de app
		if got := strings.Count(" "+strings.NewReplacer(",", " ", "/", " ", "'", " ").Replace(recap)+" ", " "+name+" "); got != n {
			t.Errorf("%s : %d fois, attendu %d\n%s", name, got, n, recap)
		}
	}
	// dans l'ordre des questions, chacune à côté de son délai
	mustHave(t, recap, "Prévenir app Installer après 3 jours : edge, notes après 7 jours : other Bases de données annoncées, jamais installées automatiquement : notes/db "+
		"Sécurité faille grave ou critique corrigée après 6 heures Plage horaire entre 02:00 et 05:00, sauf faille critique "+
		"Vérification toutes les heures Notifications non activées Page web activée "+
		"Connexion ghcr.io, à configurer plus tard. D'ici là, l'image d'app n'est pas vérifiée.")
}

// Toutes au même délai : une phrase suffit, avec le délai choisi pour elles.
func TestInitRecapSaysTheDelayThatApplies(t *testing.T) {
	r := newInitRig(t)
	recap, _ := r.recap(turn{qApps, nothing}, turn{qMode, 2}, turn{qEach, func(l *pickList) {
		for range l.rows {
			keys(l, " ")
			wait(t, l, "7d")
			keys(l, "\x1b[B")
		}
	}}, turn{qHours, 0}, turn{qTell, byPage}, turn{qRecap, 0})
	mustHave(t, recap, "Applications app, edge, other Nouvelles versions installées automatiquement après 7 jours Sécurité ")
}

// Le total suit les réponses : chaque question a son numéro, et la dernière porte le total.
func TestInitCountsEveryQuestion(t *testing.T) {
	r := privateRig(t)
	r.recap(turn{qApps, nothing}, turn{qMode, 1}, turn{qDelay, goBack{}}, turn{qMode, 2}, turn{qEach, func(l *pickList) { keys(l, " ") }}, turn{qHours, 0},
		turn{qTell, byMessage}, turn{qAlert, goBack{}}, turn{qTell, byNothing}, turn{qConnect, goBack{}}, turn{qTell, goBack{}}, turn{qHours, goBack{}}, turn{qEach, goBack{}},
		turn{qMode, 0}, turn{qTell, byBoth}, turn{qAlert, ""}, turn{qConnect, 0}, turn{qRecap, 0})
	want := []string{qApps + " 1 sur 5", qMode + " 2 sur 5", qDelay + " 3 sur 7", qMode + " 2 sur 7", qEach + " 3 sur 6", qHours + " 4 sur 7",
		qTell + " 5 sur 7", qAlert + " 6 sur 7", qTell + " 5 sur 7", qConnect + " 6 sur 6", qTell + " 5 sur 6", qHours + " 4 sur 6", qEach + " 3 sur 6",
		qMode + " 2 sur 6", qTell + " 3 sur 4", qAlert + " 4 sur 5", qConnect + " 5 sur 5", qRecap + " 0 sur 0"}
	if !slices.Equal(r.steps, want) {
		t.Errorf("numéros :\n%s\nattendu :\n%s", strings.Join(r.steps, "\n"), strings.Join(want, "\n"))
	}
}

// La raison d'un refus se lit en entier, à toutes les largeurs.
func TestInitShowsWhyAnApplicationCannotBeFollowed(t *testing.T) {
	missing := func(svc *stacks.Service, file string) *stacks.Service {
		svc.Problem = "docker compose config a échoué : open " + file + ": no such file or directory"
		return svc
	}
	world := func() []*candidate {
		return describeCandidates([]*stacks.Stack{
			{Name: "blog", Services: []*stacks.Service{stackSvc("blog", "web", "nginx:1"), missing(stackSvc("blog", "job", "nginx:1"), "/srv/blog/compose.jobs.yml")}},
			{Name: "magasin", Services: []*stacks.Service{missing(stackSvc("magasin", "db", "postgres:17"), "/srv/magasin/deploy/compose.base.yml"),
				missing(stackSvc("magasin", "http", "nginx:1"), "/srv/magasin/deploy/compose.base.yml")}}})
	}
	for _, w := range []int{60, 80, 120} {
		for name, screen := range map[string][]string{
			"simple": func() []string {
				l := newPickList(world(), defaultDelay)
				l.simple = true
				return l.lines(ttyPalette(w), w)
			}(), "tableau": table(ttyPalette(w).screen(w, wideFrame), world()),
		} {
			for _, l := range screen {
				if visible(l) >= w {
					t.Errorf("%s, %d colonnes : ligne trop longue : %q", name, w, l)
				}
			}
			got := flat(strings.ReplaceAll(strings.Join(screen, "\n"), "│", " "))
			lost := "✗ db, http : compose.base.yml introuvable dans /srv/magasin/deploy"
			if name == "simple" { // ce qui ne peut pas être suivi du tout est à part, par raison
				lost = "✗ Fichier introuvable magasin /srv/magasin/deploy/"
			}
			mustHave(t, got, lost, "compose.base.yml", "✗ job : compose.jobs.yml introuvable dans /srv/blog")
		}
	}
	l := newPickList(world(), defaultDelay) // terminal bas : la liste défile toujours sans dépasser
	if l.simple, l.height = true, 14; len(l.lines(ttyPalette(80), 80)) >= l.height {
		t.Errorf("%d lignes sur %d", len(l.lines(ttyPalette(80), 80)), l.height)
	}
}

// Chaque application n'est nommée qu'une fois, avec les autres de même raison ; de quoi corriger le reste vient après.
func TestUnfollowableByReason(t *testing.T) {
	const local, base = "image construite sur ce serveur : aucune nouvelle version à rechercher", "base de données sans version précise : avec le tag « 17 »"
	open := func(file string) string {
		return "docker compose config a échoué : open " + file + ": no such file or directory"
	}
	app := func(name string, excluded []string, problems ...string) *stacks.Stack {
		st := &stacks.Stack{Name: name}
		for _, e := range excluded {
			st.Services = append(st.Services, &stacks.Service{Name: "s", Excluded: e})
		}
		for _, pb := range problems {
			st.Services = append(st.Services, &stacks.Service{Name: "s", Problem: pb})
		}
		return st
	}
	cands := describeCandidates([]*stacks.Stack{
		app("agenda", []string{local}), app("base", []string{base}), app("cave", []string{local}, open("/srv/cave/deploy/compose.base.yml"), open("/srv/cave/deploy/compose.base.yml"), open("/srv/cave/compose.yml")),
		app("dessin", []string{base, local}), app("essai", nil), app("forum", nil, "fichier compose illisible", open("/srv/forum/compose.yml")),
		app("veille", []string{"Watchtower : cet outil met déjà à jour des conteneurs"})})
	got := strings.Join(palette{flat: true}.unfollowable(cands, 0), "\n")
	want := `     Image locale                agenda, dessin
     Base sans version précise   base
     Aucun service en marche     essai
     Outil de mise à jour        veille
   ✗ Fichier introuvable         cave
                                   /srv/cave/deploy/compose.base.yml
                                   /srv/cave/compose.yml
                                 forum
                                   /srv/forum/compose.yml
   ✗ En erreur                   forum
                                   fichier compose illisible`
	if got != want {
		t.Errorf("obtenu :\n%s\nattendu :\n%s", got, want)
	}
	if alone := strings.Join(palette{flat: true}.unfollowable(cands[:1], 0), "\n"); alone != "     Image locale   agenda" { // la colonne suit les raisons présentes
		t.Errorf("une seule raison : %q", alone)
	}
	// étroit : les noms se replient sous eux-mêmes, un chemin se coupe après une barre
	narrow := strings.Join(palette{flat: true}.unfollowable(cands[2:4], 46), "\n")
	mustHave(t, narrow, "\n                             /srv/cave/deploy/\n                             compose.base.yml\n")
	if strings.Count(got, "cave\n") != 1 {
		t.Error("une seule fois")
	}
}

func TestWrapPath(t *testing.T) {
	for in, want := range map[string]string{"/srv/cave/deploy/compose.yml": "/srv/cave/|deploy/|compose.yml", "/a/b": "/a/b", "un nom, un autre": "un nom, un|autre",
		"/srv/unnomtreslongsansbarre": "/srv/|unnomtreslongsansbarre", "/unnomtreslongsansbarre": "/unnomtreslongsansbarre", "/été/été/été/été": "/été/été/|été/été"} {
		if got := strings.Join(wrapPath(in, 12), "|"); got != want {
			t.Errorf("%q : %q, attendu %q", in, got, want)
		}
	}
	if got := wrapPath("/srv/cave/deploy/compose.yml", 0); len(got) != 1 {
		t.Errorf("sans limite : %q", got)
	}
}

// Rien à suivre : init dit pourquoi, au lieu d'une liste vide qui se ferme.
func TestInitExplainsWhyNothingCanBeFollowed(t *testing.T) {
	r := newInitRig(t)
	local, broken := stackSvc("maison", "web", "maison:dev"), stackSvc("blog", "web", "nginx:1")
	local.Excluded, broken.Problem = "image construite sur ce serveur : aucune nouvelle version à rechercher", "open /srv/blog/compose.yml: no such file or directory"
	r.world = []*stacks.Stack{{Name: "blog", Services: []*stacks.Service{broken}}, {Name: "maison", Services: []*stacks.Service{local}}}
	screen := r.plays()
	if code := r.run("init"); code != 1 || len(r.docker.mutated) != 0 {
		t.Fatalf("code %d, %v", code, r.docker.mutated)
	}
	mustHave(t, screen(), "    Image locale          maison ", "  ✗ Fichier introuvable   blog ", " /srv/blog/compose.yml ", "Aucune de ces applications ne peut être suivie. Rien n'a été installé.",
		"Corrigez les points marqués ✗, puis relancez la commande.")
	if strings.Contains(screen(), "Installation annulée") {
		t.Fatal(screen())
	}
}

const systemdUp = "systemctl show --property=Version"

func TestInitNeedsSystemdBeforeInstalling(t *testing.T) {
	r := newBareRig(t)
	r.docker.reply[systemdUp] = dockerx.Result{RC: 1, Err: "System has not been booted with systemd as init system (PID 1). Can't operate."}
	if code := r.run("init", "--yes"); code != 1 || len(r.docker.mutated) != 0 || len(r.detected) != 0 {
		t.Fatalf("code %d, %v\n%s", code, r.docker.mutated, r.out)
	}
	r.must("✗ systemd : absent ou arrêté (System has not been booted")
	r.must("relancer avec --no-install")
	if _, there := exists(r.env.InstallBin); there {
		t.Fatal("rien ne doit être copié")
	}
	r.fresh()
	if code := r.run("init", "--yes", "--no-install"); code != 0 || !strings.Contains(r.read(), "[app]") {
		t.Fatalf("--no-install : code %d\n%s", code, r.out)
	}
	r.mustNot("systemd : absent")
}

// Sans réseau, l'attente est dite, et ne se paie qu'une fois : les deux adresses sont essayées ensemble, avant la première question seulement.
func TestInitWaitsForTheNetworkOnce(t *testing.T) {
	r := newInitRig(t)
	var started, slow atomic.Int32
	shown := false
	r.env.Dial = func(string) error {
		n := started.Add(1)
		for limit := time.Now().Add(5 * time.Second); started.Load() < 2; time.Sleep(time.Millisecond) {
			if time.Now().After(limit) {
				slow.Add(1)
				return os.ErrDeadlineExceeded
			}
		}
		if b, _ := os.ReadFile(r.env.Stdout.(*os.File).Name()); n == 1 {
			shown = strings.Contains(string(b), "Contrôle du serveur…")
		}
		return os.ErrDeadlineExceeded
	}
	screen := r.plays(turn{qApps, nothing}, turn{qMode, 0}, turn{qTell, byNothing}, turn{qRecap, 0})
	if code := r.run("init"); code != 0 {
		t.Fatalf("code %d\n%s", code, screen())
	}
	if slow.Load() != 0 || started.Load() != 2 || !shown {
		t.Fatalf("essais l'un après l'autre : %d, essais : %d, attente dite : %v", slow.Load(), started.Load(), shown)
	}
	if got := screen(); strings.Contains(got, "Contrôle du serveur…") || strings.Contains(got, "Détection des applications…") {
		t.Fatalf("l'attente reste affichée :\n%s", got)
	}
}

// login, quand le registre n'a pas répondu : il ne prétend pas lire des images qu'il n'a pas pu essayer.
func TestLoginDoesNotClaimWhatItCouldNotCheck(t *testing.T) {
	r := newRig(t, "[app]\n")
	r.silent = map[string]bool{appImage: true}
	r.env.IsTerminal = nil
	r.plays(turn{qConnect, 1})
	text := ""
	choose := r.env.Choose
	r.env.Choose = func(p palette, c *choice) error { text = flat(c.text...); return choose(p, c) }
	if r.run("login", "ghcr.io"); text != "ghcr.io n'a pas répondu : l'accès à ses images n'a pas pu être vérifié." {
		t.Fatalf("texte : %q", text)
	}
	// sans compte enregistré, la question « Quel compte » n'a pas lieu d'être
	if q := (&loginNeed{host: "ghcr.io", apps: []string{"blog"}, images: []string{"x"}}).question(false); len(q) != 1 || q[0] != "L'image de blog est privée, ou introuvable sur ghcr.io." {
		t.Fatalf("question : %q", q)
	}
}
