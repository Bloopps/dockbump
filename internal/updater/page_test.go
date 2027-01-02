package updater

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/state"
)

// Les tests de l'instantané partent du faux monde : jamais de vrai Docker, GitHub ni systemd. Les données sont neutres
// (exemple.fr, example.org, /stack/…).

func (b *env) pageDir() string { return filepath.Join(b.tmp, "state", page.Dir) }

// mkPage : comme make, avec l'instantané écrit dans le dossier de test.
func (b *env) mkPage(services []M, o ...mk) *Updater {
	var opt mk
	if len(o) > 0 {
		opt = o[0]
	}
	opt.PageDir = b.pageDir()
	return b.make(services, opt)
}

// snap fait un passage complet et lit l'instantané qu'il a écrit.
func (b *env) snap(u *Updater, apply bool) *page.Snapshot {
	b.t.Helper()
	b.cycle(u, apply)
	return b.readSnap()
}

func (b *env) readSnap() *page.Snapshot {
	b.t.Helper()
	s, err := page.Read(b.pageDir())
	if err != nil {
		b.t.Fatalf("instantané illisible : %v\n%s", err, b.logtext())
	}
	for _, a := range s.Apps { // des mots qui ouvrent la liste des failles ont toujours une liste à ouvrir
		all := a.Say
		var rows []page.Row
		if a.Sheet != nil {
			rows = a.Sheet.Rows
			for _, i := range a.Sheet.Items {
				rows, all = append(slices.Clone(rows), i.Rows...), append(slices.Clone(all), i.Say...)
				if flawText(i.Say)+flawText(i.Halt) != "" && !hasVulns(i.Rows) {
					b.t.Errorf("%s, %s : « %s » n'ouvre rien", a.Name, i.Name, flawText(i.Say))
				}
			}
		}
		if flawText(all)+flawText(a.Halt) != "" && !hasVulns(rows) {
			b.t.Errorf("%s : « %s » n'ouvre rien", a.Name, flawText(all))
		}
	}
	return s
}

func hasVulns(rows []page.Row) bool {
	return slices.ContainsFunc(rows, func(r page.Row) bool { return r.Vulns != nil })
}

// flawText : les mots d'une phrase qui ouvrent la liste des failles.
func flawText(say [][]page.Part) string {
	var out []string
	for _, f := range say {
		for _, p := range f {
			if p.Flaws {
				out = append(out, p.T)
			}
		}
	}
	return strings.Join(out, "")
}

func appNamed(t *testing.T, s *page.Snapshot, name string) page.App {
	t.Helper()
	for _, a := range s.Apps {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("application %q absente : %v", name, appNames(s))
	return page.App{}
}

func appNames(s *page.Snapshot) []string {
	var out []string
	for _, a := range s.Apps {
		out = append(out, a.Name)
	}
	return out
}

// vue écrit une ligne de la page et sa fiche en texte : ce que la page montrera, comparable d'un coup d'œil.
//
//	new | 1.0.0 → 1.1.0 | Disponible depuis {depuis 0}
//	* new app | 1.0.0 → 1.1.0          (service ou plugin)
//	  Tag : [1] → [2]
//	  Dépôt : $sudo dockbump edit$ puis Réglages avancés
//	= cache 7.0.1 [7]                  (rien à dire)
//
// Les heures sont données en secondes par rapport à la fin du passage.
func vue(s *page.Snapshot, a page.App) string {
	var sb strings.Builder
	head := a.Kind + " | " + verText(a.Ver)
	if a.Tag != "" {
		head += " [" + a.Tag + "]"
	}
	if len(a.Say) > 0 {
		head += " | " + sayText(s.End, a.Say)
	}
	sb.WriteString(head + "\n")
	rows := func(pad string, list []page.Row) {
		for _, r := range list {
			t := partsAt(s.End, r.Parts)
			switch {
			case r.Vulns != nil:
				t = vulnsText(r.Vulns)
			case r.Issues != nil:
				var l []string
				for _, i := range r.Issues {
					l = append(l, fmt.Sprintf("#%d %s <%s>%s", i.N, i.Title, i.URL, map[bool]string{true: " corrigé après " + i.After}[i.After != ""]))
				}
				t = strings.Join(l, " ; ")
			case r.Hist != nil:
				var l []string
				for _, h := range r.Hist {
					l = append(l, h.Text)
				}
				t = strings.Join(l, " ; ")
			}
			sb.WriteString(pad + strings.TrimSpace(r.Label+" : "+t) + "\n")
		}
	}
	if d := a.Sheet; d != nil {
		for _, i := range d.Items {
			t := "* " + i.Kind + " " + i.Name + " | " + verText(i.Ver)
			if len(i.Say) > 0 {
				t += " | " + sayText(s.End, i.Say)
			}
			sb.WriteString(t + "\n")
			rows("  ", i.Rows)
		}
		rows("", d.Rows)
		for _, r := range d.Rest {
			t := "= " + r.Name + " " + r.Ver
			if r.Tag != "" {
				t += " [" + r.Tag + "]"
			}
			sb.WriteString(t + "\n")
		}
	}
	return sb.String()
}

func verText(v page.Ver) string {
	switch {
	case v.Img:
		return "nouvelle image"
	case v.To != "":
		return v.From + " → " + v.To
	}
	return v.Cur
}

func sayText(end int64, say [][]page.Part) string {
	var l []string
	for _, f := range say {
		l = append(l, partsAt(end, f))
	}
	return strings.Join(l, " · ")
}

func partsAt(end int64, parts []page.Part) string {
	mark := map[string][2]string{page.PartTag: {"[", "]"}, page.PartRed: {"!", "!"}, page.PartAmber: {"~", "~"}, page.PartGreen: {"+", "+"}, page.PartCmd: {"$", "$"}}
	var sb strings.Builder
	for _, p := range parts {
		switch p.K {
		case page.PartIn:
			fmt.Fprintf(&sb, "{dans %d}", p.At-end)
		case page.PartSince:
			fmt.Fprintf(&sb, "{depuis %d}", end-p.At)
		case page.PartClock:
			fmt.Fprintf(&sb, "{heure %d}", p.At-end)
		case page.PartBreak:
			sb.WriteString(" / ")
		case page.PartLink:
			sb.WriteString(p.T + "<" + strings.TrimPrefix(p.URL, "https://github.com/") + ">")
		default:
			m := mark[p.K]
			sb.WriteString(m[0] + p.T + m[1])
		}
	}
	return sb.String()
}

func vulnsText(v *page.Vulns) string {
	var l []string
	for _, g := range v.Groups {
		t := orDefault(g.Version, "?") + " :"
		for _, i := range g.Items {
			t += " " + i.Sev + "/" + orDefault(i.GHSA, i.CVE)
		}
		if len(g.Cited) > 0 {
			t += " cités " + strings.Join(g.Cited, " ")
		}
		l = append(l, t)
	}
	t := strings.Join(l, " ; ")
	if v.Of != "" {
		t = "(" + v.Of + ") " + t
	}
	return t
}

// voit : la ligne et la fiche de l'application, exactement (lignes sans le retrait commun du test).
func (b *env) voit(s *page.Snapshot, name, want string) page.App {
	b.t.Helper()
	a := appNamed(b.t, s, name)
	var l []string
	for _, line := range strings.Split(strings.Trim(want, "\n\t"), "\n") {
		l = append(l, strings.TrimLeft(line, "\t"))
	}
	if got, want := strings.TrimSpace(vue(s, a)), strings.TrimSpace(strings.Join(l, "\n")); got != want {
		b.t.Errorf("%s :\n--- obtenu\n%s\n--- attendu\n%s", name, got, want)
	}
	return a
}

func verdictText(s *page.Snapshot) string {
	t := s.Verdict.Tone + " | " + s.Verdict.Title
	if len(s.Verdict.Parts) > 0 {
		t += " | " + partsAt(s.End, s.Verdict.Parts)
	}
	return t
}

// planText : les installations prévues : « nom de → à dans N s », « ! » devant un correctif de sécurité.
func planText(s *page.Snapshot) string {
	var l []string
	for _, e := range s.Plan {
		l = append(l, fmt.Sprintf("%s%s %s dans %d", map[bool]string{true: "!"}[e.Sec], e.Name, verText(e.Ver), e.At-s.End))
	}
	return strings.Join(l, " ; ")
}

func rowOf(t *testing.T, a page.App, label string) page.Row {
	t.Helper()
	if a.Sheet != nil {
		list := slices.Clone(a.Sheet.Rows)
		for _, i := range a.Sheet.Items {
			list = append(list, i.Rows...)
		}
		for _, r := range list {
			if r.Label == label {
				return r
			}
		}
	}
	t.Fatalf("ligne %q absente : %s", label, dump(a))
	return page.Row{}
}

func dump(v any) string {
	data, _ := json.MarshalIndent(v, "", "  ")
	return string(data)
}

// pendingSetup : traefik en 3.6.2, image 3.6.3 au registre (nouvelle, jamais vue), mode notify.
func pendingSetup(t *testing.T, kw M) (*env, *Updater) {
	t.Helper()
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	b.newRemote(2)
	b.world.DigestVersions[dg(2)] = "3.6.3"
	b.vers = map[string]string{"traefik:v3.6@" + dg(1): "3.6.2", "traefik:v3.6@" + dg(2): "3.6.3"}
	k := M{"mode": "notify"}
	for key, v := range kw {
		k[key] = v
	}
	return b, b.mkPage([]M{svc(k)})
}

func TestPage_AWaitingUpdateShowsItsMoveAndTheTimeItWillBeReady(t *testing.T) {
	b, u := pendingSetup(t, M{"mode": "auto", "advisories": []string{"example/traefik"}})
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	s := b.snap(u, false)
	b.eq(s.Schema, page.Schema)
	b.eq(s.Cmd, "check")
	b.eq(s.Exit, 0)
	a := b.voit(s, "traefik", `
		auto | 3.6.2 → 3.6.3 | S'installe {dans 259200} · {heure 259200}
		Tag : [v3.6]`)
	b.eq(sayText(s.End, a.Halt), "Installation suspendue", "outil arrêté : plus de décompte")
	b.eq(planText(s), "traefik 3.6.2 → 3.6.3 dans 259200", "première observation + délai de 3 jours")
	b.eq(verdictText(s), "green | Rien à faire | Prochaine installation {dans 259200}")
	b.eq(s.Verdict.Count, 0)
}

// quietSetup : traefik à jour en 3.6.2, dépôt écrit dans la configuration (rien à régler), aucun avis ni release.
func quietSetup(t *testing.T, kw M) (*env, *Updater) {
	t.Helper()
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	b.world.Registry["traefik:v3.6"] = manifest(1)
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	k := M{"mode": "notify", "advisories": []string{"example/traefik"}}
	for key, v := range kw {
		k[key] = v
	}
	return b, b.mkPage([]M{svc(k)})
}

func TestPage_AnUpToDateAppShowsItsVersionAndItsTagOnly(t *testing.T) {
	b, u := quietSetup(t, nil)
	s := b.snap(u, false)
	a := b.voit(s, "traefik", `
		ok | 3.6.2 [v3.6]`)
	b.ok(a.Sheet == nil, "le tag se lit sur la ligne : pas de fiche à ouvrir pour lui seul")
	b.eq(a.Sig, "ok", "à jour : rien de nouveau à signaler, même d'une version à l'autre")
	b.eq(verdictText(s), "green | Tout est à jour")
}

// En notify ou manual rien n'est programmé : ni décompte, ni installation prévue ; la version est disponible dès qu'elle est vue.
func TestPage_WithoutAutoANewVersionIsAvailableAtOnceWithoutACountdown(t *testing.T) {
	for _, mode := range []string{"notify", "manual"} {
		b, u := pendingSetup(t, M{"mode": mode, "advisories": []string{"example/traefik"}})
		b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
		for _, since := range []string{"0", "345600"} { // tout de suite, puis bien après le délai : la même chose
			s := b.snap(u, false)
			b.voit(s, "traefik", `
				new | 3.6.2 → 3.6.3 | Disponible depuis {depuis `+since+`}
				Tag : [v3.6]`)
			b.eq(planText(s), "", "rien n'est programmé")
			b.eq(verdictText(s), "blue | 1 application à mettre à jour")
			b.eq(s.Verdict.Count, 1)
			b.clock.days(4)
		}
	}
}

// Dans une même application, l'installation à venir (auto) passe avant ce qui est seulement disponible.
func TestPage_AnUpcomingInstallIsNeverHiddenByAnAvailableVersion(t *testing.T) {
	b := newBase(t)
	b.gh["example/app"] = ghReply{200, []any{}, "e"}
	for _, n := range []string{"web", "api"} {
		b.world.Add(n, "/stack/app", n, "example.org/"+n+":1", 1, fakeworld.WithVersion("1.0.0"))
		b.world.Registry["example.org/"+n+":1"] = manifest(2)
	}
	adv := []string{"example/app"}
	u := b.mkPage([]M{svcN("app/web", "/stack/app", "web", M{"mode": "notify", "stack": "app", "advisories": adv}), svcN("app/api", "/stack/app", "api", M{"mode": "auto", "stack": "app", "advisories": adv})})
	s := b.snap(u, false)
	b.eq(planText(s), "api nouvelle image dans 259200", "l'installation à venir est annoncée, avec le nom du service")
	b.voit(s, "app", `
		new |  | 2 services · le premier s'installe {dans 259200}
		* new web | nouvelle image | Disponible depuis {depuis 0}
		  Tag : [1]
		  Version : non indiquée par l'image
		  Mode : Prévenir
		* auto api | nouvelle image | S'installe {dans 259200} · {heure 259200}
		  Tag : [1]
		  Version : non indiquée par l'image`)
}

// Prête : le délai est écoulé, l'installation automatique attend un passage run ; la colonne dit « prête depuis ».
func TestPage_AReadyUpdateIsReadyAtItsReadyTimeWithAnInstallCommand(t *testing.T) {
	b, u := pendingSetup(t, M{"mode": "auto", "advisories": []string{"example/traefik"}})
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	b.cycle(u, false)
	b.clock.days(4)
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		auto | 3.6.2 → 3.6.3 | S'installe à la prochaine vérification
		Tag : [v3.6]`)
	b.eq(planText(s), "", "heure de la prochaine vérification inconnue : rien d'annoncé")

	// heure du prochain passage connue : c'est elle qui compte
	b.world.Systemctl = fmt.Sprintf("ActiveState=active\nNextElapseUSecRealtime=@%d\n", b.clock.t+1800)
	s = b.snap(u, false)
	b.eq(planText(s), "traefik 3.6.2 → 3.6.3 dans 1800")
	b.eq(sayText(s.End, appNamed(t, s, "traefik").Say), "S'installe {dans 1800} · {heure 1800}")
}

func TestPage_ASecurityFixShortensTheReadyTimeAndNamesTheFailles(t *testing.T) {
	b := newSec(t)
	b.vers = map[string]string{"traefik:v3.6@" + dg(2): "3.6.3", "traefik:v3.6@" + dg(1): "3.6.2"}
	u := b.mkSec(M{"mode": "auto"}, mk{PageDir: b.pageDir()})
	s := b.snap(u, true)
	a := b.voit(s, "traefik", `
		grave | 3.6.2 → 3.6.3 | Corrige !1 faille grave! · {dans 21600}
		Tag : [v3.6]
		Installation : {dans 21600}, {heure 21600}
		Corrigée : 3.6.3 : high/GHSA-2222-3333-4444`)
	b.eq(rowOf(t, a, "Installation").Plan, true, "outil arrêté : cette ligne disparaît")
	b.eq(sayText(s.End, a.Halt), "Corrige !1 faille grave! · installation suspendue")
	b.eq(planText(s), "!traefik 3.6.2 → 3.6.3 dans 21600", "délai de sécurité (6 h) au lieu de 3 jours")
	b.eq(verdictText(s), "sec | 1 correctif de sécurité | S'installe {dans 21600}")
	it := rowOf(t, a, "Corrigée").Vulns.Groups[0].Items[0]
	b.eq(it.URL, "https://github.com/traefik/traefik/security/advisories/GHSA-2222-3333-4444")
	b.eq(it.CVE, "CVE-2026-12345")
	b.eq(it.CVEURL, "https://www.cve.org/CVERecord?id=CVE-2026-12345")
	b.eq(it.Title, "Contournement d'authentification")

	// six heures plus tard, installée : la page dit combien de failles sont corrigées
	b.clock.days(0.3)
	s = b.snap(u, true)
	b.eq(sayText(s.End, appNamed(t, s, "traefik").Say), "+1 faille corrigée+ {heure 0}", dump(appNamed(t, s, "traefik")))
}

// ── faite, échec, retour ────────────────────────────────────────────────────

// pageJ : comme newJ (3.6.2 → 3.6.3 sans délai), avec l'instantané.
func pageJ(t *testing.T, settings M, kw M) (*env, *Updater) {
	t.Helper()
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	b.newRemote(2)
	b.world.DigestVersions[dg(2)] = "3.6.3"
	b.vers = map[string]string{"traefik:v3.6@" + dg(1): "3.6.2", "traefik:v3.6@" + dg(2): "3.6.3"}
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	s := M{"default_cooldown": "0"}
	for k, v := range settings {
		s[k] = v
	}
	k := M{"advisories": []string{"example/traefik"}}
	for key, v := range kw {
		k[key] = v
	}
	return b, b.make([]M{svc(k)}, mk{Settings: s, PageDir: b.pageDir()})
}

func TestPage_ADoneUpdateShowsFor24HoursWithARevertCommand(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	s := b.snap(u, true)
	b.eq(s.Cmd, "run")
	b.voit(s, "traefik", `
		ok | 3.6.2 → 3.6.3 | +Mise à jour faite+ {heure 0}
		Tag : [v3.6]
		Revenir : à la 3.6.2 : $sudo dockbump revert traefik$`)

	// 23 h plus tard : toujours « faite » ; au-delà de 24 h : un état ordinaire, l'historique reste
	b.clock.days(23.0 / 24)
	s = b.snap(u, false)
	b.ok(strings.HasPrefix(sayText(s.End, appNamed(t, s, "traefik").Say), "+Mise à jour faite+"))
	b.clock.days(2.0 / 24)
	b.voit(b.snap(u, false), "traefik", `
		ok | 3.6.3 [v3.6]
		Historique : 3.6.2 → 3.6.3`)
}

// Elle disparaît plus tôt quand l'application change encore : retour, ou image changée hors de l'outil.
func TestPage_ADoneUpdateDisappearsWhenTheAppChangesAgain(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	b.cycle(u, true)
	rc, err := u.RevertCmd([]string{"traefik"}, func(string) bool { return true })
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	b.voit(b.snap(u, false), "traefik", `
		ok | 3.6.2 [v3.6]
		Non retenue : 3.6.3, dockbump attend la suivante
		Historique : retour à 3.6.2 ; 3.6.2 → 3.6.3`)
}

func TestPage_AFailedUpdateIsAFailureWithItsReasonAndTheWayBack(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	b.world.FailUp[id(2)] = true
	s := b.snap(u, true)
	reason := partsAt(s.End, rowOf(t, appNamed(t, s, "traefik"), "Problème").Parts)
	b.ok(len(reason) > 10 && strings.HasPrefix(reason, "!"), "la raison de l'échec, en rouge : "+reason)
	want := `
		fail | 3.6.2 → 3.6.3 | !Échec! : 3.6.3 ne repart pas
		Tag : [v3.6]
		Problème : ` + reason + `
		Revenir : à la 3.6.2 : $sudo dockbump revert traefik$
		Journal : $sudo docker logs --tail 50 traefik$`
	b.voit(s, "traefik", want)
	b.eq(verdictText(s), "red | 1 mise à jour a échoué")
	b.eq(s.Verdict.Count, 1)

	// le passage suivant ne l'efface pas : le journal dit toujours « échec », même si l'étiquette est à jour
	b.world.FailUp[id(2)] = false
	b.clock.days(1)
	b.voit(b.snap(u, false), "traefik", want)
}

// L'échec n'a rien modifié (tirage refusé) : c'est un échec, mais « Revenir » n'existe pas.
func TestPage_AnIntactFailureOffersNoRevert(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	b.world.FailPull[dg(2)] = true
	for _, apply := range []bool{true, false} { // au passage de l'échec, puis au suivant : la même chose
		s := b.snap(u, apply)
		reason := partsAt(s.End, rowOf(t, appNamed(t, s, "traefik"), "Problème").Parts)
		b.voit(s, "traefik", `
			fail | 3.6.2 → 3.6.3 | !Échec! : 3.6.3 non installée
			Tag : [v3.6]
			Problème : `+reason+`
			En place : 3.6.2, inchangée
			Installation : nouvel essai à la prochaine vérification
			Réessayer : $sudo dockbump now traefik --yes$`)
	}
	// une autre version est sortie depuis : elle est dite, ce n'est plus un nouvel essai
	b.newRemote(3)
	b.world.DigestVersions[dg(3)], b.vers["traefik:v3.6@"+dg(3)] = "3.6.4", "3.6.4"
	b.clock.days(0.1)
	s := b.snap(u, false)
	a := appNamed(t, s, "traefik")
	b.eq(partsAt(s.End, rowOf(t, a, "Disponible").Parts), "3.6.4", dump(a))
	b.notIn("Réessayer", dump(a))
	b.newRemote(2)
	b.clock.days(0.1)
	b.cycle(u, false)

	// et « Réessayer » installe vraiment
	b.world.FailPull[dg(2)] = false
	rc, err := u.NowCmd([]string{"traefik"}, true)
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	b.eq(appNamed(t, b.snap(u, false), "traefik").Kind, page.KindOK)
}

// ── pause, arrêt, à régler ──────────────────────────────────────────────────

func TestPage_AHeldAppShowsPause(t *testing.T) {
	b, u := quietSetup(t, nil)
	b.hold(u, true, "traefik")
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		hold |  | En pause`)
	b.eq(verdictText(s), "green | Rien à mettre à jour | Suivi incomplet pour 1 application")
}

func TestPage_AStoppedAppIsNotWatchedAndHasNoDetail(t *testing.T) {
	b, u := quietSetup(t, nil)
	b.world.Containers[fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"}].Status = "exited"
	s := b.snap(u, false)
	b.eq(len(s.Apps), 0, "arrêtée volontairement : rien à en dire")
	b.eq(*s.Off, page.Off{Sum: "1 application", Items: []page.OffItem{{Name: "traefik", Why: "Application arrêtée"}}})
	b.eq(verdictText(s), "amber | Aucune application suivie")
}

func TestPage_ThingsToSortOutShowTheirShortReasonAndTheRightCommand(t *testing.T) {
	// image privée ; sans dossier d'identifiants connu, la commande n'est pas devinée
	for dir, cmd := range map[string]string{"": "", "/var/lib/dockbump/docker": `
			Accès : jeton en lecture seule : $sudo dockbump login docker.io$`} {
		b := newBase(t)
		b.traefik()
		b.world.FailRegistry["traefik:v3.6"] = true
		b.absent = map[string]bool{"traefik:v3.6": true}
		u := b.make([]M{svc(nil)}, mk{Tool: "regctl", PageDir: b.pageDir(), DockerConfig: dir})
		b.voit(b.snap(u, false), "traefik", `
			part |  | Aucun suivi : jeton d'accès à ajouter
			Tag : [v3.6]
			Image : privée sur docker.io`+cmd)
	}
}

// Un service sans conteneur : la page dit comment le recréer.
func TestPage_AMissingContainerSaysHowToRecreateIt(t *testing.T) {
	b, u := quietSetup(t, nil)
	delete(b.world.Containers, fakeworld.Key{Dir: "/stack/traefik", Service: "traefik"})
	b.voit(b.snap(u, false), "traefik", `
		part |  | Vérification impossible · conteneur absent
		Recréer : $sudo docker compose --project-directory /stack/traefik up -d traefik$`)

	// autre erreur : son texte
	b, u = quietSetup(t, nil)
	b.world.FailRegistry["traefik:v3.6"] = true
	s := b.snap(u, false)
	a := appNamed(t, s, "traefik")
	b.eq(sayText(s.End, a.Say), "Vérification impossible")
	b.eq(rowOf(t, a, "Problème").Parts[0].K, page.PartRed)
}

// Dans une application de plusieurs services, le menu de `edit` passe par le service.
func TestPage_ThePathInTheMenuGoesThroughTheServiceWhenThereAreSeveral(t *testing.T) {
	b, _ := multiSetup(t)
	u := b.mkPage([]M{svcN("web/app", "/stack/web", "app", M{"mode": "notify", "stack": "web", "advisories": []string{"example/web"}}),
		svcN("web/cache", "/stack/web", "cache", M{"mode": "notify", "stack": "web"})})
	s := b.snap(u, false)
	b.eq(partsAt(s.End, rowOf(t, appNamed(t, s, "web"), "Dépôt").Parts), "$sudo dockbump edit$ puis Services › cache › Réglages avancés › Dépôt GitHub")
}

func TestPage_ARepoToConfirmOrGiveIsAFixWithTheEditLine(t *testing.T) {
	// aucun dépôt trouvé
	b, u := quietSetup(t, M{"advisories": []string(nil)})
	b.voit(b.snap(u, false), "traefik", `
		part | 3.6.2 | Failles non suivies : dépôt à indiquer
		Tag : [v3.6]
		Dépôt : $sudo dockbump edit$ puis Réglages avancés › Dépôt GitHub`)

	// dépôt deviné
	r := u.state.Repos["traefik"]
	r.Repo, r.Level, r.Source = "example/traefik", "probable", "description"
	b.clock.days(0.01)
	b.voit(b.snap(u, false), "traefik", `
		part | 3.6.2 | Dépôt à confirmer
		Tag : [v3.6]
		Deviné : example/traefik
		Confirmer : $sudo dockbump edit$ puis Réglages avancés › Dépôt GitHub`)

	// dépôt ambigu, avec une faille qui est peut-être celle d'un autre projet : à confirmer, jamais une alerte
	r.Others = []string{"example/other"}
	const ambiguous = `
		Possibles : example/traefik / example/other
		Choisir : $sudo dockbump edit$ puis Réglages avancés › Dépôt GitHub`
	b.voit(b.snap(u, false), "traefik", `
		part | 3.6.2 | Dépôt à confirmer
		Tag : [v3.6]`+ambiguous)
	b.gh["example/traefik"] = ghReply{200, []any{b.adv(advGHSA(ghsaA), advSev("critical"), advRange("< 3.6.3"))}, "e2"}
	b.clock.days(0.1)
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		ask | 3.6.2 | Faille à confirmer : deux dépôts possibles
		Tag : [v3.6]
		Faille : (example/traefik) 3.6.3 : critical/`+ghsaA+ambiguous)
	b.eq(flawText(appNamed(t, s, "traefik").Say), "Faille à confirmer")
	b.eq(verdictText(s), "green | Rien à mettre à jour | Suivi incomplet pour 1 application")
}

// ── failles ─────────────────────────────────────────────────────────────────

// La page ne filtre ni par date (AdvisoryLookback) ni par gravité : un vieil avis faible qui touche la version en cours
// reste affiché, même sans nouvelle image.
func TestPage_VulnerabilitiesAreNotFilteredByLookbackOrSeverity(t *testing.T) {
	b, u := quietSetup(t, nil)
	b.gh["example/traefik"] = ghReply{200, []any{b.adv(advGHSA(ghsaA), advSev("low"), advHours(24*400), advRange("< 3.6.3"))}, "e"}
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		sec | 3.6.2 | 1 faille faible · image corrigée à venir
		Tag : [v3.6]
		À faire : rien, l'image 3.6.3 n'est pas encore publiée
		Faille : 3.6.3 : low/`+ghsaA)
	b.eq(verdictText(s), "sec | 1 faille en attente de correctif | Rien à installer pour l'instant")
	b.eq(s.Verdict.Count, 0, "rien à faire")
}

// Rangement par version qui corrige (la plus ancienne d'abord) : celle de la release dont les notes citent l'avis, à
// défaut la première version corrigée de l'avis. Base globale pour les identifiants cités sans avis du dépôt ; un
// avis introuvable est « non publié ». Le compte de la ligne compte tout.
func TestPage_VulnerabilitiesAreGroupedByTheVersionThatFixesThem(t *testing.T) {
	b, u := pendingSetup(t, M{"advisories": []string{"example/traefik"}, "release_notes": true})
	b.vers["traefik:v3.6@"+dg(2)] = "3.6.5"
	b.world.DigestVersions[dg(2)] = "3.6.5"
	late := b.adv(advGHSA(ghsaC), advSev("medium"), advRange("< 3.6.4"), advSummary("Avis du dépôt"), advCVE("CVE-2026-3333"))
	late["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "< 3.6.4", "patched_versions": "3.6.4"}}
	b.gh["example/traefik"] = ghReply{200, []any{late}, "e"}
	// l'avis du dépôt n'est cité par aucune release : sa première version corrigée (3.6.4) le range
	b.releasesOf("example/traefik", "r",
		release(b.clock, "v3.6.5", "Divers"),
		release(b.clock, "v3.6.4", "Rien"),
		release(b.clock, "v3.6.3", "Corrige "+ghsaA+" et "+ghsaB+" et CVE-2026-9999"))
	b.ghGlobal[ghsaA] = ghReply{200, globalAdv(ghsaA, "CVE-2026-1111", "high", "Titre global", "github.com/example/lib/v2", "3.6.3"), "g"}
	s := b.snap(u, false)
	a := appNamed(t, s, "traefik")
	b.eq(a.Kind, page.KindGrave)
	b.eq(sayText(s.End, a.Say), "Corrige 4 failles, !dont 1 grave! · depuis {depuis 0}", dump(a))
	g := rowOf(t, a, "Corrigées").Vulns.Groups
	b.eq(len(g), 2, dump(g))
	b.eq(g[1].Version, "3.6.4", "de la plus ancienne à la plus récente")
	b.eq(g[1].Items[0].GHSA, ghsaC)
	b.eq(g[1].Items[0].URL, "https://github.com/example/traefik/security/advisories/"+ghsaC, "avis du dépôt : page du dépôt")
	b.eq(g[1].Notes, "https://github.com/example/traefik/releases/tag/v3.6.4")
	b.eq(g[0].Version, "3.6.3")
	b.eq(g[0].Notes, "https://github.com/example/traefik/releases/tag/v3.6.3")
	b.eq(len(g[0].Items), 1)
	b.eq(g[0].Items[0].Sev, "high")
	b.eq(g[0].Items[0].GHSA, ghsaA)
	b.eq(g[0].Items[0].URL, "https://github.com/advisories/"+ghsaA, "base globale : page globale de l'avis")
	b.eq(g[0].Items[0].Dep, "lib", "dépendance : paquet autre que le projet")
	b.eq(g[0].Items[0].CVEURL, "https://www.cve.org/CVERecord?id=CVE-2026-1111")
	b.eq(g[0].Cited, []string{"CVE-2026-9999", ghsaB}, "cités dans les notes, sans avis lisible")
}

func TestPage_AdvisoriesWithoutAFixingReleaseGoLastInTheUnknownVersionGroup(t *testing.T) {
	b, u := quietSetup(t, nil)
	adv := b.adv(advGHSA(ghsaA), advRange("< 9.0.0"))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "< 9.0.0", "patched_versions": nil}}
	b.gh["example/traefik"] = ghReply{200, []any{adv, b.adv(advGHSA(ghsaB), advRange("< 3.6.3"))}, "e"}
	g := rowOf(t, appNamed(t, b.snap(u, false), "traefik"), "Failles").Vulns.Groups
	b.eq(len(g), 2)
	b.eq(g[0].Version, "3.6.3")
	b.eq(g[1].Version, "")
	b.eq(g[1].Notes, "")
}

// Un titre d'avis piégé reste inerte : nettoyé, borné, et jamais utilisé pour construire un lien.
func TestPage_ATrapAdvisoryTextStaysInert(t *testing.T) {
	b, u := quietSetup(t, nil)
	trap := "<img src=x onerror=alert(1)>\x1b[31m\x00" + strings.Repeat("é", 500)
	adv := b.adv(advGHSA(ghsaA), advRange("< 3.6.3"), advSummary(trap))
	adv["html_url"] = "javascript:alert(1)"
	b.gh["example/traefik"] = ghReply{200, []any{adv}, "e"}
	a := appNamed(t, b.snap(u, false), "traefik")
	it := rowOf(t, a, "Faille").Vulns.Groups[0].Items[0]
	b.ok(utf8.RuneCountInString(it.Title) <= 200, "borné à 200 caractères")
	b.ok(!strings.ContainsAny(it.Title, "\x00\x1b"), "sans caractères de contrôle")
	b.eq(it.URL, "https://github.com/example/traefik/security/advisories/"+ghsaA)
	data, err := os.ReadFile(filepath.Join(b.pageDir(), page.File))
	b.eq(err, nil)
	b.notIn("javascript:", string(data))
}

// ── tag à changer, majeure ────────────────────────────────────────────

func twPage(t *testing.T, tag, version string, bodies map[string]string, tags ...string) (*env, *Updater) {
	t.Helper()
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:"+tag, 1, fakeworld.WithVersion(version))
	b.world.Registry["traefik:"+tag] = manifest(1)
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	rels := make([]M, len(tags))
	for i, tg := range tags {
		rels[i] = release(b.clock, tg, bodies[tg])
	}
	b.releasesOf("example/traefik", "r", rels...)
	return b, b.mkPage([]M{svc(M{"mode": "notify", "advisories": []string{"example/traefik"}, "release_notes": true})})
}

// fixedIn : un avis (ghsaA) qui touche tout ce qui précède la version donnée, et qu'elle corrige.
func fixedIn(b *env, sev, version string) M {
	adv := b.adv(advGHSA(ghsaA), advSev(sev), advRange("< "+version))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "< " + version, "patched_versions": version}}
	return adv
}

func TestPage_AFullTagWithANewerReleaseIsToChangeByHand(t *testing.T) {
	b, u := twPage(t, "v1.8.1", "v1.8.1", nil, "v1.8.3", "v1.8.1")
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		new | 1.8.1 → 1.8.3 | Tag à changer
		Tag : [v1.8.1]
		Notes : 1.8.3<example/traefik/releases/tag/v1.8.3>`) // sans cela la page dirait « à jour » une application qui ne l'est pas
	b.eq(planText(s), "", "rien ne s'installera tout seul")
	b.eq(verdictText(s), "blue | 1 application à mettre à jour")
}

// Une majeure plus récente n'est pas ce qu'on propose quand une version de la même branche corrige autant de failles.
func TestPage_TheClosestVersionThatFixesAsMuchIsProposedBeforeAMajorOne(t *testing.T) {
	b, u := twPage(t, "v1.8.1", "v1.8.1", nil, "v2.0.0", "v1.8.3", "v1.8.1")
	b.gh["example/traefik"] = ghReply{200, []any{fixedIn(b, "medium", "1.8.2")}, "e"}
	day := dayMonth(b.clock.t - 3600)
	b.voit(b.snap(u, false), "traefik", `
		sec | 1.8.1 → 1.8.3 | Corrige 1 faille moyenne · tag à changer
		Tag : [v1.8.1]
		Corrigée : 1.8.2 : medium/`+ghsaA+`
		Notes : 1.8.3<example/traefik/releases/tag/v1.8.3>
		Majeure : 2.0.0<example/traefik/releases/tag/v2.0.0>, sortie le `+day)

	// la faille n'est corrigée que dans la majeure
	b, u = twPage(t, "v1.8.1", "v1.8.1", nil, "v2.0.0", "v1.8.3", "v1.8.1")
	b.gh["example/traefik"] = ghReply{200, []any{fixedIn(b, "medium", "2.0.0")}, "e"}
	s := b.snap(u, false)
	b.eq(sayText(s.End, appNamed(t, s, "traefik").Say), "Corrige 1 faille moyenne · version majeure")
	b.eq(verText(appNamed(t, s, "traefik").Ver), "1.8.1 → 2.0.0")
}

// Une étiquette « v3 » ne prendra jamais un correctif publié en 4.0.0 : la page le dit au lieu d'attendre une image.
func TestPage_AFixOutsideTheBranchOfTheTagAsksToChangeTheTag(t *testing.T) {
	b, u := twPage(t, "v3", "v3.4.3", nil, "v4.0.0", "v3.4.3")
	b.gh["example/traefik"] = ghReply{200, []any{fixedIn(b, "high", "4.0.0")}, "e"}
	s := b.snap(u, false)
	b.eq(sayText(s.End, appNamed(t, s, "traefik").Say), "Corrige !1 faille grave! · version majeure")
	b.eq(verdictText(s), "red | 1 application à mettre à jour | pour la sécurité")

	// corrigé dans la branche : l'étiquette le prendra, il n'y a qu'à attendre
	b.gh["example/traefik"] = ghReply{200, []any{fixedIn(b, "high", "3.4.4")}, "e2"}
	b.clock.days(0.1)
	s = b.snap(u, false)
	b.eq(sayText(s.End, appNamed(t, s, "traefik").Say), "!1 faille grave! · image corrigée à venir")
}

// « Corrigées » : ce que la nouvelle version corrige. « Restantes » : ce qu'elle laisse. « Failles » : rien ne les corrige encore, ou
// le dépôt n'est pas certain, et on ne promet alors rien.
func TestPage_TheLabelOfTheFlawsSaysWhatTheNewVersionDoesToThem(t *testing.T) {
	v := func(ids ...string) (out []Vuln) {
		for _, id := range ids {
			out = append(out, Vuln{ID: id, Sev: "high"})
		}
		return out
	}
	for _, c := range []struct {
		name        string
		gap         string
		words       bool
		fixed, left []Vuln
		want        string
	}{
		{"tout est corrigé", "", false, v(ghsaA, ghsaB), nil, "Corrigées 2"},
		{"une partie", "", false, v(ghsaA), v(ghsaB, ghsaC), "Corrigée 1, Restantes 2"},
		{"les notes seulement", "", true, nil, v(ghsaA), "Restante 1"},
		{"rien de corrigé", "", false, nil, v(ghsaA, ghsaB), "Failles 2"},
		{"dépôt incertain", gapAmbiguous, false, v(ghsaA), v(ghsaB), "Failles 2"},
	} {
		b := newBase(t)
		n, got := &unit{words: c.words}, []string{}
		n.vulnRows(&composer{u: b.mkPage([]M{svc(M{"mode": "notify"})})}, &pageSvc{e: &Eval{Svc: &config.Service{}}, gap: c.gap}, c.fixed, c.left)
		for _, r := range n.rows {
			k := 0
			for _, g := range r.Vulns.Groups {
				k += len(g.Items)
			}
			got = append(got, fmt.Sprintf("%s %d", r.Label, k))
		}
		b.eq(strings.Join(got, ", "), c.want, c.name)
	}
}

// Notes plus récentes qui citent un motif fort alors que l'étiquette ne prendra pas la version : « faille », sans avis.
func TestPage_AStrongMotifInNewerNotesThatTheTagWillNotTakeIsAFaille(t *testing.T) {
	b, u := twPage(t, "v1.8.1", "v1.8.1", map[string]string{"v1.8.3": "Fixes an authentication bypass in the middleware"}, "v1.8.3", "v1.8.1")
	b.voit(b.snap(u, false), "traefik", `
		sec | 1.8.1 → 1.8.3 | Corrige 1 faille d'après ses notes · tag à changer
		Tag : [v1.8.1]
		Notes : 1.8.3<example/traefik/releases/tag/v1.8.3> · « authentication bypass »`)

	// une faille connue, sans correctif publié : rien ne dit que ce soit celle que les notes corrigent
	open := b.adv(advGHSA(ghsaA), advSev("low"))
	open["vulnerabilities"] = []any{M{"vulnerable_version_range": "<= 1.8.1", "patched_versions": ""}}
	b.gh["example/traefik"] = ghReply{200, []any{open}, "e2"}
	b.clock.days(0.1)
	b.voit(b.snap(u, false), "traefik", `
		sec | 1.8.1 → 1.8.3 | Corrige 1 faille d'après ses notes · tag à changer
		Tag : [v1.8.1]
		Restante : ? : low/`+ghsaA+`
		Notes : 1.8.3<example/traefik/releases/tag/v1.8.3> · « authentication bypass »`)
}

func TestPage_AMajorReleaseIsSaidOnTheLineAndInTheSheetButTheAppStaysUpToDate(t *testing.T) {
	b, u := twPage(t, "v3", "v3.4.3", nil, "v4.0.0", "v3.4.3")
	day := dayMonth(b.clock.t - 3600)
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		ok | 3.4.3 | Version majeure 4.0.0 · sortie le `+day+`
		Tag : [v3]
		Majeure : 4.0.0<example/traefik/releases/tag/v4.0.0>`)
	b.eq(verdictText(s), "green | Tout est à jour")
}

// ── plusieurs services, plugins ─────────────────────────────────────────────

// multiSetup : la pile « web » a deux services, « app » (1.0.0, une 1.1.0 attend) et « cache » (7.0.1, à jour).
func multiSetup(t *testing.T) (*env, *Updater) {
	t.Helper()
	b := newBase(t)
	b.world.Add("web/app", "/stack/web", "app", "example.org/app:1", 1, fakeworld.WithVersion("1.0.0"))
	b.world.Registry["example.org/app:1"] = manifest(2)
	b.world.Add("web/cache", "/stack/web", "cache", "example.org/cache:7", 3, fakeworld.WithVersion("7.0.1"))
	b.world.Registry["example.org/cache:7"] = manifest(3)
	b.vers = map[string]string{"example.org/app:1@" + dg(1): "1.0.0", "example.org/app:1@" + dg(2): "1.1.0"}
	b.gh["example/web"] = ghReply{200, []any{}, "e"}
	kw := M{"mode": "notify", "stack": "web", "advisories": []string{"example/web"}}
	return b, b.mkPage([]M{svcN("web/app", "/stack/web", "app", kw), svcN("web/cache", "/stack/web", "cache", kw)})
}

func TestPage_AnAppWithSeveralServicesNamesTheServiceAndGroupsTheOneThatNeedsAction(t *testing.T) {
	b, u := multiSetup(t)
	b.voit(b.snap(u, false), "web", `
		new |  | app : disponible depuis {depuis 0}
		* new app | 1.0.0 → 1.1.0
		  Tag : [1]
		= cache 7.0.1 [7]`)
}

// Des failles dans un seul service : la ligne le nomme, sans laisser croire qu'elles sont dans l'application elle-même.
func TestPage_TheLineNamesTheOnlyServiceWithFlaws(t *testing.T) {
	own := func(name, repo string) M {
		return svcN("web/"+name, "/stack/web", name, M{"mode": "notify", "stack": "web", "advisories": []string{repo}})
	}
	line := func(app, cache []any) string {
		b, _ := multiSetup(t)
		b.gh["example/web"], b.gh["example/cache"] = ghReply{200, app, "e1"}, ghReply{200, cache, "e2"}
		s := b.snap(b.mkPage([]M{own("app", "example/web"), own("cache", "example/cache")}), false)
		return sayText(s.End, appNamed(t, s, "web").Say)
	}
	b := newBase(t)
	flaw := func(id, sev, rng, patched string) M {
		a := b.adv(advGHSA(id), advSev(sev), advRange(rng))
		a["vulnerabilities"] = []any{M{"vulnerable_version_range": rng, "patched_versions": patched}}
		return a
	}
	fixed, open := flaw(ghsaA, "high", "< 1.1.0", "1.1.0"), flaw(ghsaB, "medium", "<= 7.0.1", "")
	eq := func(got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("obtenu %q, attendu %q", got, want)
		}
	}
	eq(line([]any{fixed}, nil), "Corrige !1 faille grave! dans app · depuis {depuis 0}")
	eq(line(nil, []any{open}), "1 faille moyenne dans cache · pas encore de correctif")
	eq(line([]any{fixed}, []any{open}), "Corrige !1 faille grave! dans app · depuis {depuis 0}")

	// le service qui porte le nom de l'application n'a pas à être nommé, plusieurs services non plus
	main, other := &unit{name: "web"}, &unit{name: "cache"}
	eq(inside([]*unit{main}, main), "")
	eq(inside([]*unit{main, other}, main), "")
	eq(inside([]*unit{other}, main), "dans cache")
}

// Nommer le service ne change ni le compte ni ce qu'il désigne : « 3 failles dans redis, dont 1 grave ».
func TestPage_TheWordsOfAFixNameTheServiceNextToTheCount(t *testing.T) {
	grave, medium := Vuln{Sev: "high"}, Vuln{Sev: "medium"}
	for _, c := range []struct {
		vulns       []Vuln
		where, want string
		opens       string // les mots qui ouvrent la liste : aucun quand seules les notes parlent d'une faille
	}{
		{[]Vuln{grave, grave}, "dans redis", "Corrige !2 failles graves! dans redis", "2 failles graves"},
		{[]Vuln{grave, medium, medium}, "dans redis", "Corrige 3 failles dans redis, !dont 1 grave!", "3 failles dans redis, dont 1 grave"},
		{[]Vuln{medium}, "dans redis", "Corrige 1 faille moyenne dans redis", "1 faille moyenne"},
		{[]Vuln{medium, medium}, "dans redis", "Corrige 2 failles dans redis", "2 failles"},
		{nil, "dans redis", "Corrige 1 faille dans redis d'après ses notes", ""},
		{[]Vuln{grave, grave}, "", "Corrige !2 failles graves!", "2 failles graves"},
		{[]Vuln{grave, medium}, "", "Corrige 2 failles, !dont 1 grave!", "2 failles, dont 1 grave"},
		{nil, "", "Corrige 1 faille d'après ses notes", ""},
	} {
		w := fixWords(c.vulns, c.where)
		if got, opens := partsAt(0, w), flawText([][]page.Part{w}); got != c.want || opens != c.opens {
			t.Errorf("obtenu %q (ouvre %q), attendu %q (%q)", got, opens, c.want, c.opens)
		}
	}
}

// Un service qui ne peut pas être suivi parmi d'autres : son nom est dans la phrase, qui n'a qu'un seul « : ».
func TestPage_TheServiceThatIsNotTrackedIsNamedInsideTheSentence(t *testing.T) {
	b, _ := multiSetup(t)
	b.world.Registry["example.org/app:1"] = manifest(1) // rien d'autre à dire
	u := b.mkPage([]M{svcN("web/app", "/stack/web", "app", M{"mode": "notify", "stack": "web", "advisories": []string{"example/web"}}),
		svcN("web/cache", "/stack/web", "cache", M{"mode": "notify", "stack": "web"})})
	b.voit(b.snap(u, false), "web", `
		part | 1.0.0 | Failles non suivies pour cache : dépôt à indiquer
		* part cache | 7.0.1
		  Tag : [7]
		  Dépôt : $sudo dockbump edit$ puis Services › cache › Réglages avancés › Dépôt GitHub
		= app 1.0.0 [1]`)
}

// Des failles à confirmer dans un seul service : la ligne le nomme et garde la version de l'application ; dans deux services qui
// ne disent pas la même chose, elle les compte.
func TestPage_FlawsToConfirmInOneServiceThenInTwo(t *testing.T) {
	b := newBase(t)
	for i, name := range []string{"web", "cache", "queue"} {
		b.world.Add("web/"+name, "/stack/web", name, "example.org/"+name+":1", i+1, fakeworld.WithVersion("1.0."+fmt.Sprint(i)))
		b.world.Registry["example.org/"+name+":1"] = manifest(i + 1)
	}
	b.gh["example/web"] = ghReply{200, []any{}, "e"}
	kw := M{"mode": "notify", "stack": "web"}
	u := b.mkPage([]M{svcN("web/web", "/stack/web", "web", M{"mode": "notify", "stack": "web", "advisories": []string{"example/web"}}),
		svcN("web/cache", "/stack/web", "cache", kw), svcN("web/queue", "/stack/web", "queue", kw)})
	b.snap(u, false)
	guess := func(name string, advisories int, others ...string) {
		r := u.state.Repos["web/"+name]
		r.Repo, r.Level, r.Source, r.Others = "example/"+name, "probable", "description", others
		var list []any
		for _, id := range []string{ghsaA, ghsaB}[:advisories] {
			list = append(list, b.adv(advGHSA(id), advSev("high"), advRange("< 1.1.0")))
		}
		b.gh["example/"+name] = ghReply{200, list, fmt.Sprint(name, advisories)}
	}
	guess("cache", 1, "example/other")
	guess("queue", 0)
	b.clock.days(0.1)
	a := appNamed(t, b.snap(u, false), "web")
	b.eq(a.Kind+" | "+verText(a.Ver)+" | "+sayText(0, a.Say), "ask | 1.0.0 | Faille à confirmer pour cache : deux dépôts possibles")
	b.eq(flawText(a.Say), "Faille à confirmer")

	guess("queue", 2, "example/other", "example/third")
	b.clock.days(0.1)
	a = appNamed(t, b.snap(u, false), "web")
	b.eq(a.Kind+" | "+verText(a.Ver)+" | "+sayText(0, a.Say), "ask | 1.0.0 | Suivi incomplet pour 2 services")
}

func TestPage_ServicesThatShareTheTagShowItOnceOnTheLineAndTheVersionOfTheAppIsTheFirstServices(t *testing.T) {
	b := newBase(t)
	b.world.Add("web/app", "/stack/web", "app", "example.org/app:v3", 1, fakeworld.WithVersion("3.1.0"))
	b.world.Registry["example.org/app:v3"] = manifest(1)
	b.world.Add("web/worker", "/stack/web", "worker", "example.org/worker:v3", 2, fakeworld.WithVersion("3.0.9"))
	b.world.Registry["example.org/worker:v3"] = manifest(2)
	b.gh["example/web"] = ghReply{200, []any{}, "e"}
	kw := M{"mode": "notify", "stack": "web", "advisories": []string{"example/web"}}
	u := b.mkPage([]M{svcN("web/worker", "/stack/web", "worker", kw), svcN("web/app", "/stack/web", "app", kw)})
	b.voit(b.snap(u, false), "web", `
		ok | 3.0.9 [v3]
		= app 3.1.0
		= worker 3.0.9`) // pas de service nommé comme la pile : la version du premier dans l'ordre du fichier
}

func TestPage_ThePluginsOfTraefikAreAGroupWithTheirFaillesAndTheUpToDateOnesJoinTheServices(t *testing.T) {
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	b.world.Registry["traefik:v3.6"] = manifest(1)
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML+`    geoblock:
      moduleName: github.com/example/geo-block
      version: v1.2.1
    unread:
      moduleName: github.com/example/never-read
      version: v0.1.0
`)
	repo := "maxlerebourg/crowdsec-bouncer-traefik-plugin"
	b.releasesOf(repo, "e1", release(b.clock, "v1.8.1", ""), release(b.clock, "v1.7.1", ""))
	b.releasesOf("example/geo-block", "e1", release(b.clock, "v1.2.1", ""))
	b.vers = map[string]string{}
	adv := b.adv(advGHSA(ghsaA), advRange("<= 1.7.1"))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": "<= 1.7.1", "patched_versions": "1.8.0"}}
	b.gh[repo] = ghReply{200, []any{adv}, "e"}
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	u := b.mkPage([]M{svc(M{"mode": "notify", "traefik_config": cfg, "advisories": []string{"example/traefik"}})})
	plug := `
		* grave crowdsec-bouncer-traefik-plugin | 1.7.1 → 1.8.1 | Corrige !1 faille grave! · version à changer
		  Corrigée : 1.8.0 : high/` + ghsaA + `
		  Issues : vérifiées {dans 18000}
		  Notes : 1.8.1<` + repo + `/releases/tag/v1.8.1>
		* part never-read | 0.1.0 | Plugin non suivi : versions GitHub illisibles
		  Suivi : nouvel essai à la prochaine vérification`
	b.voit(b.snap(u, false), "traefik", `
		grave |  | Corrige !1 faille grave! dans crowdsec-bouncer-traefik-plugin · version à changer`+plug+`
		= geo-block 1.2.1
		= traefik 3.6.2 [v3.6]`)

	// et ensemble avec une nouvelle version de l'image : « · N plugins » s'ajoute à la ligne
	b.newRemote(2)
	b.vers["traefik:v3.6@"+dg(1)], b.vers["traefik:v3.6@"+dg(2)] = "3.6.2", "3.6.3"
	b.clock.days(0.1)
	s := b.snap(u, false)
	b.eq(sayText(s.End, appNamed(t, s, "traefik").Say), "Corrige !1 faille grave! dans crowdsec-bouncer-traefik-plugin · version à changer")
	b.eq(len(appNamed(t, s, "traefik").Sheet.Items), 3, "l'image, le plugin en retard, celui qu'on ne peut pas comparer")
}

// Limite de GitHub atteinte pendant la première vérification : le plugin attend son tour, rien n'est « illisible ».
func TestPage_APluginWhoseFirstReadingIsPostponedIsNotCalledUnreadable(t *testing.T) {
	b := newBase(t)
	b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1, fakeworld.WithVersion("3.6.2"))
	b.world.Registry["traefik:v3.6"] = manifest(1)
	cfg := b.traefikConfig("traefik.yml", crowdsecPluginYAML)
	repo := "maxlerebourg/crowdsec-bouncer-traefik-plugin"
	b.releasesOf(repo, "e1", release(b.clock, "v1.7.1", ""))
	b.gh[repo] = ghReply{200, []any{}, "e"}
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	u := b.mkPage([]M{svc(M{"mode": "notify", "traefik_config": cfg, "advisories": []string{"example/traefik"}})})
	for range githubShare {
		u.state.CountGithub(u.now())
	}
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		part | 3.6.2 | Plugin pas encore vérifié
		* part crowdsec-bouncer-traefik-plugin | 1.7.1
		  Suivi : première lecture de GitHub en cours, suite à la prochaine vérification
		= traefik 3.6.2 [v3.6]`)
	b.eq(verdictText(s), "blue | Première vérification en cours | Failles pas encore lues pour 1 application")

	// l'image est lue, il ne reste que le plugin : l'application compte encore
	b.clock.days(0.05)
	for range githubShare - 2 {
		u.state.CountGithub(u.now())
	}
	b.in("pas encore lues pour 1 application", verdictText(b.snap(u, false)))

	b.clock.days(0.05) // plus d'une heure après : le plugin est lu
	b.voit(b.snap(u, false), "traefik", `
		ok | 3.6.2 [v3.6]
		= crowdsec-bouncer-traefik-plugin 1.7.1
		= traefik 3.6.2`)

	// GitHub qui ne répond pas, lui, reste dit tel quel
	delete(u.state.Releases, repo)
	b.ghRel[repo] = ghReply{500, nil, ""}
	b.clock.days(0.05)
	s = b.snap(u, false)
	if got := vue(s, appNamed(t, s, "traefik")); !strings.Contains(got, "Plugin non suivi : versions GitHub illisibles") {
		t.Errorf("échec de lecture mal dit :\n%s", got)
	}
}

// « Tout est à jour » ne se dit pas de failles jamais lues : tant que la limite de GitHub retarde la première lecture, l'en-tête le dit.
func TestPage_TheHeadlineSaysTheFirstReadingIsNotOver(t *testing.T) {
	b := newBase(t)
	for i, n := range []string{"one", "two", "mute"} {
		opts := []fakeworld.AddOpt{fakeworld.WithVersion("1.0.0")}
		if n == "mute" {
			opts = nil // version illisible : ses failles ne seront jamais lues, elle n'attend rien
		}
		b.world.Add(n, "/stack/"+n, n, "example.org/"+n+":1", i+1, opts...)
		b.world.Registry["example.org/"+n+":1"] = manifest(i + 1)
		b.gh["example/"+n] = ghReply{200, []any{}, "e"}
	}
	b.gh["example/one"] = ghReply{200, []any{b.adv(advGHSA(ghsaA), advSev("high"), advRange("< 1.1.0"))}, "e"}
	of := func(names ...string) (l []M) {
		for _, n := range names {
			l = append(l, svcN(n, "/stack/"+n, "", M{"mode": "notify", "advisories": []string{"example/" + n}, "release_notes": false}))
		}
		return l
	}
	spend := func(u *Updater, n int) {
		for range n {
			u.state.CountGithub(u.now())
		}
	}
	u := b.mkPage(of("one", "two", "mute"))
	spend(u, githubShare)
	b.eq(verdictText(b.snap(u, false)), "blue | Première vérification en cours | Failles pas encore lues pour 2 applications")
	b.world.Systemctl = fmt.Sprintf("ActiveState=active\nNextElapseUSecRealtime=@%d\n", b.clock.t+1800)
	s := b.snap(u, false)
	b.eq(s.Verdict.Icon, page.IconClock)
	b.eq(s.Verdict.Parts[1:], []page.Part{{K: page.PartText, T: ", suite "}, {K: page.PartClock, At: b.clock.t + 1800}}, "l'heure de la suite, quand elle est connue")
	b.world.Systemctl = tick(b.clock.t - 12)
	b.eq(b.snap(u, false).Verdict.Parts[2].At, b.clock.t-40+3600, "connue aussi pendant la vérification automatique, à la minute")

	// la lecture avance : la faille trouvée passe devant, l'application restante est dite dessous
	b.clock.days(0.05)
	spend(u, githubShare-1)
	s = b.snap(u, false)
	b.eq(s.Verdict.Tone+" | "+s.Verdict.Title, "red | 1 application à mettre à jour")
	b.eq(s.Verdict.Parts[len(s.Verdict.Parts)-1].T, "Première vérification en cours : failles pas encore lues pour 1 application")
	b.eq(s.Verdict.Parts[len(s.Verdict.Parts)-2].K, page.PartBreak)

	b.clock.days(0.05)
	if got := verdictText(b.snap(u, false)); strings.Contains(got, "Première") {
		t.Errorf("tout est lu : %s", got)
	}

	// une lecture retardée plus tard garde l'ancien contenu : ce n'est plus une première lecture
	b.clock.days(0.05)
	spend(u, githubShare)
	if got := verdictText(b.snap(u, false)); strings.Contains(got, "Première") {
		t.Errorf("relecture retardée : %s", got)
	}
}

// Le dépôt d'une application n'a pas encore été cherché : ses failles n'ont pas été lues non plus.
func TestPage_TheHeadlineCountsAnApplicationWhoseRepoIsStillToBeFound(t *testing.T) {
	b := newDetect(t, "https://github.com/traefik/traefik")
	b.releasesOf("traefik/traefik", "e1", release(b.clock, "v3.6.2", ""))
	b.gh["traefik/traefik"] = ghReply{200, []any{}, "e"}
	u := b.mkPage([]M{svc(M{"mode": "notify"})})
	for range githubShare {
		u.state.CountGithub(u.now())
	}
	s := b.snap(u, false)
	b.in("Première vérification en cours", verdictText(s))
	b.in("ailles pas encore lues pour 1 application", verdictText(s))
	b.clock.days(0.05)
	if got := verdictText(b.snap(u, false)); strings.Contains(got, "Première") {
		t.Errorf("le dépôt est trouvé et lu : %s", got)
	}
}

// Un dépôt qui échoue seul n'est pas une première lecture en cours : l'en-tête resterait bloqué dessus.
func TestPage_ARepoThatAlwaysFailsDoesNotFreezeTheHeadline(t *testing.T) {
	for _, c := range []struct {
		code  int
		first bool // GitHub refuse tout le monde : la lecture reprendra
	}{{404, false}, {500, false}, {0, false}, {429, true}} {
		b := newBase(t)
		b.world.Add("one", "/stack/one", "one", "example.org/one:1", 1, fakeworld.WithVersion("1.0.0"))
		b.world.Registry["example.org/one:1"] = manifest(1)
		b.gh["example/one"] = ghReply{c.code, nil, ""}
		u := b.mkPage([]M{svcN("one", "/stack/one", "", M{"mode": "notify", "advisories": []string{"example/one"}, "release_notes": false})})
		if got := verdictText(b.snap(u, false)); strings.Contains(got, "Première") != c.first {
			t.Errorf("HTTP %d : %s", c.code, got)
		}
	}
	// plus aucune réponse, pour personne : c'est le réseau, la lecture reprendra
	b := newBase(t)
	var list []M
	for i, n := range []string{"one", "two"} {
		b.world.Add(n, "/stack/"+n, n, "example.org/"+n+":1", i+1, fakeworld.WithVersion("1.0.0"))
		b.world.Registry["example.org/"+n+":1"] = manifest(i + 1)
		b.gh["example/"+n] = ghReply{0, nil, ""}
		list = append(list, svcN(n, "/stack/"+n, "", M{"mode": "notify", "advisories": []string{"example/" + n}, "release_notes": false}))
	}
	b.in("pour 2 applications", verdictText(b.snap(b.mkPage(list), false)))
}

// ── pied de page, services écartés, ordre, historique ───────────────────────

func TestPage_TheFooterSaysTheCommonSettingsOnceAndTheOddOnesInTheirSheet(t *testing.T) {
	b := newBase(t)
	b.world.Add("one", "/stack/one", "one", "example.org/one:1", 1, fakeworld.WithVersion("1.0.0"))
	b.world.Registry["example.org/one:1"] = manifest(1)
	b.world.Add("two", "/stack/two", "two", "example.org/two:2", 1, fakeworld.WithVersion("2.0.0"))
	b.world.Registry["example.org/two:2"] = manifest(1)
	b.gh["example/x"] = ghReply{200, []any{}, "e"}
	adv := []string{"example/x"}
	pass := func(kw ...M) *page.Snapshot {
		var list []M
		for i, k := range kw {
			k["advisories"] = adv
			n := []string{"one", "two"}[i]
			list = append(list, svcN(n, "/stack/"+n, "", k))
		}
		return b.snap(b.mkPage(list), false)
	}
	// des délais différents ne changent rien en notify : un seul réglage
	s := pass(M{"mode": "notify"}, M{"mode": "notify", "cooldown": "7d"})
	b.eq(s.Settings, []string{"Installation : à la main", "Notifications : Discord"})
	b.voit(s, "two", `
		ok | 2.0.0 [2]`)

	s = pass(M{"mode": "auto"}, M{"mode": "auto"})
	b.eq(s.Settings, []string{"Installation : automatique après 3 jours, 6 h pour un correctif grave", "Notifications : Discord"})
	s = pass(M{"mode": "auto", "security_policy": "notify"}, M{"mode": "auto", "security_policy": "notify"})
	b.eq(s.Settings[0], "Installation : automatique après 3 jours", "pas de raccourci : pas de promesse")

	s = pass(M{"mode": "auto", "cooldown": "1d"}, M{"mode": "notify"})
	b.eq(s.Settings[0], "Installation : automatique après 1 jour, 6 h pour un correctif grave, à la main pour 1 application")
	b.voit(s, "two", `
		ok | 2.0.0 [2]
		Mode : Prévenir`)
	b.voit(s, "one", "ok | 1.0.0 [1]") // le réglage le plus courant n'est pas répété

	// sans adresse de notification lisible : aucune alerte ne part, la page le dit
	b.ok(os.Remove(b.urlFile) == nil)
	b.eq(pass(M{"mode": "notify"}, M{"mode": "notify"}).Settings[1], "Notifications : aucune")
}

// Le minuteur ne fait que vérifier : rien ne s'installera, la page n'annonce donc aucun décompte.
func TestPage_WhenTheTimerOnlyChecksNothingIsAnnouncedAsInstalled(t *testing.T) {
	b, u := pendingSetup(t, M{"mode": "auto", "advisories": []string{"example/traefik"}})
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	b.world.Systemctl = "ActiveState=active\nNextElapseUSecRealtime=\n"
	u.passage = "check"
	s := b.snap(u, false)
	b.voit(s, "traefik", `
		new | 3.6.2 → 3.6.3 | Disponible depuis {depuis 0}
		Tag : [v3.6]`)
	b.eq(planText(s), "")
	b.eq(verdictText(s), "blue | 1 application à mettre à jour")
	b.eq(s.Settings[0], "Installation : à la main, le minuteur ne fait que vérifier")
}

func TestPage_ServicesLeftOutOnPurposeAreListedWithTheirReasonNotAsApps(t *testing.T) {
	b, _ := quietSetup(t, nil)
	b.world.Add("pinned", "/stack/pinned", "pinned", "example.org/pinned@"+dg(5), 5)
	u := b.mkPage([]M{svc(M{"mode": "notify", "advisories": []string{"example/traefik"}}), svcN("pinned", "/stack/pinned", "", M{})})
	u.skipped = []Skipped{{"web/db", "base de données sans version précise : avec le tag « latest », une version pourrait s'installer"}, {"web/api", "choisi dans les réglages"},
		{"web/front", "image construite sur ce serveur : aucune nouvelle version à rechercher"}, {"web/x", "raison inconnue (détail) : suite"}}
	s := b.snap(u, false)
	b.eq(appNames(s), []string{"traefik"}, "un service épinglé n'est pas une application")
	b.eq(*s.Off, page.Off{Sum: "5 services", Items: []page.OffItem{{Name: "pinned", Why: "Version figée dans le compose"}, {Name: "web/api", Why: "Choisi dans les réglages"},
		{Name: "web/db", Why: "Base de données sans version précise"}, {Name: "web/front", Why: "Image construite sur ce serveur"}, {Name: "web/x", Why: "Raison inconnue"}}})
}

func TestPage_TheListIsOrderedByGravityThenReadyTimeThenName(t *testing.T) {
	auto := func(at int64) *unit { return &unit{inst: &install{auto: true, at: at}} }
	app := func(name, kind string, todo bool, n *unit) *pageApp {
		return &pageApp{name: name, todo: todo, units: []*unit{n}, out: page.App{Name: name, Kind: kind}}
	}
	major := app("major", page.KindOK, false, &unit{})
	major.out.Say = say(frag(text("Version majeure 4.0.0")))
	list := []*pageApp{
		app("alpha", page.KindOK, false, &unit{}), app("mid-done", page.KindOK, false, &unit{done: 100}), app("new-done", page.KindOK, false, &unit{done: 200}), major,
		app("held", page.KindHold, false, &unit{}), app("late", page.KindAuto, false, auto(900)), app("soon", page.KindAuto, false, auto(300)),
		app("next", page.KindAuto, false, auto(0)), app("by-hand", page.KindNew, true, &unit{seen: 50}), app("older", page.KindNew, true, &unit{seen: 20}),
		app("no-fix", page.KindSec, false, &unit{}), app("grave", page.KindGrave, false, auto(500)), app("faille", page.KindSec, false, auto(100)),
		app("fix", page.KindPart, false, &unit{}), app("unsure", page.KindAsk, false, &unit{}), app("issue", page.KindIssue, false, &unit{}), app("failed", page.KindFail, false, &unit{}), app("beta", page.KindOK, false, &unit{}),
	}
	sort.SliceStable(list, func(i, j int) bool { return lessApp(list[i], list[j]) })
	var got []string
	for _, a := range list {
		got = append(got, a.name)
	}
	want := "failed issue grave faille no-fix older by-hand next soon late unsure fix held new-done mid-done major alpha beta"
	if strings.Join(got, " ") != want {
		t.Errorf("ordre %v, attendu %v", got, want)
	}
}

func TestPage_TheHistoryKeepsTheThreeLatestEventsMostRecentFirst(t *testing.T) {
	b, u := quietSetup(t, nil)
	for i, v := range []string{"3.5.0", "3.5.5", "3.6.0", "3.6.2"} {
		u.state.AddJournal(state.JournalEntry{At: b.clock.t - int64(10-i)*3600, Name: "traefik", Stack: "traefik", Type: state.JournalOutside,
			To: v, Text: "nouvelle image " + v + ", hors dockbump"}, b.clock.t)
	}
	h := rowOf(t, appNamed(t, b.snap(u, false), "traefik"), "Historique").Hist
	b.eq(len(h), 3)
	b.eq(h[0].Text, "nouvelle image 3.6.2, hors dockbump")
	b.eq(h[2].Text, "nouvelle image 3.5.5, hors dockbump")
	b.ok(h[0].At > h[1].At && h[1].At > h[2].At)
}

// ── écriture ────────────────────────────────────────────────────────────────

func TestPage_OnlyAFullPassWritesTheSnapshotAtomically(t *testing.T) {
	b, u := multiSetup(t)
	path := filepath.Join(b.pageDir(), page.File)
	b.eq(b.cycle(u, false, "web/cache"), 0)
	_, err := os.Stat(path)
	b.ok(os.IsNotExist(err), "un passage limité à quelques services n'écrit rien")

	b.cycle(u, false)
	st, err := os.Stat(path)
	b.eq(err, nil)
	b.eq(st.Mode().Perm(), os.FileMode(0o644), "lisible par le serveur de la page, qui est un autre utilisateur")
	entries, _ := os.ReadDir(b.pageDir())
	b.eq(len(entries), 1, "aucun fichier temporaire laissé")
	before, _ := os.ReadFile(path)

	b.clock.days(0.1)
	b.cycle(u, false, "web/cache")
	after, _ := os.ReadFile(path)
	b.eq(string(before), string(after), "l'instantané décrit toujours tout le serveur")
}

func TestPage_NothingIsWrittenInASimulationOrWithoutAPageDirectory(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.newRemote(1)
	u := b.make([]M{svc(nil)}, mk{PageDir: b.pageDir(), NoSave: true})
	b.cycle(u, false)
	_, err := os.Stat(b.pageDir())
	b.ok(os.IsNotExist(err), "simulation : l'état n'est pas écrit, la page non plus")
	u = b.make([]M{svc(nil)})
	b.cycle(u, false)
	_, err = os.Stat(b.pageDir())
	b.ok(os.IsNotExist(err), "sans dossier de page")
}

func TestPage_TheSnapshotNeverHoldsASecret(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	b.ok(os.WriteFile(filepath.Join(b.tmp, "token"), []byte("ghp_SECRETGITHUBTOKEN\n"), 0o600) == nil)
	b.cycle(u, true)
	b.world.FailUp[id(2)] = false
	data, err := os.ReadFile(filepath.Join(b.pageDir(), page.File))
	b.eq(err, nil)
	for _, secret := range []string{"SECRET-TOKEN", "discord.test", "hunter2", "ghp_SECRETGITHUBTOKEN", b.urlFile, "notify_url"} {
		b.notIn(secret, string(data))
	}
	var any1 map[string]any
	b.eq(json.Unmarshal(data, &any1), nil, "JSON valide")
	b.eq(any1["schema"], float64(page.Schema))
}

// ── cas limites ─────────────────────────────────────────────────────────────

// Un retour qui échoue est un échec : l'application ne repart pas, la page le dit.
func TestPage_AFailedRevertIsAFailure(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	b.cycle(u, true)
	b.world.FailUp[id(1)] = true
	rc, err := u.RevertCmd([]string{"traefik"}, func(string) bool { return true })
	b.eq(err, nil)
	b.eq(rc, 1, b.logtext())
	s := b.snap(u, false)
	a := appNamed(t, s, "traefik")
	b.eq(a.Kind, page.KindFail)
	b.eq(sayText(s.End, a.Say), "!Échec! : retour à 3.6.2 impossible")
	b.eq(partsAt(s.End, rowOf(t, a, "Réessayer").Parts), "$sudo dockbump revert traefik$")
	b.eq(verdictText(s), "red | 1 retour en arrière a échoué")

	b.hold(u, true, "traefik")
	a = appNamed(t, b.snap(u, false), "traefik")
	b.eq(a.Kind, page.KindFail)
	b.notIn(`"k": "cmd"`, dump(a), "en pause, dockbump refuserait la commande")
}

// Après un retour, la version quittée est « déjà tentée » : elle n'attend plus rien, la ligne n'annonce pas de décompte.
func TestPage_AfterARevertTheLeftVersionIsNotWaitedFor(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	b.cycle(u, true)
	_, err := u.RevertCmd([]string{"traefik"}, func(string) bool { return true })
	b.eq(err, nil)
	b.clock.days(1)
	s := b.snap(u, false)
	a := appNamed(t, s, "traefik")
	b.eq(a.Kind, page.KindOK, dump(a))
	b.eq(verText(a.Ver), "3.6.2")
	b.eq(planText(s), "")
	b.eq(verdictText(s), "green | Tout est à jour")
}

// La version de l'application est celle du service qui porte le nom de la pile, même s'il n'est pas le premier.
func TestPage_TheVersionOfAnAppIsTheOneOfTheServiceNamedLikeTheStack(t *testing.T) {
	b := newBase(t)
	b.world.Add("web/worker", "/stack/web", "worker", "example.org/worker:v3", 1, fakeworld.WithVersion("3.0.9"))
	b.world.Registry["example.org/worker:v3"] = manifest(1)
	b.world.Add("web/web", "/stack/web", "web", "example.org/web:v3", 2, fakeworld.WithVersion("3.1.0"))
	b.world.Registry["example.org/web:v3"] = manifest(2)
	b.gh["example/web"] = ghReply{200, []any{}, "e"}
	kw := M{"mode": "notify", "stack": "web", "advisories": []string{"example/web"}}
	u := b.mkPage([]M{svcN("web/worker", "/stack/web", "worker", kw), svcN("web/web", "/stack/web", "web", kw)})
	b.eq(verText(appNamed(t, b.snap(u, false), "web").Ver), "3.1.0")
}

// « Reprendre » donne ce qui est en pause : le service seul si c'est lui, pas la pile.
func TestPage_ResumeNamesWhatIsReallyOnHold(t *testing.T) {
	b, u := multiSetup(t)
	b.hold(u, true, "web/cache")
	b.voit(b.snap(u, false), "web", `
		new |  | app : disponible depuis {depuis 0}
		* new app | 1.0.0 → 1.1.0 | Disponible depuis {depuis 0}
		  Tag : [1]
		* hold cache |  | En pause`) // une nouvelle version reste plus pressante qu'une pause
	b.hold(u, false, "web/cache")
	b.hold(u, true, "web")
	b.voit(b.snap(u, false), "web", `
		hold |  | En pause
		Services : app, cache`)
}

// Un motif fort dans les notes de la version proposée, sans avis ni identifiant : « faille », sans liste.
func TestPage_AStrongMotifInTheProposedReleaseNotesIsAFaille(t *testing.T) {
	b, u := pendingSetup(t, M{"advisories": []string{"example/traefik"}, "release_notes": true})
	b.gh["example/traefik"] = ghReply{200, []any{}, "e"}
	b.releasesOf("example/traefik", "r", release(b.clock, "v3.6.3", "Fixes an authentication bypass in the router"), release(b.clock, "v3.6.2", ""))
	b.voit(b.snap(u, false), "traefik", `
		sec | 3.6.2 → 3.6.3 | Corrige 1 faille d'après ses notes · depuis {depuis 0}
		Tag : [v3.6]
		Notes : 3.6.3<example/traefik/releases/tag/v3.6.3> · « authentication bypass »`)
}

// Plusieurs services attendent : une ligne chacun, sans commande d'installation (`check` la donne).
func TestPage_SeveralWaitingServicesAreListedWithoutAnyCommand(t *testing.T) {
	b, u := multiSetup(t)
	b.world.Registry["example.org/cache:7"] = manifest(4)
	b.vers["example.org/cache:7@"+dg(3)], b.vers["example.org/cache:7@"+dg(4)] = "7.0.1", "7.0.2"
	b.voit(b.snap(u, false), "web", `
		new |  | 2 services · disponible depuis {depuis 0}
		* new app | 1.0.0 → 1.1.0 | Disponible depuis {depuis 0}
		  Tag : [1]
		* new cache | 7.0.1 → 7.0.2 | Disponible depuis {depuis 0}
		  Tag : [7]`)
}

// Un groupe (même image, mis à jour ensemble) : réessayer et revenir nomment le groupe entier, jamais un seul membre, et les commandes
// écrites sont acceptées telles quelles.
func TestPage_TheCommandsOfAGroupNameTheWholeGroup(t *testing.T) {
	b := newBase(t)
	const ref = "example.org/web:main"
	b.gh["example/web"] = ghReply{200, []any{}, "e"}
	b.vers = map[string]string{ref + "@" + dg(1): "1.0.0", ref + "@" + dg(2): "1.1.0"}
	var list []M
	for _, n := range []string{"app", "worker"} {
		b.world.Add("web/"+n, "/stack/web", n, ref, 1, fakeworld.WithVersion("1.0.0"))
		list = append(list, svcN("web/"+n, "/stack/web", n, M{"mode": "notify", "stack": "web", "group": "duo", "advisories": []string{"example/web"}}))
	}
	b.world.Registry[ref] = manifest(2)
	u := b.mkPage(list)
	b.cycle(u, false)
	b.notIn(`"k": "cmd"`, dump(appNamed(t, b.snap(u, false), "web")))
	b.world.FailPull[dg(2)] = true
	_, err := u.NowCmd([]string{"duo"}, true)
	b.eq(err, nil)
	w := strings.Fields(rowOf(t, appNamed(t, b.snap(u, false), "web"), "Réessayer").Parts[0].T)
	b.eq(w, []string{"sudo", "dockbump", "now", "duo", "--yes"})
	b.world.FailPull[dg(2)] = false
	rc, err := u.NowCmd(w[3:4], true)
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	row := rowOf(t, appNamed(t, b.snap(u, false), "web"), "Revenir")
	b.eq(row.Parts[0].T, "à la 1.0.0 : ")
	w = strings.Fields(row.Parts[1].T)
	b.eq(w, []string{"sudo", "dockbump", "revert", "web/app", "web/worker"})
	rc, err = u.RevertCmd(w[3:], func(string) bool { return true })
	b.eq(err, nil)
	b.eq(rc, 0, b.logtext())
	for _, n := range []string{"app", "worker"} {
		b.eq(b.containerImage("/stack/web", n), id(1), n+" est revenu")
	}
}

// Un échec mis en pause : l'outil n'y touche plus, la page ne donne aucune commande.
func TestPage_AFailureOnHoldGivesNoCommand(t *testing.T) {
	b, u := pageJ(t, nil, nil)
	b.world.FailUp[id(2)] = true
	b.cycle(u, true)
	b.hold(u, true, "traefik")
	s := b.snap(u, false)
	a := appNamed(t, s, "traefik")
	b.eq(a.Kind, page.KindFail)
	b.eq(sayText(s.End, a.Say), "!Échec! : 3.6.3 ne repart pas · en pause")
	b.notIn(`"k": "cmd"`, dump(a))
}

// Des services qui disent la même chose ne le disent qu'une fois.
func TestPage_ServicesThatSayTheSameThingAreMerged(t *testing.T) {
	b := newBase(t)
	b.gh["example/web"] = ghReply{200, []any{}, "e"}
	kw := M{"mode": "notify", "stack": "web", "advisories": []string{"example/web"}}
	b.vers = map[string]string{}
	var list []M
	for _, n := range []string{"server", "worker"} {
		ref := "example.org/" + n + ":v3"
		b.world.Add("web/"+n, "/stack/web", n, ref, 1, fakeworld.WithVersion("3.1.0"))
		b.world.Registry[ref] = manifest(2)
		b.vers[ref+"@"+dg(1)], b.vers[ref+"@"+dg(2)] = "3.1.0", "3.2.0"
		list = append(list, svcN("web/"+n, "/stack/web", n, kw))
	}
	b.voit(b.snap(b.mkPage(list), false), "web", `
		new | 3.1.0 → 3.2.0 | Disponible depuis {depuis 0}
		Tag : [v3]
		Services : server, worker`)
}

// ── le minuteur, lu par l'outil lui-même ────────────────────────────────────

func TestPage_TheSnapshotCarriesTheTimerTheToolReadItself(t *testing.T) {
	b, u := quietSetup(t, nil)
	b.world.Systemctl = "ActiveState=active\nNextElapseUSecRealtime=@1797880023\nUnknown=ignoré\n"
	s := b.snap(u, false)
	b.ok(s.Timer != nil, "heure du prochain passage écrite")
	b.eq(*s.Timer, page.Timer{Active: "active", Next: 1797880023})
	// une seule commande, de lecture, exactement celle-là
	b.eq(len(b.world.SystemctlCalls), 1)
	b.eq(strings.Join(b.world.SystemctlCalls[0], " "), "systemctl --timestamp=unix show dockbump.timer --property=ActiveState,NextElapseUSecRealtime,LastTriggerUSec,TimersCalendar")
}

func TestPage_AStoppedTimerHasNoNextRun(t *testing.T) {
	b, u := quietSetup(t, nil)
	b.world.Systemctl = "ActiveState=inactive\nNextElapseUSecRealtime=\n"
	s := b.snap(u, false)
	b.ok(s.Timer != nil)
	b.eq(*s.Timer, page.Timer{Active: "inactive"})
}

func TestPage_AnUnreadableOrInvalidTimerIsLeftOut(t *testing.T) {
	for name, c := range map[string]struct {
		out string
		rc  int
	}{
		"systemctl absent":      {"", 127},
		"échec":                 {"ActiveState=active\n", 1},
		"sortie vide":           {"", 0},
		"hors format":           {"ActiveState=<script>alert(1)</script>\nNextElapseUSecRealtime=n/a\n", 0},
		"heure sans @":          {"NextElapseUSecRealtime=1797880023\n", 0},
		"heure nulle":           {"NextElapseUSecRealtime=@0\n", 0},
		"heure négative":        {"NextElapseUSecRealtime=@-5\n", 0},
		"mot d'état trop long":  {"ActiveState=" + strings.Repeat("a", 33) + "\n", 0},
		"majuscules interdites": {"ActiveState=Active\n", 0},
	} {
		b, u := quietSetup(t, nil)
		b.world.Systemctl, b.world.SystemctlRC = c.out, c.rc
		if s := b.snap(u, false); s.Timer != nil {
			t.Errorf("%s : minuteur recopié %+v", name, s.Timer)
		}
	}
	// une heure valide avec un mot d'état invalide : on garde l'heure, pas le mot
	b, u := quietSetup(t, nil)
	b.world.Systemctl = "ActiveState=Bad Word\nNextElapseUSecRealtime=@1797880023\n"
	if s := b.snap(u, false); s.Timer == nil || s.Timer.Active != "" || s.Timer.Next != 1797880023 {
		t.Errorf("heure seule attendue : %+v", s.Timer)
	}
}

func TestPage_TheTimerIsOnlyReadWhenAPageIsWritten(t *testing.T) {
	b := newBase(t)
	b.traefik()
	b.newRemote(1)
	u := b.make([]M{svc(nil)}, mk{PageDir: b.pageDir(), NoSave: true}) // simulation
	b.cycle(u, false)
	u = b.make([]M{svc(nil)}) // sans dossier de page
	b.cycle(u, false)
	b.eq(len(b.world.SystemctlCalls), 0)
}

// Cas réel (beszel GHSA-wqvf-7262-m7g8) : plage « <= 1.19.0 » au lieu de « <= 0.19.0 », corrigé « >= 0.20.0 », version
// en cours 0.21.2. La plage touche sa propre version corrigée et la dernière release : elle s'arrête au correctif, l'app
// est à jour. Sans release en cache pour le savoir, la plage écrite fait foi.
func TestPage_AnAdvisoryWhoseRangeContradictsItsOwnFixDoesNotFlagTheFixedVersion(t *testing.T) {
	b, u := quietSetup(t, M{"release_notes": true})
	adv := b.adv(advGHSA(ghsaA), advSev("medium"), advRange(">= 3.0.0, <= 13.6.0"))
	adv["vulnerabilities"] = []any{M{"package": M{"ecosystem": "go", "name": "x"}, "vulnerable_version_range": ">= 3.0.0, <= 13.6.0", "patched_versions": ">= 3.6.1"}}
	b.gh["example/traefik"] = ghReply{200, []any{adv}, "e"}
	b.releasesOf("example/traefik", "r", release(b.clock, "v3.6.2", ""), release(b.clock, "v3.6.1", ""), release(b.clock, "v3.6.0", ""))
	a := appNamed(t, b.snap(u, false), "traefik")
	b.eq(a.Kind, page.KindOK, dump(a))
	b.notIn("vulns", dump(a))

	b, u = quietSetup(t, M{"release_notes": true})
	b.gh["example/traefik"] = ghReply{200, []any{adv}, "e"}
	b.releasesOf("example/traefik", "r")
	a = appNamed(t, b.snap(u, false), "traefik")
	b.eq(a.Kind, page.KindSec, "aucune release lisible : la plage écrite fait foi")
}

func TestPage_AFullPassSaysItIsRunningUntilItsSnapshotIsThere(t *testing.T) {
	during := func(names []string, opt mk) (seen, after bool) {
		b := newBase(t)
		opt.PageDir = b.pageDir()
		u := b.make([]M{svcN("web", "/stack/web", "", nil), svcN("blog", "/stack/blog", "", nil)}, opt)
		clock := u.now
		running := func() bool { return page.Running(b.pageDir(), time.Now(), time.Minute) }
		u.now = func() int64 { seen = seen || running(); return clock() }
		if _, err := u.Cycle(false, names, false); err != nil {
			t.Fatal(err)
		}
		return seen, running()
	}
	if seen, after := during(nil, mk{}); !seen || after {
		t.Errorf("passage complet : dit pendant %v, encore après %v", seen, after)
	}
	if seen, _ := during([]string{"web"}, mk{}); seen {
		t.Error("une sélection n'écrit pas l'instantané : rien n'arrive")
	}
	if seen, _ := during(nil, mk{NoSave: true}); seen {
		t.Error("une simulation n'écrit rien")
	}
}
