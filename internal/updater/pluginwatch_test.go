package updater

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/state"
)

// Étape 4 des plugins auto : surveillance de 7 jours, ignore-issue, revert --plugin. Monde de plugininstall_test.go.

// installed : bouncer installé en v1.8.5 par un passage run ; renvoie l'heure de l'installation.
func installed(t *testing.T) (*plugWorld, int64) {
	t.Helper()
	w := newInstall(t)
	w.run("auto")
	if w.declared("bouncer") != "v1.8.5" {
		t.Fatalf("installation : %s", w.logtext())
	}
	return w, w.clock.t
}

// later : avance l'horloge au-delà de advisory_poll (les issues sont relues) et remplace la liste des issues.
func (w *plugWorld) later(d time.Duration, issues ...any) {
	w.clock.t += int64(d / time.Second)
	w.ghIssues[plugRepo] = ghReply{200, issues, "i" + time.Duration(w.clock.t).String()}
}

func (w *plugWorld) issueCalls() []string {
	var out []string
	for _, c := range w.ghCalls {
		if strings.Contains(c.url, "/issues?") {
			out = append(out, c.url)
		}
	}
	return out
}

func (w *plugWorld) since(at int64) string {
	return "since=" + strings.ReplaceAll(time.Unix(at, 0).UTC().Format("2006-01-02T15:04:05Z"), ":", "%3A")
}

func TestPluginWatch_AnIssueAfterTheInstallIsReportedOnceWithTheRevertCommand(t *testing.T) {
	w, at := installed(t)
	w.later(24*time.Hour, issueAt(500, "open", at+3600, 0, "", "Bans no longer applied since v1.8.5"))
	n := len(w.posts)
	w.run("auto")
	w.eq(len(w.posts), n+1, w.logtext())
	c := w.posts[len(w.posts)-1].content()
	for _, want := range []string{"Plugin Traefik à surveiller : issue #500 ouverte (bouncer, traefik)", "« Bans no longer applied since v1.8.5 »",
		"https://github.com/" + plugRepo + "/issues/500", "Pour revenir à v1.8.1 : `sudo dockbump revert traefik --plugin bouncer`",
		"Pour l'ignorer : `sudo dockbump ignore-issue example/bouncer#500`"} {
		w.in(want, c)
	}
	w.in(w.since(w.d3), strings.Join(w.issueCalls(), " "), "période : depuis la publication de la version installée")
	w.eq(w.declared("bouncer"), "v1.8.5", "rien n'est défait automatiquement")
	w.eq(len(w.world.Restarts), 1)
	// une fois par issue ; une autre issue : une autre alerte ; un bug corrigé après la version installée aussi
	w.later(2*time.Hour, issueAt(500, "open", at+3600, 0, "", "Bans no longer applied since v1.8.5"),
		issueAt(501, "closed", at+7200, w.clock.t-60, "completed", "Crash on reload", "bug"),
		issueAt(502, "open", at+7200, 0, "", "[Feature] support IPv6 lists"))
	w.run("auto")
	w.eq(len(w.posts), n+2)
	w.in("bug #501 corrigé après v1.8.5", w.posts[len(w.posts)-1].content())
	w.notIn("#502", w.posted(), "une demande ne compte pas")
}

func TestPluginWatch_EndsAfterSevenDaysOrWhenTheVersionChanges(t *testing.T) {
	w, at := installed(t)
	w.later(8*24*time.Hour, issueAt(500, "open", at+3600, 0, "", "Late problem"))
	n := len(w.posts)
	w.run("auto")
	w.eq(len(w.posts), n, "plus de surveillance après 7 jours")
	w2, at2 := installed(t)
	if err := os.WriteFile(w2.cfg, []byte(strings.Replace(plugYAML, "v1.8.1 #", "v1.8.3 #", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	w2.later(24*time.Hour, issueAt(500, "open", at2+3600, 0, "", "Problem"))
	w2.run("auto", M{"window": "22:00-23:00"})
	w2.notIn("Plugin Traefik à surveiller", w2.posted(), "version changée à la main : plus la nôtre")
}

// Surveillance et contrôle d'une version plus récente sur le même dépôt : une seule lecture des issues par passage,
// sur la période la plus ancienne (le cache n'est pas vidé à chaque lecture).
func TestPluginWatch_SharesOneIssuesReadWithTheNextVersionCheck(t *testing.T) {
	w, _ := installed(t)
	d6 := w.clock.t + 86400
	w.releasesOf(plugRepo, "r6", relAt("v1.8.6", "", d6), relAt("v1.8.5", "", w.d3), relAt("v1.8.3", "", w.d2),
		relAt("v1.8.2", "", w.d1), relAt("v1.8.1", "", w.d1-30*86400))
	w.later(4*24*time.Hour+3600, issueAt(600, "open", d6+3600, 0, "", "New problem in v1.8.6"))
	calls := len(w.issueCalls())
	u := w.run("auto", M{"window": "22:00-23:00"})
	got := w.issueCalls()[calls:]
	w.eq(len(got), 1, strings.Join(got, "\n"))
	w.in(w.since(w.d3), got[0])
	c := u.plugins["traefik"][0].Check
	if c == nil || !strings.Contains(c.Why, "issue #600 ouverte") {
		t.Fatalf("contrôle de v1.8.6 : %+v", c)
	}
	w.in("Plugin Traefik à surveiller : issue #600", w.posted(), "et la surveillance de v1.8.5 la signale")
}

func TestIgnoreIssue_UnblocksForAllVersionsAndCanBeUndone(t *testing.T) {
	w := newInstall(t)
	w.ghIssues[plugRepo] = ghReply{200, []any{issueAt(444, "open", w.d1+86400, 0, "", "Send Retry-After with bans answered 429")}, "i2"}
	w.blocked("auto", "issue #444 ouverte")
	w.in("Pour l'ignorer : `sudo dockbump ignore-issue example/bouncer#444`", w.posted())
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto", "window": "22:00-23:00"})})
	w.cycle(u, false)
	w.in("|sudo dockbump ignore-issue example/bouncer#444", facts(u.View().Read), "et sur la page")
	u = w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})})
	for _, ref := range []string{"other/repo#444", "example/bouncer", "example/bouncer#0", "example/bouncer#x", "example/bouncer#444 extra"} {
		if _, err := u.IgnoreIssue(ref, true); err == nil {
			t.Errorf("%q accepté", ref)
		}
	}
	if _, err := u.IgnoreIssue("Example/Bouncer#444", true); err != nil {
		t.Fatal(err)
	}
	w.in("Issues ignorées : example/bouncer#444", w.logtext())
	w.clock.t += 3600
	w.ready("auto")
	// remise : elle bloque de nouveau
	u = w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})})
	if _, err := u.IgnoreIssue("example/bouncer#444", false); err != nil {
		t.Fatal(err)
	}
	w.in("example/bouncer#444 est de nouveau prise en compte", w.logtext())
	w.clock.t += 3600
	w.blocked("auto", "issue #444 ouverte")
}

func TestIgnoreIssue_AnIgnoredIssueIsNotReportedByTheWatch(t *testing.T) {
	w, at := installed(t)
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})})
	if _, err := u.IgnoreIssue("example/bouncer#500", true); err != nil {
		t.Fatal(err)
	}
	w.later(24*time.Hour, issueAt(500, "open", at+3600, 0, "", "Known, harmless"))
	n := len(w.posts)
	w.run("auto")
	w.eq(len(w.posts), n)
}

func (w *plugWorld) revert(ask func(string) bool, kw ...M) (int, error) {
	w.t.Helper()
	m := M{"traefik_config": w.cfg, "plugins": "auto", "advisories": []string{"example/traefik"}}
	for _, k := range kw {
		for key, v := range k {
			m[key] = v
		}
	}
	u := w.make([]M{svc(m)})
	return u.RevertPluginCmd("traefik", "bouncer", ask)
}

func yes(string) bool { return true }

func TestRevertPlugin_PutsBackThePreviousVersionAndNeverReinstallsIt(t *testing.T) {
	w, _ := installed(t)
	w.clock.t += 3600
	var asked string
	rc, err := w.revert(func(q string) bool { asked = q; return true })
	if err != nil || rc != 0 {
		t.Fatalf("code %d, erreur %v\n%s", rc, err, w.logtext())
	}
	w.eq(asked, "Revenir à bouncer v1.8.1 ?")
	w.eq(w.file(), plugYAML, "version d'avant remise, commentaire gardé")
	w.eq(len(w.world.Restarts), 2)
	evs := w.events()
	last := evs[len(evs)-1]
	w.eq([]string{last.Type, last.From, last.To}, []string{state.JournalBack, "v1.8.5", "v1.8.1"})
	w.in("traefik : plugin bouncer retour à v1.8.1", w.posted())
	w.in("La version v1.8.5 ne sera plus installée automatiquement", w.posted())
	// jamais réinstallée, et un second retour est refusé
	w.clock.t += 3600
	w.run("auto")
	w.eq(len(w.world.Restarts), 2)
	w.eq(w.declared("bouncer"), "v1.8.1")
	if _, err := w.revert(yes); err == nil || !strings.Contains(err.Error(), "déjà revenu à v1.8.1") {
		t.Fatalf("second retour : %v", err)
	}
}

func TestRevertPlugin_RefusesWhatItCannotUndo(t *testing.T) {
	w := newInstall(t)
	if _, err := w.revert(yes); err == nil || !strings.Contains(err.Error(), "aucune installation par dockbump") {
		t.Fatalf("sans installation : %v", err)
	}
	w, _ = installed(t)
	u := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})})
	if _, err := u.RevertPluginCmd("autre/traefik", "bouncer", yes); err == nil || !strings.Contains(err.Error(), "inconnu") {
		t.Fatalf("service inconnu : %v", err)
	}
	if _, err := u.RevertPluginCmd("traefik", "absent", yes); err == nil || !strings.Contains(err.Error(), "plugin absent n'est pas déclaré dans") {
		t.Fatalf("plugin absent : %v", err)
	}
	// le catalogue ne sert plus la version d'avant : Traefik ne pourrait pas la télécharger
	w.heads[pluginCatalog+"github.com/example/bouncer/v1.8.1"] = 404
	if _, err := w.revert(yes); err == nil || !strings.Contains(err.Error(), "absent du catalogue") {
		t.Fatalf("catalogue : %v", err)
	}
	delete(w.heads, pluginCatalog+"github.com/example/bouncer/v1.8.1")
	// refus à la question, simulation : rien ne bouge
	if rc, err := w.revert(func(string) bool { return false }); rc != 1 || err != nil {
		t.Fatalf("refus : %d %v", rc, err)
	}
	u = w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})}, mk{Dry: true})
	if rc, err := u.RevertPluginCmd("traefik", "bouncer", yes); rc != 0 || err != nil {
		t.Fatalf("simulation : %d %v", rc, err)
	}
	w.eq(w.declared("bouncer"), "v1.8.5")
	w.eq(len(w.world.Restarts), 1)
	// en pause
	u = w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})})
	w.hold(u, true, "traefik")
	if _, err := w.revert(yes); err == nil || !strings.Contains(err.Error(), "en pause") {
		t.Fatalf("en pause : %v", err)
	}
	w.hold(w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})}), false, "traefik")
	// version changée à la main depuis l'installation
	if err := os.WriteFile(w.cfg, []byte(strings.Replace(plugYAML, "v1.8.1 #", "v1.8.3 #", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.revert(yes); err == nil || !strings.Contains(err.Error(), "n'est plus celle installée par dockbump") {
		t.Fatalf("version changée : %v", err)
	}
	w.eq(len(w.world.Restarts), 1)
}

func TestRevertPlugin_AFailedRevertPutsBackTheInstalledVersion(t *testing.T) {
	w, _ := installed(t)
	w.breaksWith("v1.8.1") // l'ancienne version ne marche plus (Traefik ou le catalogue ont changé)
	rc, err := w.revert(yes)
	if err != nil || rc != 1 {
		t.Fatalf("code %d, erreur %v", rc, err)
	}
	w.eq(w.declared("bouncer"), "v1.8.5", "version installée remise")
	evs := w.events()
	last := evs[len(evs)-1]
	if last.Type != state.JournalBack || !last.Failed || !last.Restored {
		t.Fatalf("journal : %+v", last)
	}
	c := w.posted()
	w.in("Retour impossible : plugin bouncer (traefik)", c)
	w.in("Version v1.8.5 rétablie, Traefik vérifié", c)
	w.notIn("Urgent", c)
	// cassé dans les deux versions : commandes à la main
	w.breaksWith("v1.8.1", "v1.8.5")
	if rc, err := w.revert(yes); err != nil || rc != 1 {
		t.Fatalf("code %d, erreur %v", rc, err)
	}
	w.in("Urgent : Retour impossible : plugin bouncer (traefik)", w.posted())
	w.in("restart traefik`", w.posted())
}

// La période de la surveillance commence à la publication de la version installée : une issue plus ancienne (écartée
// pour l'installation, puis remise) ne la déclenche pas.
func TestPluginWatch_ThePeriodStartsAtTheInstalledRelease(t *testing.T) {
	w := newInstall(t)
	old := issueAt(444, "open", w.d1+86400, 0, "", "Older problem")
	w.ghIssues[plugRepo] = ghReply{200, []any{old}, "i2"}
	if _, err := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})}).IgnoreIssue("example/bouncer#444", true); err != nil {
		t.Fatal(err)
	}
	w.run("auto")
	w.eq(w.declared("bouncer"), "v1.8.5")
	if _, err := w.make([]M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})}).IgnoreIssue("example/bouncer#444", false); err != nil {
		t.Fatal(err)
	}
	w.later(24*time.Hour, old)
	n := len(w.posts)
	w.run("auto")
	w.eq(len(w.posts), n, w.posted())
}

func TestPluginWatch_NoneAfterARevert(t *testing.T) {
	w, at := installed(t)
	if rc, err := w.revert(yes); rc != 0 || err != nil {
		t.Fatalf("%d %v", rc, err)
	}
	w.later(24*time.Hour, issueAt(500, "open", at+3600, 0, "", "Problem"))
	w.run("auto", M{"window": "22:00-23:00"})
	w.notIn("Plugin Traefik à surveiller", w.posted())
}

func TestRevertPlugin_RefusesBeforeTouchingAnything(t *testing.T) {
	for _, tc := range []struct {
		why     string
		prepare func(w *plugWorld) []M
		want    string
	}{
		{"sans configuration Traefik", func(w *plugWorld) []M { return []M{svc(M{"plugins": "auto"})} }, "fichier de configuration de Traefik introuvable"},
		{"API illisible", func(w *plugWorld) []M {
			w.world.TraefikAPI = nil
			return nil
		}, "API de Traefik ne répond pas"},
		{"montage", func(w *plugWorld) []M {
			w.traefikC().Mounts = nil
			return nil
		}, "fichier absent des dossiers montés"},
		{"forme en ligne", func(w *plugWorld) []M {
			flow := "experimental:\n  plugins:\n    bouncer: { moduleName: github.com/example/bouncer, version: v1.8.5 }\n    geo:\n      moduleName: github.com/example/geo\n      version: v1.2.1\n"
			if err := os.WriteFile(w.cfg, []byte(flow), 0o600); err != nil {
				w.t.Fatal(err)
			}
			return nil
		}, "version écrite en ligne"},
		{"version précédente illisible", func(w *plugWorld) []M {
			s, _ := state.Load(w.statePath)
			s.PluginJournal[len(s.PluginJournal)-1].From = "v1 # x"
			if err := s.Save(); err != nil {
				w.t.Fatal(err)
			}
			return nil
		}, "version précédente illisible"},
	} {
		t.Run(tc.why, func(t *testing.T) {
			w, _ := installed(t)
			services := tc.prepare(w)
			if services == nil {
				services = []M{svc(M{"traefik_config": w.cfg, "plugins": "auto"})}
			}
			before := w.file()
			_, err := w.make(services).RevertPluginCmd("traefik", "bouncer", yes)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("erreur %v, attendu %q", err, tc.want)
			}
			w.eq(w.file(), before)
			w.eq(len(w.world.Restarts), 1)
		})
	}
}
