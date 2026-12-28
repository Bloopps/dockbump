package updater

import (
	"errors"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// look : un passage complet de l'outil avec une application à jour, et l'instantané qu'il écrit.
func (r *toolRig) look(apply bool, edit ...func(*Updater)) *page.Snapshot {
	r.t.Helper()
	u := r.mkPage(nil)
	for _, f := range edit {
		f(u)
	}
	if _, err := u.Cycle(apply, nil, false); err != nil {
		r.t.Fatal(err)
	}
	return r.readSnap()
}

func toolLine(s *page.Snapshot) bool {
	for _, a := range s.Apps {
		if a.Name == "dockbump" {
			return true
		}
	}
	return false
}

func TestPageTool_ANewVersionIsALineWithItsCommandAndItsNotes(t *testing.T) {
	r := newTool(t, "notify", "v0.2.1")
	r.clock.t += 7200
	for _, apply := range []bool{false, true} {
		r.voit(r.look(apply), "dockbump", `
			new | 0.2.0 → 0.2.1 | Disponible depuis {depuis 7200}
			! Installer : sudo dockbump update
			Notes : 0.2.1<Bloopps/dockbump/releases/tag/v0.2.1>`)
	}
	r.toolRel = ghReply{code: 500} // GitHub en panne : la version déjà vue reste affichée
	r.clock.days(1)
	if !toolLine(r.look(true)) {
		t.Error("une panne de GitHub efface la nouvelle version")
	}
}

func TestPageTool_NothingWhenThereIsNothingToSay(t *testing.T) {
	for name, c := range map[string][3]string{"à jour": {"notify", "v0.2.0", "v0.2.0"}, "manual": {"manual", "v0.2.0", "v0.2.1"},
		"compilation locale": {"notify", "dev", "v0.2.1"}, "plus ancienne": {"auto", "v0.2.2", "v0.2.1"}} {
		r := newTool(t, c[0], c[2])
		r.tool.Current = c[1]
		if toolLine(r.look(true)) {
			t.Errorf("%s : dockbump ne doit pas être affiché", name)
		}
	}
	r := newTool(t, "notify", "v0.2.1")
	if s := r.look(true); !toolLine(s) || s.Verdict.Title != "Aucune application suivie" {
		t.Errorf("sans application suivie, c'est cela qu'il faut dire d'abord : %s", verdictText(s))
	}
	r.tool.Mode = "manual"
	if toolLine(r.look(true)) {
		t.Error("passé en manual : la version déjà lue ne doit plus être affichée")
	}
}

func TestPageTool_AutoSaysWhenItWillBeInstalledThenThatItIsDone(t *testing.T) {
	r := newTool(t, "auto", "v0.2.1")
	s := r.look(true)
	r.voit(s, "dockbump", `
		auto | 0.2.0 → 0.2.1 | S'installe {dans 259200} · {heure 259200}
		! Installer sans attendre : sudo dockbump update
		Notes : 0.2.1<Bloopps/dockbump/releases/tag/v0.2.1>`)
	if got := planText(s); got != "dockbump 0.2.0 → 0.2.1 dans 259200" {
		t.Errorf("frise : %s", got)
	}
	r.clock.days(3.1)
	r.voit(r.look(false), "dockbump", `
		auto | 0.2.0 → 0.2.1 | S'installe à la prochaine vérification
		! Installer sans attendre : sudo dockbump update
		Notes : 0.2.1<Bloopps/dockbump/releases/tag/v0.2.1>`)
	done := `
		ok | 0.2.0 → 0.2.1 | +Mise à jour faite+ {heure 0}
		Notes : 0.2.1<Bloopps/dockbump/releases/tag/v0.2.1>`
	r.voit(r.look(true), "dockbump", done) // le passage qui installe tourne encore avec l'ancienne version
	r.tool.Current = "v0.2.1"
	r.clock.t += 3600
	if s = r.look(true); !toolLine(s) || s.Verdict.Tone == page.ToneBlue {
		t.Errorf("le passage suivant doit encore dire la mise à jour : %s", verdictText(s))
	}
	r.clock.days(1)
	if toolLine(r.look(true)) {
		t.Error("après 24 h, plus rien à dire")
	}
}

// La page ne promet une installation que si le passage automatique la fera.
func TestPageTool_NeverPromisesAnInstallThatWillNotCome(t *testing.T) {
	byHand := func(name string, s *page.Snapshot) {
		t.Helper()
		if a := appNamed(t, s, "dockbump"); a.Kind != page.KindNew || len(s.Plan) != 0 || a.Sheet.Acts[0].Label != "Installer" {
			t.Errorf("%s : %s", name, dump(a))
		}
	}
	r := newTool(t, "auto", "v0.2.1")
	byHand("minuteur en observation", r.look(false, func(u *Updater) { u.passage = "check" }))
	r.tool.Install = nil
	byHand("autre programme", r.look(true))
	r = newTool(t, "auto", "v0.3.0")
	s := r.look(true)
	byHand("autre lignée", s)
	r.voit(s, "dockbump", `
		new | 0.2.0 → 0.3.0 | Disponible depuis {depuis 0}
		! Installer : sudo dockbump update
		Notes : 0.3.0<Bloopps/dockbump/releases/tag/v0.3.0>, à lire avant d'installer`)
	r = newTool(t, "auto", "v0.2.1")
	open := (time.Unix(r.clock.t, 0).Hour() + 2) % 24 // la plage s'ouvre dans deux heures environ, l'heure de fin du délai est dehors
	r.tool.Window = textutil.Window{Set: true, Start: open * 60, End: open*60 + 30}
	if p := r.look(true).Plan; len(p) != 1 || p[0].At <= r.clock.t+3*day || time.Unix(p[0].At, 0).Hour() != open {
		t.Errorf("fenêtre horaire : %+v", p)
	}
}

func TestPageTool_ARefusedInstallIsAProblem(t *testing.T) {
	r := newTool(t, "auto", "v0.2.1")
	r.clock.days(4)
	r.fail = errors.New("somme SHA256 différente")
	u := r.mkPage(nil)
	b := func(apply bool) *page.Snapshot {
		if _, err := u.Cycle(apply, nil, false); err != nil {
			t.Fatal(err)
		}
		return r.readSnap()
	}
	r.voit(b(true), "dockbump", `
		fail | 0.2.0 → 0.2.1 | !Échec! : 0.2.1 non installée
		! Réessayer : sudo dockbump update
		Problème : !somme SHA256 différente!
		Notes : 0.2.1<Bloopps/dockbump/releases/tag/v0.2.1>`)
	if a := appNamed(t, b(false), "dockbump"); a.Kind != page.KindAuto {
		t.Errorf("l'échec est celui du passage qui l'a subi : %s", a.Kind)
	}
}

// La réponse en tête de page tient compte de dockbump, à côté des applications.
func TestPageTool_TheHeadlineCountsIt(t *testing.T) {
	quiet := func(t *testing.T) (*env, *Updater) { return quietSetup(t, nil) }
	pending := func(t *testing.T) (*env, *Updater) { return pendingSetup(t, nil) }
	for want, setup := range map[string]func(*testing.T) (*env, *Updater){
		"blue | Nouvelle version de dockbump": quiet, "blue | 2 applications à mettre à jour": pending} {
		b, u := setup(t)
		(&toolRig{env: b}).publish("v0.2.1", 0)
		u.tool = &Tool{Current: "v0.2.0", Arch: "amd64", Mode: "notify"}
		b.eq(verdictText(b.snap(u, true)), want)
	}
}

// Une pile qui porte le nom de l'outil garde sa ligne : celle de l'outil s'appelle autrement.
func TestPageTool_AStackMayHaveTheSameName(t *testing.T) {
	r := newTool(t, "notify", "v0.2.1")
	c := &composer{u: r.mkPage(nil)}
	r.look(true)
	c.u.state.Tool = &state.ToolRelease{Tag: "v0.2.1"}
	if a := c.tool([]*pageApp{{name: "dockbump"}}); a == nil || a.out.Name != "dockbump (cet outil)" {
		t.Errorf("%+v", a)
	}
}
