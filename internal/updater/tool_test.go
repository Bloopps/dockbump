package updater

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/selfupdate"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// toolRig : l'outil en v0.2.0, et une release publiée à l'instant du banc.
type toolRig struct {
	*env
	installed []string
	fail      error
}

func newTool(t *testing.T, mode, latest string) *toolRig {
	r := &toolRig{env: newBase(t)}
	r.tool = &Tool{Current: "v0.2.0", Arch: "amd64", Mode: mode, Cooldown: 3 * day,
		Install: func(tag string) error { r.installed = append(r.installed, tag); return r.fail }}
	r.publish(latest, 0)
	return r
}

func iso(sec int64) string { return time.Unix(sec, 0).UTC().Format("2006-01-02T15:04:05Z") }

// publish : la dernière release ; ses fichiers sont remplacés changed secondes après la publication.
func (r *toolRig) publish(tag string, changed int64) {
	at := r.clock.t
	r.toolRel = ghReply{code: 200, etag: tag + iso(at+changed), body: M{"tag_name": tag, "published_at": iso(at), "assets": []any{
		M{"name": "dockbump-linux-amd64", "updated_at": iso(at + changed)}, M{"name": "SHA256SUMS", "updated_at": iso(at)}}}}
}

func (r *toolRig) pass(apply bool, o ...mk) int {
	r.t.Helper()
	code, err := r.make(nil, o...).Cycle(apply, nil, false)
	if err != nil {
		r.t.Fatal(err)
	}
	return code
}

func (r *toolRig) sent() string {
	var out []string
	for _, p := range r.posts {
		out = append(out, p.content())
	}
	return strings.Join(out, "\n")
}

func TestToolNotifyAnnouncesOnceAndNeverInstalls(t *testing.T) {
	r := newTool(t, "notify", "v0.2.1")
	r.pass(false)
	if len(r.posts) != 0 {
		t.Fatal("check n'envoie rien")
	}
	for range 3 {
		r.pass(true)
		r.clock.days(4)
	}
	if len(r.posts) != 1 || !strings.Contains(r.sent(), "dockbump 0.2.0 → 0.2.1") || !strings.Contains(r.sent(), "sudo dockbump update") {
		t.Fatalf("%d messages : %s", len(r.posts), r.sent())
	}
	if len(r.installed) != 0 {
		t.Fatal("installée sans « auto »")
	}
	r.publish("v0.3.0", 0)
	r.pass(true)
	if len(r.posts) != 2 {
		t.Fatal("la version suivante doit être annoncée")
	}
}

func TestToolAutoWaitsTheDelayThenInstalls(t *testing.T) {
	r := newTool(t, "auto", "v0.2.1")
	r.pass(true)
	r.clock.days(2.9)
	r.pass(true)
	if len(r.installed) != 0 || len(r.posts) != 0 {
		t.Fatalf("avant la fin du délai : %v, %s", r.installed, r.sent())
	}
	r.clock.days(0.2)
	r.pass(false)
	r.pass(true, mk{Dry: true, NoSave: true})
	if len(r.installed) != 0 {
		t.Fatal("check et --dry-run n'installent rien")
	}
	if code := r.pass(true); code != 0 || !slices.Equal(r.installed, []string{"v0.2.1"}) {
		t.Fatalf("code %d, installées : %v", code, r.installed)
	}
	if !strings.Contains(r.sent(), "dockbump : 0.2.0 → 0.2.1") || !strings.Contains(r.sent(), "✅") {
		t.Fatalf("message : %s", r.sent())
	}
}

// Une version mineure avant la 1.0, ou une majeure, peut demander une action : annoncée, jamais installée seule.
func TestToolAutoOnlyInstallsTheSameLine(t *testing.T) {
	for _, c := range []struct {
		cur, latest string
		auto        bool
	}{{"v0.2.0", "v0.3.0", false}, {"v0.2.0", "v1.0.0", false}, {"v1.2.0", "v2.0.0", false}, {"v1.2.0", "v1.3.0", true}, {"v0.2.0", "v0.2.9", true},
		{"v0.2.0", "v0.2.0", false}, {"v0.2.3", "v0.2.1", false}, {"dev", "v0.2.1", false}, {"v0.2.0-3-gabc", "v0.2.1", false}} {
		r := newTool(t, "auto", c.latest)
		r.tool.Current = c.cur
		r.pass(true)
		r.clock.days(5)
		r.pass(true)
		if got := len(r.installed) > 0; got != c.auto {
			t.Errorf("%s → %s : installée = %v", c.cur, c.latest, got)
		}
		if newer := selfupdate.Newer(c.latest, c.cur); newer != (len(r.posts) == 1) {
			t.Errorf("%s → %s : %d messages", c.cur, c.latest, len(r.posts))
		}
	}
}

// Des fichiers remplacés après la publication (dépôt compromis, republication) font repartir le délai.
func TestToolReplacedFilesRestartTheDelay(t *testing.T) {
	r := newTool(t, "auto", "v0.2.1")
	r.pass(true)
	r.publish("v0.2.1", 3*day) // remplacés juste avant la fin du délai, après la lecture en cache
	r.clock.days(3)
	r.state() // le cache dit encore « prêt »
	r.pass(true)
	r.clock.days(1)
	r.pass(true)
	if len(r.installed) != 0 {
		t.Fatal("installée sans attendre le délai des nouveaux fichiers")
	}
	r.clock.days(2.1)
	r.pass(true)
	if len(r.installed) != 1 {
		t.Fatal("le délai des nouveaux fichiers est passé")
	}
}

// state rend le cache de la release « récent » : la relecture juste avant l'installation est la seule à voir le changement.
func (r *toolRig) state() {
	u := r.make(nil)
	u.state.Tool.Fetched = r.clock.t
	if err := u.state.Save(); err != nil {
		r.t.Fatal(err)
	}
}

func TestToolRereadsTheReleaseJustBeforeInstalling(t *testing.T) {
	for name, change := range map[string]func(r *toolRig){
		"retirée":     func(r *toolRig) { r.toolRel = ghReply{code: 404} },
		"remplacée":   func(r *toolRig) { r.publish("v0.2.1", 60) },
		"injoignable": func(r *toolRig) { r.toolRel = ghReply{code: 0} },
	} {
		r := newTool(t, "auto", "v0.2.1")
		r.pass(true)
		r.clock.days(4)
		r.state()
		change(r)
		if code := r.pass(true); code != 0 || len(r.installed) != 0 {
			t.Errorf("%s : code %d, installées %v", name, code, r.installed)
		}
	}
}

func TestToolWindowModesAndOtherBinary(t *testing.T) {
	r := newTool(t, "auto", "v0.2.1")
	r.clock.days(4)
	r.tool.Window = textutil.Window{Set: true, Start: 120, End: 300}
	r.minutes = 600
	r.pass(true)
	if len(r.installed) != 0 {
		t.Fatal("hors de la plage horaire")
	}
	r.minutes = 180
	r.pass(true)
	if len(r.installed) != 1 {
		t.Fatal("dans la plage horaire")
	}
	r = newTool(t, "manual", "v0.2.1")
	r.pass(true)
	if len(r.posts)+len(r.ghCalls) != 0 {
		t.Fatal("manual : rien n'est lu ni annoncé")
	}
	r = newTool(t, "auto", "v0.2.1")
	r.clock.days(4)
	r.tool.Install = nil // lancé d'un autre endroit que le programme installé
	r.pass(true)
	if len(r.posts) != 1 || !strings.Contains(r.sent(), "sudo dockbump update") {
		t.Fatalf("doit seulement annoncer : %s", r.sent())
	}
}

func TestToolInstallFailures(t *testing.T) {
	r := newTool(t, "auto", "v0.2.1")
	r.clock.days(4)
	r.fail = &selfupdate.DownloadError{What: "SHA256SUMS", Err: errors.New("réseau injoignable")}
	if code := r.pass(true); code != 0 || len(r.posts) != 0 {
		t.Fatalf("réseau : code %d, %s", code, r.sent())
	}
	r.fail = errors.New("somme SHA256 différente")
	for range 2 {
		if code := r.pass(true); code != 1 {
			t.Fatalf("refus : code %d", code)
		}
	}
	if len(r.posts) != 1 || !strings.Contains(r.sent(), "somme SHA256") || !strings.Contains(r.sent(), "🚨") {
		t.Fatalf("un seul message d'échec attendu : %s", r.sent())
	}
	if len(r.installed) != 3 {
		t.Fatal("un échec doit être réessayé")
	}
}

func TestToolReadsGithubAtMostEverySixHours(t *testing.T) {
	r := newTool(t, "notify", "v0.2.0")
	for range 12 {
		r.pass(true)
		r.clock.t += 3600
	}
	if len(r.ghCalls) != 2 {
		t.Fatalf("%d lectures en 12 heures", len(r.ghCalls))
	}
}

func TestToolRefusesOddReleases(t *testing.T) {
	good := func() M {
		return M{"tag_name": "v0.2.1", "published_at": iso(1), "assets": []any{M{"name": "a", "updated_at": iso(5)}, M{"name": "SHA256SUMS", "updated_at": iso(2)}}}
	}
	if tag, ready, err := parseToolRelease(good(), "a"); tag != "v0.2.1" || ready != 5 || err != nil {
		t.Fatalf("%s %d %v", tag, ready, err)
	}
	for name, edit := range map[string]func(M){
		"étiquette": func(m M) { m["tag_name"] = "v0.2.1-rc1" }, "pré-version": func(m M) { m["prerelease"] = true }, "brouillon": func(m M) { m["draft"] = true },
		"sans date": func(m M) { delete(m, "published_at") }, "sans fichiers": func(m M) { delete(m, "assets") },
		"fichier sans date": func(m M) { m["assets"].([]any)[0].(M)["updated_at"] = nil }, "sans sommes": func(m M) { m["assets"] = m["assets"].([]any)[:1] },
	} {
		m := good()
		edit(m)
		if _, _, err := parseToolRelease(m, "a"); err == nil {
			t.Errorf("%s : acceptée", name)
		}
	}
	if _, _, err := parseToolRelease([]any{}, "a"); err == nil {
		t.Error("réponse qui n'est pas un objet : acceptée")
	}
}

// Minuteur en observation : check ne promet pas une installation qui ne viendra pas ; un « run » lancé à la main installe, comme pour les images.
func TestToolWhenTheTimerOnlyObserves(t *testing.T) {
	r := newTool(t, "auto", "v0.2.1")
	r.clock.days(4)
	u := r.make(nil)
	u.passage = "check"
	if _, err := u.Cycle(false, nil, false); err != nil {
		t.Fatal(err)
	}
	if n := u.View().New; len(n) != 1 || n[0].Mark != MarkReady || !slices.Contains(n[0].More, "sudo dockbump update") {
		t.Fatalf("vue : %+v", n)
	}
	if _, err := u.Cycle(true, nil, false); err != nil || len(r.installed) != 1 {
		t.Fatalf("run à la main : err %v, installées %v", err, r.installed)
	}
}
