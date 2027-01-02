package updater

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Ce que la page de suivi dit d'un plugin Traefik (attente, prêt, bloqué et pourquoi, fait, en échec, issue signalée par la
// surveillance). Monde de plugininstall_test.go.

// newPluginPage : le monde de plugininstall_test.go, version de Traefik connue (3.6.2).
func newPluginPage(t *testing.T) *plugWorld {
	t.Helper()
	w := newInstall(t)
	w.world.Labels["id-traefik-old"] = map[string]any{"org.opencontainers.image.version": "3.6.2"}
	w.world.DigestVersions[dg(2)] = "3.6.3"
	return w
}

// passage : un passage complet, plugins dans le mode donné (kw complète le service).
func (w *plugWorld) passage(apply bool, mode string, kw ...M) *page.Snapshot {
	w.t.Helper()
	m := M{"mode": "notify", "traefik_config": w.cfg, "plugins": mode, "advisories": []string{"example/traefik"}}
	for _, k := range kw {
		for key, v := range k {
			m[key] = v
		}
	}
	u := w.mkPage([]M{svc(m)})
	w.gh["example/traefik"] = ghReply{200, []any{}, "t"}
	return w.snap(u, apply)
}

const plugRest = `
		= geo 1.2.1
		= traefik 3.6.2 [v3.6]`

const plugNotes = `
		  Notes : 1.8.5<example/bouncer/releases/tag/v1.8.5>`

func (w *plugWorld) day(at int64) string { return dayMonth(at) }

func TestPluginPage_AWaitingPluginInAutoHasItsCountdownAndIsPlanned(t *testing.T) {
	w := newPluginPage(t)
	w.d3 = w.clock.t - 2*86400
	w.rels("", "")
	s := w.passage(true, "auto")
	a := w.voit(s, "traefik", `
		auto |  | 1 plugin en retard · s'installe {dans 86400}
		* auto bouncer | 1.8.1 → 1.8.5
		  Installation : {dans 86400}, sauf issue bloquante`+plugNotes+plugRest)
	w.eq(sayText(s.End, a.Halt), "1 plugin en retard · installation suspendue")
	w.eq(planText(s), "bouncer 1.8.1 → 1.8.5 dans 86400", "3 jours après la publication, avec le nom du plugin")
	w.eq(s.Plan[0].App, "traefik", "la ligne à ouvrir")
	w.eq(s.Settings, []string{"Installation : à la main", "Plugins Traefik : automatiques après 3 jours", "Notifications : Discord"})

	// à prévenir : rien ne s'installera tout seul, donc ni décompte ni installation prévue
	s = w.passage(true, "notify")
	w.voit(s, "traefik", `
		new |  | 1 plugin en retard · à changer dans traefik.yml
		* new bouncer | 1.8.1 → 1.8.5
		  Issues : vérifiées {dans 86400}`+plugNotes+plugRest)
	w.eq(planText(s), "")
	w.eq(verdictText(s), "blue | 1 application à mettre à jour")
}

func TestPluginPage_AReadyPluginSaysWhenItWillBeInstalled(t *testing.T) {
	w := newPluginPage(t)
	w.voit(w.passage(false, "auto"), "traefik", `
		auto |  | 1 plugin en retard · s'installe à la prochaine vérification
		* auto bouncer | 1.8.1 → 1.8.5
		  Installation : à la prochaine vérification, contrôles passés`+plugNotes+plugRest)
	now := time.Unix(w.clock.t, 0)
	open := time.Date(now.Year(), now.Month(), now.Day(), 22, 0, 0, 0, now.Location())
	if h := now.Hour(); h == 22 {
		t.Fatal("heure de test dans la fenêtre")
	} else if h > 22 {
		open = open.AddDate(0, 0, 1)
	}
	s := w.passage(true, "auto", M{"window": "22:00-23:00"})
	w.eq(partsAt(s.End, rowOf(t, appNamed(t, s, "traefik"), "Installation").Parts), "entre 22:00 et 23:00, contrôles passés")
	w.eq(s.Plan[0].At, open.Unix(), "installation prévue : l'ouverture de la fenêtre")
	w.voit(w.passage(false, "notify"), "traefik", `
		new |  | 1 plugin en retard · à changer dans traefik.yml
		* new bouncer | 1.8.1 → 1.8.5
		  Issues : +aucune ne bloque+`+plugNotes+plugRest)
}

func TestPluginPage_TheImageAndThePluginAreBothSaid(t *testing.T) {
	w := newPluginPage(t)
	w.d3 = w.clock.t - 2*86400 // prêt dans 1 jour
	w.rels("", "")
	w.newRemote(2)
	w.vers = map[string]string{"traefik:v3.6@" + dg(1): "3.6.2", "traefik:v3.6@" + dg(2): "3.6.3"}
	s := w.passage(true, "auto", M{"mode": "auto"})
	w.voit(s, "traefik", `
		auto | 3.6.2 → 3.6.3 | S'installe {dans 259200} · 1 plugin en retard
		* auto traefik | 3.6.2 → 3.6.3 | S'installe {dans 259200} · {heure 259200}
		  Tag : [v3.6]
		* auto bouncer | 1.8.1 → 1.8.5 | S'installe {dans 86400}
		  Installation : {dans 86400}, sauf issue bloquante`+plugNotes+`
		= geo 1.2.1`)
	w.eq(planText(s), "bouncer 1.8.1 → 1.8.5 dans 86400 ; traefik 3.6.2 → 3.6.3 dans 259200")
	for _, i := range appNamed(t, s, "traefik").Sheet.Items {
		w.eq(sayText(s.End, i.Halt), "Installation suspendue", i.Name+" : outil arrêté, plus de décompte dans la fiche non plus")
	}
}

func TestPluginPage_ABlockedPluginShowsEveryIssueAndHowToIgnoreEach(t *testing.T) {
	w := newPluginPage(t)
	one := issueAt(444, "open", w.d1+86400, 0, "", "Send Retry-After")
	w.ghIssues[plugRepo] = ghReply{200, []any{one}, "i2"}
	s := w.passage(true, "auto")
	w.voit(s, "traefik", `
		new |  | 1 plugin en retard · ~1 issue bloque un plugin~
		* issue bouncer | 1.8.1 → 1.8.5
		  Installation : ~bloquée~ par 1 issue
		  Issue : #444 Send Retry-After <https://github.com/example/bouncer/issues/444>
		  Ignorer : $sudo dockbump ignore-issue example/bouncer#444$`+plugNotes+plugRest)
	w.eq(planText(s), "")
	w.eq(verdictText(s), "green | Rien à faire | 1 mise à jour bloquée", "attendre n'est pas une tâche")

	// deux issues : les deux, avec une commande chacune
	bug := issueAt(470, "closed", w.d1+86400, w.d3+3600, "completed", "Crash on reload", "bug")
	w.ghIssues[plugRepo] = ghReply{200, []any{bug, one}, "i3"}
	w.clock.t += 7200
	s = w.passage(true, "auto")
	a := appNamed(t, s, "traefik")
	w.eq(len(a.Sheet.Items[0].Rows[1].Issues), 2, dump(a))
	w.eq(a.Sheet.Items[0].Rows[1].Issues[1].After, "1.8.5", "corrigé seulement après la version visée")
	w.eq(partsAt(s.End, rowOf(t, a, "Ignorer").Parts), "$sudo dockbump ignore-issue example/bouncer#444$ / $sudo dockbump ignore-issue example/bouncer#470$")

	// en notify, l'issue ne retient rien : la phrase du plugin dit d'attendre, une seule fois
	w.ghIssues[plugRepo] = ghReply{200, []any{one}, "i4"}
	w.clock.t += 7200
	w.voit(w.passage(true, "notify"), "traefik", `
		new |  | 1 plugin en retard · ~1 issue bloque un plugin~
		* issue bouncer | 1.8.1 → 1.8.5 | ~Attendre~ : 1 issue ouverte
		  Issue : #444 Send Retry-After <https://github.com/example/bouncer/issues/444>
		  Ignorer : $sudo dockbump ignore-issue example/bouncer#444$`+plugNotes+plugRest)
}

// Chaque raison de ne pas installer un plugin a sa phrase, et dit s'il y a quelque chose à faire.
func TestPluginPage_EveryReasonToWaitSaysWhatToDo(t *testing.T) {
	for name, c := range map[string]struct {
		check         PluginCheck
		auto, notify  string // lignes de la fiche, sans les notes
		todoA, todoN  bool
		kindA, kindN  string
		autoInstalled bool
	}{
		"majeure": {PluginCheck{State: CheckManual, key: whyMajor}, "Installation : jamais automatique, version majeure",
			"Attention : ~version majeure~", true, true, page.KindNew, page.KindNew, false},
		"rupture": {PluginCheck{State: CheckBlocked, key: whyBreaking + ":v1.8.3", broken: "v1.8.3"}, "Installation : ~bloquée~, rupture annoncée\nÀ faire : lire les notes avant de changer la version",
			"Attention : ~rupture annoncée~\nÀ faire : lire les notes avant de changer la version", true, true, page.KindIssue, page.KindIssue, false},
		"faille visée": {PluginCheck{State: CheckBlocked, key: whyVuln + ":v1.8.5", vulns: []Vuln{{ID: ghsaB, Sev: "medium", Source: VulnRepo, Repo: plugRepo}}},
			"Installation : ~bloquée~, la 1.8.5 a 1 faille connue\nÀ faire : rien, attendre la version suivante\nDans la 1.8.5 : ? : medium/" + ghsaB,
			"Attention : ~la 1.8.5 a 1 faille connue~\nÀ faire : rien, attendre la version suivante\nDans la 1.8.5 : ? : medium/" + ghsaB, false, false, page.KindIssue, page.KindIssue, false},
		"sans date": {PluginCheck{State: CheckBlocked, key: whyDate + ":v1.8.5"}, "Installation : ~bloquée~, date de publication inconnue",
			"Attention : ~date de publication inconnue~", true, true, page.KindIssue, page.KindIssue, false},
		"déjà en échec": {PluginCheck{State: CheckBlocked, key: whyFailed, failed: 1_000_000}, "Installation : ~bloquée~, déjà en échec le " + dayMonth(1_000_000),
			"Attention : ~déjà en échec le " + dayMonth(1_000_000) + "~", true, true, page.KindIssue, page.KindIssue, false},
		"trop d'issues": {PluginCheck{State: CheckBlocked, key: whyManyIssue}, "Installation : ~bloquée~, plus de 100 issues\nÀ faire : lire les issues avant de changer la version\nIssues : ouvrir la liste<example/bouncer/issues>",
			"Attention : ~plus de 100 issues~\nÀ faire : lire les issues avant de changer la version\nIssues : ouvrir la liste<example/bouncer/issues>", true, true, page.KindIssue, page.KindIssue, false},
		"API": {PluginCheck{State: CheckBlocked, key: whyAPI}, "Installation : ~bloquée~, API de Traefik injoignable\nÀ faire : ajouter l'entrée locale [127.0.0.1:8080] dans traefik.yml",
			"", true, true, page.KindIssue, "", false},
		"absent du catalogue": {PluginCheck{State: CheckBlocked, key: whyCatalog + ":bouncer:v1.8.5"}, "Installation : ~bloquée~, version absente du catalogue Traefik\nÀ faire : rien, attendre sa publication",
			"Attention : ~version absente du catalogue Traefik~\nÀ faire : rien, attendre sa publication", false, false, page.KindIssue, page.KindIssue, false},
		"autre plugin absent": {PluginCheck{State: CheckBlocked, key: whyCatalog + ":geo:v1.2.1", other: "geo v1.2.1"}, "Installation : ~bloquée~, geo v1.2.1 est absent du catalogue Traefik\nÀ faire : rien, attendre sa publication",
			"", false, false, page.KindIssue, "", false},
		"catalogue muet": {PluginCheck{State: CheckBlocked, key: whyCatalog}, "Installation : reportée à la prochaine vérification\nProblème : catalogue des plugins injoignable",
			"Attention : ~catalogue des plugins injoignable~", false, true, page.KindAuto, page.KindNew, true},
		"GitHub muet": {PluginCheck{State: CheckBlocked, key: whyNoIssues}, "Installation : reportée à la prochaine vérification\nProblème : issues GitHub illisibles",
			"Attention : ~issues GitHub illisibles~", false, true, page.KindAuto, page.KindNew, true},
		"montage": {PluginCheck{State: CheckBlocked, key: whyMount, Why: "fichier monté seul"}, "Installation : ~bloquée~\nProblème : !fichier monté seul!",
			"", true, true, page.KindIssue, "", false},
	} {
		w := newPluginPage(t)
		u := w.mkPage([]M{svc(M{"mode": "notify", "traefik_config": w.cfg})})
		for _, auto := range []bool{true, false} {
			want, todo, kind := c.auto, c.todoA, c.kindA
			if !auto {
				want, todo, kind = c.notify, c.todoN, c.kindN
			}
			if kind == "" { // raison qui n'existe qu'en auto
				continue
			}
			check := c.check
			svcFacts := &pageSvc{e: &Eval{Svc: u.cfg.Services[0]}}
			n := (&composer{u: u, runs: true}).plugin(&pagePlugin{svc: svcFacts, short: "bouncer", file: "traefik.yml", auto: auto,
				PluginInfo: PluginInfo{Name: "bouncer", Version: "v1.8.1", Latest: "v1.8.5", Repo: plugRepo, Check: &check}})
			var got []string
			for _, l := range strings.Split(strings.TrimSpace(vue(&page.Snapshot{}, page.App{Sheet: &page.Sheet{Rows: n.rows}})), "\n")[1:] {
				if !strings.HasPrefix(l, "Notes : ") {
					got = append(got, l)
				}
			}
			if g := strings.Join(got, "\n"); g != want {
				t.Errorf("%s (auto %v)\n--- obtenu\n%s\n--- attendu\n%s", name, auto, g, want)
			}
			if n.todo != todo || n.kind != kind || n.inst.auto != (auto && c.autoInstalled) {
				t.Errorf("%s (auto %v) : à faire %v, nature %s, auto %v", name, auto, n.todo, n.kind, n.inst.auto)
			}
			if name == "rupture" && !strings.Contains(dump(n.rows), "/releases/tag/v1.8.3") {
				t.Errorf("les notes à lire sont celles de la rupture : %s", dump(n.rows))
			}
		}
	}
}

func TestPluginPage_AnInstalledPluginIsDoneFor24HoursThenWatchedForSevenDays(t *testing.T) {
	w := newPluginPage(t)
	s := w.passage(true, "auto")
	at := w.clock.t
	w.eq(w.declared("bouncer"), "v1.8.5")
	w.voit(s, "traefik", `
		ok | 3.6.2 | +Plugin mis à jour+ {heure 0}
		* ok bouncer | 1.8.5
		  Revenir : à la 1.8.1 : $sudo dockbump revert traefik --plugin bouncer$`+plugRest)
	w.eq(verdictText(s), "green | Tout est à jour")
	watched := `
		  Installé : le ` + w.day(at) + `, surveillé jusqu'au ` + w.day(at+7*86400) + `
		  Issues : +aucune depuis l'installation+`
	w.clock.t = at + 24*3600 // 24 h tout juste
	w.voit(w.passage(true, "auto"), "traefik", `
		ok | 3.6.2 | +Plugin mis à jour+ {heure -86400}
		* ok bouncer | 1.8.1 → 1.8.5`+watched+`
		  Revenir : à la 1.8.1 : $sudo dockbump revert traefik --plugin bouncer$`+plugRest)
	w.clock.t = at + 24*3600 + 1
	s = w.passage(true, "auto")
	w.voit(s, "traefik", `
		ok | 3.6.2
		* ok bouncer | 1.8.1 → 1.8.5`+watched+plugRest)
	w.clock.t = at + 8*86400
	w.voit(w.passage(true, "auto"), "traefik", `
		ok | 3.6.2 [v3.6]
		Historique : bouncer : 1.8.1 → 1.8.5
		= bouncer 1.8.5`+strings.TrimSuffix(plugRest, " [v3.6]"))
}

func TestPluginPage_AnIssueFoundByTheWatchIsAProblem(t *testing.T) {
	w := newPluginPage(t)
	w.passage(true, "auto")
	at := w.clock.t
	first := issueAt(500, "open", at+3600, 0, "", "Bans no longer applied")
	w.later(48*time.Hour, first)
	s := w.passage(true, "auto")
	installed := `
		  Installé : le ` + w.day(at) + `, surveillé jusqu'au ` + w.day(at+7*86400)
	back := `
		  Revenir : à la 1.8.1 : $sudo dockbump revert traefik --plugin bouncer$`
	w.voit(s, "traefik", `
		issue |  | ~1 issue~ depuis l'installation d'un plugin
		* issue bouncer | 1.8.1 → 1.8.5`+installed+`
		  Issue : #500 Bans no longer applied <https://github.com/example/bouncer/issues/500>`+back+`
		  Ignorer : $sudo dockbump ignore-issue example/bouncer#500$`+plugRest)
	w.eq(verdictText(s), "amber | 1 issue depuis une installation | bouncer")

	w.later(2*time.Hour, first, issueAt(501, "open", at+7200, 0, "", "Crash"))
	s = w.passage(true, "auto")
	w.eq(sayText(s.End, appNamed(t, s, "traefik").Say), "~2 issues~ depuis l'installation d'un plugin")
	w.eq(strings.Count(dump(appNamed(t, s, "traefik")), `"k": "cmd"`), 3, "revenir, ignorer l'une, ignorer l'autre")

	// liste pleine : impossible de conclure, à regarder soi-même
	var many []any
	for i := range maxIssuesPage {
		many = append(many, issueAt(1000+i, "open", at+3600, 0, "", "[Feature] x"))
	}
	w.later(2*time.Hour, many...)
	s = w.passage(true, "auto")
	w.voit(s, "traefik", `
		issue |  | ~Plus de 100 issues~ depuis l'installation d'un plugin
		* issue bouncer | 1.8.1 → 1.8.5`+installed+`
		  Issues : ~plus de 100~ · ouvrir la liste<example/bouncer/issues>`+back+plugRest)
	w.eq(verdictText(s), "amber | Plus de 100 issues depuis une installation | bouncer")
}

func TestPluginPage_AFailedInstallIsAFailureFor24HoursThenByHand(t *testing.T) {
	w := newPluginPage(t)
	w.breaksWith("v1.8.5")
	s := w.passage(true, "auto")
	failed := `
		fail |  | !Échec! : plugin non installé
		* fail bouncer | 1.8.1 → 1.8.5
		  Problème : !routeur web@file désactivé (actif avant), après 180 s d'attente!
		  En place : 1.8.1 remise, vérifiée` + plugRest
	day := w.day(w.clock.t)
	w.voit(s, "traefik", failed) // déjà revenu : aucune commande
	w.eq(planText(s), "")
	w.eq(verdictText(s), "red | 1 mise à jour a échoué")
	w.clock.t += 24 * 3600
	w.voit(w.passage(true, "auto"), "traefik", failed) // 24 h tout juste
	w.clock.t++
	w.voit(w.passage(true, "auto"), "traefik", `
		new |  | 1 plugin en retard · ~1 plugin bloqué~
		* issue bouncer | 1.8.1 → 1.8.5
		  Installation : ~bloquée~, déjà en échec le `+day+``+plugNotes+plugRest)
}

func TestPluginPage_AFailedRollbackGivesTheManualCommands(t *testing.T) {
	w := newPluginPage(t)
	w.breaksWith("v1.8.5", "v1.8.1")
	s := w.passage(true, "auto")
	a := appNamed(t, s, "traefik")
	w.eq(sayText(s.End, a.Say), "!Échec! : plugin non installé · configuration à remettre")
	w.in("!impossible, configuration d'avant remise, mais Traefik ne revient pas comme avant", partsAt(s.End, rowOf(t, a, "Retour").Parts))
	w.eq(partsAt(s.End, rowOf(t, a, "Remettre").Parts), "$sudo cp "+w.events()[0].Backup+" "+w.cfg+"$ puis $sudo docker compose --project-directory /stack/traefik restart traefik$")
	w.notIn("SECRET", dump(a))
}

func TestPluginPage_ARevertIsNeverReinstalledAndAFailedOneIsAFailure(t *testing.T) {
	w := newPluginPage(t)
	w.passage(true, "auto")
	day := w.day(w.clock.t)
	w.clock.t += 3600
	if rc, err := w.revert(yes); rc != 0 || err != nil {
		t.Fatalf("%d %v", rc, err)
	}
	s := w.passage(true, "auto")
	w.voit(s, "traefik", `
		new |  | 1 plugin en retard · ~1 plugin bloqué~
		* issue bouncer | 1.8.1 → 1.8.5
		  Installation : ~bloquée~, déjà en échec le `+day+``+plugNotes+`
		Historique : bouncer : retour à 1.8.1 ; bouncer : 1.8.1 → 1.8.5`+plugRest)

	w = newPluginPage(t)
	w.passage(true, "auto")
	w.breaksWith("v1.8.1")
	if rc, err := w.revert(yes); rc != 1 || err != nil {
		t.Fatalf("%d %v", rc, err)
	}
	s = w.passage(true, "auto")
	w.voit(s, "traefik", `
		fail |  | !Échec! : retour à 1.8.1 impossible
		* fail bouncer | 1.8.5 → 1.8.1
		  Problème : !routeur web@file désactivé (actif avant), après 180 s d'attente!
		  En place : 1.8.5 remise, vérifiée
		Historique : bouncer : retour à 1.8.1 impossible ; bouncer : 1.8.1 → 1.8.5`+plugRest)
	w.eq(verdictText(s), "red | 1 retour en arrière a échoué")
}

func TestPluginPage_NoRevertCommandWhenTheVersionWasChangedByHand(t *testing.T) {
	w := newPluginPage(t)
	w.passage(true, "auto")
	if err := os.WriteFile(w.cfg, []byte(strings.Replace(w.file(), "v1.8.5 #", "v1.8.3 #", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	w.eq(w.declared("bouncer"), "v1.8.3")
	w.notIn("--plugin bouncer", dump(appNamed(t, w.passage(false, "auto"), "traefik")), "revert le refuserait")
}

func TestPluginPage_AnotherLatePluginIsStillCounted(t *testing.T) {
	w := newPluginPage(t)
	w.releasesOf("example/geo", "g2", relAt("v2.0.0", "", w.clock.t-9*86400), relAt("v1.2.1", "", w.clock.t-90*86400))
	s := w.passage(true, "auto") // bouncer installé, geo jamais automatique
	a := appNamed(t, s, "traefik")
	w.eq(a.Kind, page.KindNew)
	w.eq(sayText(s.End, a.Say), "1 plugin en retard · à changer dans traefik.yml")
	w.eq([]string{a.Sheet.Items[0].Name, a.Sheet.Items[1].Name}, []string{"geo", "bouncer"}, "ce qu'il y a à faire d'abord")
}

func TestPluginPage_ARefusedInstallIsNotShownAsReady(t *testing.T) {
	w := newPluginPage(t)
	w.traefikC().Mounts = []fakeworld.Mount{{Type: "bind", Source: w.cfg, Destination: "/etc/traefik/traefik.yml"}}
	s := w.passage(true, "auto")
	w.eq(w.declared("bouncer"), "v1.8.1")
	a := appNamed(t, s, "traefik")
	w.eq(planText(s), "")
	w.eq(partsAt(s.End, rowOf(t, a, "Installation").Parts), "~bloquée~")
	w.in("!fichier monté seul dans le conteneur", partsAt(s.End, rowOf(t, a, "Problème").Parts))
}

// Une faille corrigée par un plugin que l'outil n'installera pas seul : la ligne dit ce qui retient le correctif.
func TestPluginPage_ABlockedSecurityFixSaysWhatHoldsIt(t *testing.T) {
	w := newPluginPage(t)
	adv := w.adv(advGHSA(ghsaA), advSev("medium"), advRange("< 1.8.3"))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "< 1.8.3", "patched_versions": "1.8.3"}}
	w.gh[plugRepo] = ghReply{200, []any{adv}, "a2"}
	w.ghIssues[plugRepo] = ghReply{200, []any{issueAt(444, "open", w.d1+86400, 0, "", "Send Retry-After")}, "i2"}
	s := w.passage(true, "auto")
	a := appNamed(t, s, "traefik")
	w.eq(a.Kind, page.KindSec)
	w.eq(sayText(s.End, a.Say), "Corrige 1 faille moyenne dans bouncer · ~1 issue bloque un plugin~")
	w.eq(a.Sheet.Items[0].Kind, page.KindIssue, "dans la fiche : bloqué")
	w.eq(verdictText(s), "sec | 1 faille en attente de correctif | Rien à installer pour l'instant")
}

// Une faille que la nouvelle version du plugin ne corrige pas : la ligne de l'application le dit, elle aussi.
func TestPluginPage_AFlawTheNewVersionDoesNotFixIsSaidOnTheLine(t *testing.T) {
	w := newPluginPage(t)
	adv := w.adv(advGHSA(ghsaA), advSev("medium"), advRange("< 9.0.0"))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "< 9.0.0", "patched_versions": ""}}
	w.gh[plugRepo] = ghReply{200, []any{adv}, "a2"}
	s := w.passage(true, "notify")
	a := appNamed(t, s, "traefik")
	w.eq(a.Kind, page.KindSec)
	w.eq(sayText(s.End, a.Say), "1 faille moyenne dans bouncer · non corrigée par la nouvelle version")
	w.eq(rowOf(t, a, "Faille").Vulns.Groups[0].Items[0].GHSA, ghsaA)

	// elle en corrige une autre : la fiche dit laquelle, et laquelle reste
	fix := w.adv(advGHSA(ghsaB), advSev("high"), advRange("< 1.8.3"))
	fix["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "< 1.8.3", "patched_versions": "1.8.3"}}
	w.gh[plugRepo] = ghReply{200, []any{adv, fix}, "a3"}
	w.clock.t += 7200
	a = appNamed(t, w.passage(true, "notify"), "traefik")
	w.eq(rowOf(t, a, "Corrigée").Vulns.Groups[0].Items[0].GHSA, ghsaB)
	w.eq(rowOf(t, a, "Restante").Vulns.Groups[0].Items[0].GHSA, ghsaA)
}

func TestPluginPage_TheHistoryMixesImagesAndPluginsAndKeepsThree(t *testing.T) {
	w := newPluginPage(t)
	w.passage(true, "auto")
	s, err := state.Load(w.statePath)
	if err != nil {
		t.Fatal(err)
	}
	at := w.clock.t
	for i, v := range []string{"3.6.0", "3.6.1", "3.6.2"} {
		s.Journal = append(s.Journal, state.JournalEntry{At: at - 7200 + int64(i)*3600*2 - 1, Name: "traefik", Type: state.JournalDone, From: "x", To: v})
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	w.clock.t += 3 * 3600
	var h []string
	for _, x := range rowOf(t, appNamed(t, w.passage(true, "auto"), "traefik"), "Historique").Hist {
		h = append(h, x.Text)
	}
	w.eq(h, []string{"x → 3.6.2", "bouncer : 1.8.1 → 1.8.5", "x → 3.6.1"})
}

// La fenêtre horaire : une installation prête hors de la fenêtre attend son ouverture, un correctif critique l'ignore.
func TestPage_ThePlannedTimeFollowsTheWindow(t *testing.T) {
	b, u := quietSetup(t, nil)
	c := &composer{u: u, runs: true}
	win := textutil.Window{Start: 2 * 60, End: 5 * 60, Set: true}
	at := func(h, m, days int) int64 {
		n := time.Unix(b.clock.t, 0)
		return time.Date(n.Year(), n.Month(), n.Day()+days, h, m, 0, 0, n.Location()).Unix()
	}
	b.clock.t = at(12, 0, 0)
	in := c.planned(b.clock.t-60, 0, win, false)
	b.eq(*in, install{auto: true, at: at(2, 0, 1), window: "02:00 et 05:00"}, "prête : la nuit prochaine")
	b.eq(*c.planned(b.clock.t-60, 0, win, true), install{auto: true}, "critique : à la prochaine vérification")
	b.eq(*c.planned(at(3, 0, 3), 0, win, false), install{auto: true, at: at(3, 0, 3)}, "prête pendant la fenêtre")
	b.eq(*c.planned(at(6, 0, 3), 0, win, false), install{auto: true, at: at(2, 0, 4)}, "dans plus d'un jour : un décompte")
	c.next = b.clock.t + 900
	b.eq(c.planned(b.clock.t-60, 0, textutil.Window{}, false).at, b.clock.t+900, "prête : à la prochaine vérification, dont l'heure est connue")
}
