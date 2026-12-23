package updater

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// Installation automatique d'un plugin Traefik (spec plugins auto, étape 3). Monde de pluginauto_test.go : bouncer
// v1.8.1 → v1.8.5, tous les contrôles passent ; le dossier de la configuration est monté dans le conteneur.

const (
	apiRoutersOK     = `[{"name":"web@file","status":"enabled"},{"name":"old@docker","status":"disabled","error":["service introuvable"]}]`
	apiMiddlewaresOK = `[{"name":"bouncer@file","status":"enabled","plugin":{"bouncer":{"crowdsecLapiKey":"SECRET"}}},{"name":"headers@file","status":"enabled"}]`
	// Plugin cassé : son middleware et le routeur qui l'utilise sont désactivés (le texte d'erreur cite la configuration).
	apiRoutersBroken     = `[{"name":"web@file","status":"disabled","error":["middleware bouncer@file: SECRET"]},{"name":"old@docker","status":"disabled","error":["service introuvable"]}]`
	apiMiddlewaresBroken = `[{"name":"bouncer@file","status":"disabled","error":["plugin bouncer: key SECRET refused"],"plugin":{"bouncer":{"crowdsecLapiKey":"SECRET"}}},{"name":"headers@file","status":"enabled"}]`
)

func newInstall(t *testing.T) *plugWorld {
	t.Helper()
	w := newPlug(t)
	w.traefikC().Mounts = []fakeworld.Mount{{Type: "bind", Source: filepath.Dir(w.cfg), Destination: "/etc/traefik"}}
	w.world.TraefikAPI = map[string]string{"http/routers": apiRoutersOK, "http/middlewares": apiMiddlewaresOK}
	return w
}

func (w *plugWorld) traefikC() *fakeworld.Container {
	return w.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}]
}

// run : un passage run, plugins dans le mode donné (kw complète le service).
func (w *plugWorld) run(mode string, kw ...M) *Updater {
	w.t.Helper()
	m := M{"traefik_config": w.cfg, "plugins": mode, "advisories": []string{"example/traefik"}}
	for _, k := range kw {
		for key, v := range k {
			m[key] = v
		}
	}
	u := w.make([]M{svc(m)})
	w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
	w.cycle(u, true)
	return u
}

func (w *plugWorld) file() string {
	w.t.Helper()
	b, err := os.ReadFile(w.cfg)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(b)
}

// declared : version du plugin écrite dans la configuration.
func (w *plugWorld) declared(name string) string {
	w.t.Helper()
	ps, err := traefik.ReadPlugins(w.cfg)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, p := range ps {
		if p.Name == name {
			return p.Version
		}
	}
	return ""
}

// breaksWith : après chaque redémarrage, l'API répond « cassé » si bouncer est déclaré dans l'une de ces versions.
func (w *plugWorld) breaksWith(versions ...string) {
	w.world.OnRestart = func(string) {
		routers, middlewares := apiRoutersOK, apiMiddlewaresOK
		for _, v := range versions {
			if w.declared("bouncer") == v {
				routers, middlewares = apiRoutersBroken, apiMiddlewaresBroken
			}
		}
		w.world.TraefikAPI = map[string]string{"http/routers": routers, "http/middlewares": middlewares}
	}
}

func (w *plugWorld) events() []state.PluginEvent {
	w.t.Helper()
	s, err := state.Load(w.statePath)
	if err != nil {
		w.t.Fatal(err)
	}
	return s.PluginJournal
}

func TestPluginInstall_InstallsVerifiesAndJournals(t *testing.T) {
	w := newInstall(t)
	w.breaksWith() // l'API répond comme avant après le redémarrage
	u := w.run("auto")
	w.eq(w.file(), strings.Replace(plugYAML, "version: v1.8.1 # commentaire gardé", "version: v1.8.5 # commentaire gardé", 1),
		"seule la version change, commentaire gardé")
	info := u.plugins["traefik"][0]
	w.eq([]string{info.Name, info.Version, info.Latest}, []string{"bouncer", "v1.8.5", ""}, "la page montre la version installée")
	w.eq(info.UpToDate, true)
	w.eq(w.world.Restarts, []string{"traefik"})
	w.eq(len(w.world.Ups), 0, "Traefik est redémarré, jamais recréé")
	var restarts []string
	for _, c := range w.cmds("docker", "compose") {
		if slices.Contains(c, "restart") {
			restarts = append(restarts, strings.Join(c, " "))
		}
	}
	w.eq(restarts, []string{"docker compose --project-directory /stack/traefik restart traefik"})
	w.ok(slices.Contains(w.sleeps, 7*time.Second), "délai de stabilisation avant la vérification")
	evs := w.events()
	if len(evs) != 1 {
		t.Fatalf("journal : %+v", evs)
	}
	ev := evs[0]
	w.eq([]string{ev.Type, ev.Name, ev.Plugin, ev.From, ev.To, ev.Repo}, []string{state.JournalDone, "traefik", "bouncer", "v1.8.1", "v1.8.5", plugRepo})
	w.in(filepath.Join(filepath.Dir(w.statePath), "plugins")+"/traefik-", ev.Backup)
	backup, err := os.ReadFile(ev.Backup)
	if err != nil || string(backup) != plugYAML || ev.Hash != hashOf([]byte(plugYAML)) {
		t.Fatalf("copie %q (%v), empreinte %s", backup, err, ev.Hash)
	}
	w.in("1 routeur(s) et 2 middleware(s) actifs comme avant, dont 1 du plugin", ev.Text)
	c := w.posted()
	w.in("traefik : plugin bouncer v1.8.1 → v1.8.5", c)
	w.in("Plugins en auto : installé si les contrôles passent", c, "le texte « en retard » ne dit plus « à la main »")
	w.notIn("SECRET", w.logtext()+c, "ni la configuration des middlewares ni les erreurs de Traefik")
	// passage suivant : à jour, rien de plus
	n := len(w.posts)
	w.clock.t += 3600
	w.run("auto")
	w.eq(w.world.Restarts, []string{"traefik"})
	w.eq(len(w.posts), n)
}

func TestPluginInstall_ABrokenTraefikIsRolledBackAndTheVersionNeverRetried(t *testing.T) {
	w := newInstall(t)
	w.breaksWith("v1.8.5")
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto", "advisories": []string{"example/traefik"}})})
	w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
	w.eq(w.cycle(u, true), 1, "un échec donne le code de sortie 1, comme une image")
	w.eq(w.file(), plugYAML, "configuration d'avant remise, octet pour octet")
	w.eq(w.world.Restarts, []string{"traefik", "traefik"}, "redémarré avec la nouvelle version, puis avec l'ancienne")
	w.eq(w.world.TraefikAPI["http/routers"], apiRoutersOK, "Traefik revenu comme avant")
	evs := w.events()
	if len(evs) != 1 || evs[0].Type != state.JournalFailed || !evs[0].Restored {
		t.Fatalf("journal : %+v", evs)
	}
	w.in("routeur web@file désactivé (actif avant)", evs[0].Text)
	c := w.posted()
	for _, want := range []string{"Plugin Traefik : bouncer (traefik)", "routeur web@\u200bfile désactivé (actif avant)",
		"Retour fait : version v1.8.1 remise", "Version v1.8.5 jamais réessayée automatiquement"} {
		w.in(want, c)
	}
	w.notIn("URGENT", c)
	w.notIn("SECRET", w.logtext()+c)
	// jamais réessayée, même des jours plus tard
	w.clock.days(2)
	u = w.run("auto")
	w.eq(len(w.world.Restarts), 2)
	if c := u.plugins["traefik"][0].Check; c == nil || c.State != CheckBlocked || !strings.Contains(c.Why, "installation automatique de v1.8.5 en échec le 2026-12-11 : jamais réessayée") {
		t.Fatalf("contrôle : %+v", c)
	}
	// le propriétaire l'installe à la main : l'échec est oublié
	if err := os.WriteFile(w.cfg, []byte(strings.Replace(plugYAML, "v1.8.1 #", "v1.8.5 #", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	w.clock.t += 3600
	w.run("auto")
	s, _ := state.Load(w.statePath)
	w.eq(len(s.PluginFailed), 0, "version atteinte : plus rien à retenir")
}

func TestPluginInstall_AFailedRollbackAsksForManualCommands(t *testing.T) {
	w := newInstall(t)
	w.breaksWith("v1.8.5", "v1.8.1") // cassé dans les deux versions
	w.run("auto")
	w.eq(w.file(), plugYAML, "la copie est remise même si Traefik ne revient pas")
	evs := w.events()
	if len(evs) != 1 || evs[0].Type != state.JournalFailed || evs[0].Restored {
		t.Fatalf("journal : %+v", evs)
	}
	c := w.posted()
	for _, want := range []string{"URGENT — Plugin Traefik : bouncer", "Retour impossible : configuration d'avant remise, mais Traefik ne revient pas comme avant",
		"`sudo cp " + evs[0].Backup + " " + w.cfg + "`", "`sudo docker compose --project-directory /stack/traefik restart traefik`"} {
		w.in(want, c)
	}
	s, _ := state.Load(w.statePath)
	w.eq(s.PluginFailedAt("traefik", "bouncer", "v1.8.5") != 0, true)
}

func TestPluginInstall_ARestartThatFailsIsAFailure(t *testing.T) {
	w := newInstall(t)
	w.world.FailRestart = map[string]bool{"traefik": true}
	w.run("auto")
	w.eq(w.file(), plugYAML)
	c := w.posted()
	w.in("docker compose restart a échoué", c)
	w.in("URGENT", c, "le redémarrage du retour échoue aussi")
}

func TestPluginInstall_WaitsForTraefikToComeBack(t *testing.T) {
	w := newInstall(t)
	w.world.OnRestart = func(string) {
		w.world.TraefikAPISeq = map[string][]string{"http/routers": {"", apiRoutersOK}} // API pas encore là au premier essai
	}
	w.run("auto")
	w.eq(w.declared("bouncer"), "v1.8.5")
	w.in("prêt après 1 essai(s) supplémentaire(s)", w.events()[0].Text)
	w.ok(slices.Contains(w.sleeps, 5*time.Second), "un essai toutes les 5 s")
}

func TestPluginInstall_WaitsForTheContainerToRunAgain(t *testing.T) {
	w := newInstall(t)
	w.world.OnRestart = func(string) { w.traefikC().Seq = []string{"restarting/", "running/"} }
	w.run("auto")
	w.eq(w.declared("bouncer"), "v1.8.5")
	w.in("prêt après 1 essai(s) supplémentaire(s)", w.events()[0].Text)
}

func TestPluginInstall_RefusedForAFormItCannotEdit(t *testing.T) {
	w := newInstall(t)
	flow := "experimental:\n  plugins:\n    bouncer: { moduleName: github.com/example/bouncer, version: v1.8.1 }\n    geo:\n      moduleName: github.com/example/geo\n      version: v1.2.1\n"
	w.cfg = w.traefikConfig("traefik.yml", flow)
	w.run("auto")
	w.eq(w.file(), flow)
	w.eq(len(w.world.Restarts), 0)
	w.in("modification de "+w.cfg+" impossible : plugin \"bouncer\" : version écrite en ligne", w.posted())
}

func TestPluginInstall_NothingHappensInCheckNotifyOrDryRun(t *testing.T) {
	for _, tc := range []struct {
		why   string
		mode  string
		apply bool
		dry   bool
	}{
		{"check", "auto", false, false},
		{"notify", "notify", true, false},
		{"manual", "manual", true, false},
		{"simulation", "auto", true, true},
	} {
		t.Run(tc.why, func(t *testing.T) {
			w := newInstall(t)
			u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": tc.mode, "advisories": []string{"example/traefik"}})}, mk{Dry: tc.dry})
			w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
			w.cycle(u, tc.apply)
			w.eq(w.file(), plugYAML)
			w.eq(len(w.world.Restarts), 0)
			if tc.dry {
				w.in("simulation, plugin bouncer v1.8.1 → v1.8.5 serait installé", w.logtext())
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(w.statePath), "plugins")); err == nil {
				t.Fatal("copie écrite sans installation")
			}
		})
	}
}

func TestPluginInstall_PostponedNextToATraefikImageUpdateOrOutsideTheWindow(t *testing.T) {
	// nouvelle image de Traefik vue (plugins à la main : rien d'autre), puis délai des images écoulé
	withImage := func(t *testing.T) *plugWorld {
		w := newInstall(t)
		w.newRemote(2)
		w.run("manual", M{"cooldown": "1d"})
		w.clock.days(2)
		return w
	}
	// image mise à jour à ce passage : le plugin attend le suivant
	w := withImage(t)
	w.run("auto", M{"cooldown": "1d"})
	w.eq(len(w.world.Ups), 1, "l'image passe")
	w.eq(len(w.world.Restarts), 0, "pas de plugin au même passage")
	w.in("installation remise (l'image de Traefik a été mise à jour à ce passage)", w.logtext())
	w.clock.t += 3600
	w.logs = nil
	w.run("auto", M{"cooldown": "1d"})
	w.eq(w.declared("bouncer"), "v1.8.5", "au passage suivant", w.logtext())
	// image prête en auto mais hors de la fenêtre : rien du tout
	w2 := withImage(t)
	w2.run("auto", M{"cooldown": "1d", "window": "22:00-23:00"})
	w2.eq(len(w2.world.Ups)+len(w2.world.Restarts), 0)
	w2.in("une mise à jour de l'image de Traefik est prête : elle passe d'abord", w2.logtext())
	// image en échec à un passage précédent (jamais réessayée) : elle ne bloque pas le plugin
	w4 := withImage(t)
	w4.world.FailUp["id-"+textutil.Slice(fakeworld.DG(2), 7, 19)] = true // l'image tirée ne démarre pas
	w4.run("auto", M{"cooldown": "1d"})
	w4.eq(len(w4.world.Ups), 1, "l'image est essayée")
	w4.in("ne repart pas avec la nouvelle image", w4.posted())
	w4.eq(w4.declared("bouncer"), "v1.8.1", "pas au même passage")
	w4.clock.t += 3600
	w4.run("auto", M{"cooldown": "1d"})
	w4.eq(w4.declared("bouncer"), "v1.8.5", w4.logtext())
	// image en notify, prête : le plugin s'installe (le redémarrage garde l'image en place)
	w3 := withImage(t)
	w3.run("auto", M{"mode": "notify", "cooldown": "1d"})
	w3.eq(len(w3.world.Ups), 0)
	w3.eq(w3.declared("bouncer"), "v1.8.5")
}

func TestPluginInstall_OnePluginPerPass(t *testing.T) {
	w := newInstall(t)
	w.releasesOf("example/geo", "g2", relAt("v1.2.3", "", w.d3), relAt("v1.2.1", "", w.clock.t-90*86400))
	w.ghIssues["example/geo"] = ghReply{200, []any{}, "gi"}
	w.run("auto")
	w.eq([]string{w.declared("bouncer"), w.declared("geo")}, []string{"v1.8.5", "v1.2.1"}, "le premier du fichier d'abord")
	w.clock.t += 3600
	w.run("auto")
	w.eq([]string{w.declared("bouncer"), w.declared("geo")}, []string{"v1.8.5", "v1.2.3"})
	w.eq(len(w.world.Restarts), 2)
}

func TestPluginInstall_RefusedWhenTraefikWouldNotSeeTheFile(t *testing.T) {
	for _, tc := range []struct {
		why    string
		mounts []fakeworld.Mount
		reason string
	}{
		{"fichier monté seul", nil, "fichier monté seul dans le conteneur"},
		{"aucun montage", []fakeworld.Mount{}, "fichier absent des dossiers montés"},
		{"autre dossier", []fakeworld.Mount{{Type: "bind", Source: "/srv/ailleurs", Destination: "/etc/traefik"}}, "fichier absent des dossiers montés"},
		{"préfixe trompeur", nil, "fichier absent des dossiers montés"},
		{"tmpfs", []fakeworld.Mount{{Type: "tmpfs", Destination: "/etc/traefik"}}, "fichier absent des dossiers montés"},
	} {
		t.Run(tc.why, func(t *testing.T) {
			w := newInstall(t)
			switch tc.why {
			case "fichier monté seul":
				tc.mounts = []fakeworld.Mount{{Type: "bind", Source: filepath.Dir(w.cfg), Destination: "/data"},
					{Type: "bind", Source: w.cfg, Destination: "/etc/traefik/traefik.yml"}}
			case "préfixe trompeur": // « /tmp/x » ne contient pas « /tmp/xy/traefik.yml »
				tc.mounts = []fakeworld.Mount{{Type: "bind", Source: filepath.Dir(w.cfg)[:len(filepath.Dir(w.cfg))-1], Destination: "/etc"}}
			}
			w.traefikC().Mounts = tc.mounts
			w.run("auto")
			w.eq(w.file(), plugYAML)
			w.eq(len(w.world.Restarts), 0)
			w.in(tc.reason, w.posted())
			w.in("Plugin Traefik non installé : bouncer", w.posted())
			n := len(w.posts)
			w.clock.t += 3600
			w.run("auto")
			w.eq(len(w.posts), n, "signalé une fois")
		})
	}
}

func TestPluginInstall_RefusedWhenTheMountsCannotBeRead(t *testing.T) {
	w := newInstall(t)
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto", "advisories": []string{"example/traefik"}})})
	u.run = wrapRunner{w.world, func(argv []string, mutating bool, timeout time.Duration) dockerx.Result {
		if slices.Contains(argv, "{{json .Mounts}}") {
			return dockerx.Result{RC: 1, Err: "Error: No such object"}
		}
		return w.world.Run(argv, mutating, timeout)
	}}
	w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
	w.cycle(u, true)
	w.eq(w.file(), plugYAML)
	w.in("montages du conteneur de Traefik illisibles", w.posted())
}

// Deux passages avec le même Updater : rien ne reste du premier (le plugin installé ne l'est pas deux fois).
func TestPluginInstall_ASecondPassStartsFromScratch(t *testing.T) {
	w := newInstall(t)
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto", "advisories": []string{"example/traefik"}})})
	w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
	w.cycle(u, true)
	w.eq(w.declared("bouncer"), "v1.8.5")
	n := len(w.posts)
	w.clock.t += 3600
	w.cycle(u, true)
	w.eq(len(w.world.Restarts), 1)
	w.eq(len(w.posts), n, w.logtext())
}

func TestPluginInstall_AcceptsTheFileThroughAnyParentMount(t *testing.T) {
	w := newInstall(t)
	w.traefikC().Mounts = []fakeworld.Mount{{Type: "bind", Source: "/", Destination: "/host"}}
	w.run("auto")
	w.eq(w.declared("bouncer"), "v1.8.5")
}

func TestPluginInstall_TheAPIIsReadBeforeAnything(t *testing.T) {
	w := newInstall(t)
	// lisible au contrôle, plus au moment d'installer : rien n'est modifié, nouvel essai au prochain passage
	w.world.TraefikAPISeq = map[string][]string{"http/routers": {apiRoutersOK, ""}}
	w.run("auto")
	w.eq(w.file(), plugYAML)
	w.in("API de Traefik illisible", w.logtext())
	w.world.TraefikAPISeq = nil
	w.clock.t += 3600
	w.run("auto")
	w.eq(w.declared("bouncer"), "v1.8.5")
}

func TestCompareTraefik(t *testing.T) {
	item := func(name, status string, plugin string, errs ...string) apiItem {
		it := apiItem{Name: name, Status: status, Error: errs}
		if plugin != "" {
			it.Plugin = pluginKeys{plugin}
		}
		return it
	}
	before := &traefikSnapshot{
		Routers:     []apiItem{item("web", "enabled", ""), item("old", "disabled", "", "service introuvable")},
		Middlewares: []apiItem{item("bouncer", "enabled", "bouncer"), item("geo", "disabled", "geo", "geo cassé")},
	}
	same := func() *traefikSnapshot {
		return &traefikSnapshot{Routers: append([]apiItem{}, before.Routers...), Middlewares: append([]apiItem{}, before.Middlewares...)}
	}
	if why := compareTraefik(before, same(), "bouncer"); why != "" {
		t.Fatalf("identique refusé : %s", why)
	}
	// ce qui était désactivé avant peut le rester (sauf le plugin installé), un nouvel élément sans erreur est permis
	a := same()
	a.Routers = append(a.Routers, item("new", "enabled", ""))
	if why := compareTraefik(before, a, "bouncer"); why != "" {
		t.Fatalf("refusé : %s", why)
	}
	// le middleware du plugin installé, désactivé avant, doit être actif après
	if why := compareTraefik(before, same(), "geo"); !strings.Contains(why, "middleware geo du plugin désactivé") {
		t.Fatalf("plugin désactivé accepté : %q", why)
	}
	fixed := same()
	fixed.Middlewares[1] = item("geo", "enabled", "geo")
	if why := compareTraefik(before, fixed, "geo"); why != "" {
		t.Fatalf("plugin réparé refusé : %s", why)
	}
	for _, tc := range []struct {
		why    string
		change func(s *traefikSnapshot)
		want   string
	}{
		{"routeur désactivé", func(s *traefikSnapshot) { s.Routers[0].Status = "disabled" }, "routeur web désactivé (actif avant)"},
		{"routeur en avertissement", func(s *traefikSnapshot) { s.Routers[0].Status = "warning" }, "routeur web en avertissement"},
		{"routeur absent", func(s *traefikSnapshot) { s.Routers = s.Routers[1:] }, "routeur web absent"},
		{"middleware désactivé", func(s *traefikSnapshot) { s.Middlewares[0].Status = "disabled" }, "middleware bouncer désactivé"},
		{"middleware absent", func(s *traefikSnapshot) { s.Middlewares = s.Middlewares[1:] }, "middleware bouncer absent"},
		{"erreur nouvelle", func(s *traefikSnapshot) { s.Routers[1].Error = []string{"service introuvable", "autre"} }, "routeur old : erreur nouvelle"},
		{"erreur sur un nouvel élément", func(s *traefikSnapshot) { s.Middlewares = append(s.Middlewares, item("x", "disabled", "", "cassé")) }, "middleware x : erreur nouvelle"},
	} {
		a := same()
		a.Routers = append([]apiItem{}, a.Routers...)
		tc.change(a)
		if why := compareTraefik(before, a, ""); !strings.Contains(why, tc.want) {
			t.Errorf("%s : %q, attendu %q", tc.why, why, tc.want)
		}
	}
}

func TestPluginKeysKeepOnlyNames(t *testing.T) {
	w := newInstall(t)
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})})
	snap, err := u.traefikState(&Eval{Svc: u.cfg.Services[0]})
	if err != nil {
		t.Fatal(err)
	}
	w.eq(snap.Middlewares[0].Plugin, pluginKeys{"bouncer"})
	w.eq(len(snap.Middlewares[1].Plugin), 0)
}

func TestShownCmdQuotesWhatTheShellWouldSplit(t *testing.T) {
	got := shownCmd([]string{"docker", "compose", "--project-directory", "/srv/ma pile", "-f", "it's.yml", "restart", "traefik"})
	if got != `docker compose --project-directory '/srv/ma pile' -f 'it'\''s.yml' restart traefik` {
		t.Fatal(got)
	}
	if shownArg("") != "''" || shownArg("#x") != "'#x'" || shownArg("owner/repo#444") != "owner/repo#444" {
		t.Fatal("argument vide, ou « # » mal traité")
	}
}

// Service Traefik en auto sans « plugins » : les plugins restent en notify (l'installation doit être demandée).
func TestPluginInstall_AnAutoServiceWithoutThePluginsKeyOnlyNotifies(t *testing.T) {
	w := newInstall(t)
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "advisories": []string{"example/traefik"}})})
	w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
	w.cycle(u, true)
	w.eq(u.cfg.Services[0].Mode, "auto")
	w.eq(w.file(), plugYAML)
	w.eq(len(w.world.Restarts), 0)
	w.in("Mise à jour à la main (plugins en notify)", w.posted())
}
