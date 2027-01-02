package pagesrv

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/page"
)

// Jeux d'essai neutres de la page (aucune donnée d'un vrai serveur : exemple.fr, example.org, 192.0.2.x). Les heures sont
// relatives à `now`, pour que les décomptes et les installations prévues aient toujours quelque chose à montrer.
//
//	DOCKBUMP_PAGE_DEMO=/tmp/demos go test -count=1 -run TestWriteDemos ./internal/pagesrv
//
// écrit un dossier par jeu contenant page/page.json, prêt pour `dockbump page`.

var demoKinds = []string{"etats", "calme", "charge", "semaine", "plugins", "arret", "outil", "readme", "premiere", "premiere-faire"}

func ep(now time.Time, d time.Duration) int64 { return now.Add(d).Unix() }

func p(k, t string) page.Part               { return page.Part{K: k, T: t} }
func txt(t string) page.Part                { return p(page.PartText, t) }
func flaws(x page.Part) page.Part           { x.Flaws = true; return x }
func tag(t string) page.Part                { return p(page.PartTag, t) }
func at(k string, sec int64) page.Part      { return page.Part{K: k, At: sec} }
func link(t, url string) page.Part          { return page.Part{K: page.PartLink, T: t, URL: url} }
func f(parts ...page.Part) []page.Part      { return parts }
func say(l ...[]page.Part) [][]page.Part    { return l }
func ver(from, to string) page.Ver          { return page.Ver{From: from, To: to} }
func cur(v string) page.Ver                 { return page.Ver{Cur: v} }
func row(l string, v ...page.Part) page.Row { return page.Row{Label: l, Parts: v} }
func cmd(t string) page.Part                { return p(page.PartCmd, t) }

func quiet(name, v string) page.App {
	return page.App{Name: name, Kind: page.KindOK, Ver: cur(v), Tag: "latest", Sig: "ok"}
}

// toTag : un tag à changer dans le compose.
func toTag(from, to string) page.Row { return row("Tag", tag(from), txt(" → "), tag(to)) }

func demoVulns() *page.Vulns {
	return &page.Vulns{Groups: []page.VGroup{
		{Version: "2.3.5", Notes: page.ReleaseURL("example-org/wiki", "v2.3.5"), Items: []page.VItem{
			{Sev: page.SevHigh, Title: "Authentication bypass with a forged header", GHSA: "GHSA-vwx2-3456-789c", URL: page.AdvisoryURL("example-org/wiki", "GHSA-vwx2-3456-789c"),
				CVE: "CVE-2026-23456", CVEURL: page.CVEURL("CVE-2026-23456")}}},
		{Version: "2.4.1", Notes: page.ReleaseURL("example-org/wiki", "v2.4.1"), Items: []page.VItem{
			{Sev: page.SevCritical, Title: "Remote code execution when importing a page", GHSA: "GHSA-c2fg-hjmp-qrvw", URL: page.AdvisoryURL("example-org/wiki", "GHSA-c2fg-hjmp-qrvw")},
			{Sev: page.SevMedium, Title: "Attachments can be read outside of the uploads folder", GHSA: "GHSA-fgh2-3456-789c", URL: page.AdvisoryURL("", "GHSA-fgh2-3456-789c"), Dep: "libexample"},
			{Sev: page.SevLow, Title: "User name leaked in an error message", GHSA: "GHSA-2345-6789-cfgh", URL: page.AdvisoryURL("", "GHSA-2345-6789-cfgh")}},
			Cited: []string{"GHSA-jmpq-rvwx-2345"}}}}
}

// demoAuto : une nouvelle version que l'outil installera dans d.
func demoAuto(now time.Time, name, from, to string, d time.Duration) (page.App, page.Event) {
	t := ep(now, d)
	return page.App{Name: name, Kind: page.KindAuto, Ver: ver(from, to), Sig: "new|" + to,
		Say: say(f(txt("S'installe "), at(page.PartIn, t)), f(at(page.PartClock, t))), Halt: say(f(txt("Installation suspendue"))),
		Sheet: &page.Sheet{Rows: []page.Row{row("Tag", tag("latest"))}}}, page.Event{App: name, Name: name, At: t, Ver: ver(from, to)}
}

// demoTool : une nouvelle version de dockbump lui-même.
func demoTool(now time.Time) page.App {
	return page.App{Name: "dockbump", Kind: page.KindNew, Ver: ver("0.2.0", "0.2.1"), Sig: "new|dockbump,v0.2.1",
		Say: say(f(txt("Disponible depuis "), at(page.PartSince, ep(now, -5*time.Hour)))), Sheet: &page.Sheet{
			Rows: []page.Row{row("Notes", link("0.2.1", page.ReleaseURL("Bloopps/dockbump", "v0.2.1")))}}}
}

func demoSnapshot(kind string, now time.Time) *page.Snapshot {
	s := &page.Snapshot{Schema: page.Schema, Start: ep(now, -4*time.Minute), End: ep(now, -3*time.Minute), Cmd: "run",
		Settings: []string{"Installation : automatique après 3 jours, 6 h pour un correctif grave", "Notifications : Discord"},
		Timer:    &page.Timer{Active: "active", Next: ep(now, 52*time.Minute), Mode: "run"},
		Off: &page.Off{Sum: "1 application et 3 services", Items: []page.OffItem{{Name: "cloud/db", Why: "Base de données sans version précise"},
			{Name: "cloud/redis", Why: "Version figée dans le compose"}, {Name: "essai", Why: "Application arrêtée"}, {Name: "outils/site", Why: "Image construite sur ce serveur"}}}}
	soon := func(name, from, to string, d time.Duration) {
		a, e := demoAuto(now, name, from, to, d)
		s.Apps, s.Plan = append(s.Apps, a), append(s.Plan, e)
	}
	calm := func(names ...string) {
		for i, n := range names {
			s.Apps = append(s.Apps, quiet(n, fmt.Sprintf("%d.%d.0", i+1, 2*i)))
		}
	}
	green := func(title string, parts ...page.Part) page.Verdict {
		return page.Verdict{Tone: page.ToneGreen, Icon: page.IconCheck, Title: title, Parts: parts}
	}
	switch kind {
	case "calme":
		calm("blog", "cloud", "dns", "photos", "rss")
		s.Verdict, s.Off = green("Tout est à jour"), nil
	case "premiere", "premiere-faire": // juste après l'installation : la limite de GitHub retarde une partie de la lecture
		calm("agenda", "blog", "musique", "rss")
		s.Off = nil
		s.Verdict = page.Verdict{Tone: page.ToneBlue, Icon: page.IconClock, Title: "Première vérification en cours",
			Parts: f(txt("Failles pas encore lues pour 3 applications"), txt(", suite "), at(page.PartClock, s.Timer.Next))}
		if kind == "premiere-faire" {
			s.Verdict = page.Verdict{Tone: page.ToneRed, Icon: page.IconShield, Title: "2 applications à mettre à jour", Count: 2,
				Parts: f(txt("dont 1 pour la sécurité"), p(page.PartBreak, ""), txt("Première vérification en cours : failles pas encore lues pour 3 applications"))}
		}
	case "readme": // l'image du README : tout en « prévenir », comme après l'installation
		since := func(d time.Duration) page.Part { return at(page.PartSince, ep(now, -d)) }
		s.Apps = []page.App{
			{Name: "wiki", Kind: page.KindGrave, Ver: ver("2.3.4", "2.4.1"), Sig: "grave", Say: say(f(txt("Corrige "), flaws(txt("5 failles, ")), flaws(p(page.PartRed, "dont 2 graves"))), f(txt("depuis "), since(5*time.Hour))),
				Sheet: &page.Sheet{Rows: []page.Row{row("Tag", tag("2")), {Label: "Corrigées", Vulns: demoVulns()}}}},
			{Name: "photos", Kind: page.KindNew, Ver: ver("3.8.1", "3.8.2"), Sig: "new", Say: say(f(txt("Disponible depuis "), since(26*time.Hour))),
				Sheet: &page.Sheet{Rows: []page.Row{row("Tag", tag("3")), row("Notes", link("3.8.2", page.ReleaseURL("example-org/photos", "v3.8.2")))}}}}
		calm("agenda", "blog", "musique", "rss")
		s.Off, s.Settings = nil, []string{"Installation : à la main", "Notifications : Discord"}
		s.Verdict = page.Verdict{Tone: page.ToneRed, Icon: page.IconShield, Title: "2 applications à mettre à jour", Parts: f(txt("dont 1 pour la sécurité")), Count: 2}
	case "outil":
		calm("blog", "cloud", "dns", "photos", "rss")
		s.Apps, s.Off = append([]page.App{demoTool(now)}, s.Apps...), nil
		s.Verdict = page.Verdict{Tone: page.ToneBlue, Icon: page.IconUp, Title: "Nouvelle version de dockbump", Count: 1}
	case "charge":
		for i, h := range []float64{0.5, 1.2, 1.4, 1.6, 2.2, 3.1, 3.3, 5.5, 5.6, 5.7, 5.8, 5.9, 6, 8, 11, 15, 21} {
			soon(fmt.Sprintf("service-%02d", i+1), "1.0.0", "1.1.0", time.Duration(h*float64(time.Hour)))
		}
		calm("blog", "cloud")
		s.Verdict = green("Rien à faire", txt("Prochaine installation "), at(page.PartIn, s.Plan[0].At))
	case "semaine":
		soon("photos", "3.8.1", "3.8.2", 9*time.Hour+30*time.Minute)
		soon("wiki", "2.3.4", "2.4.1", 30*time.Hour)
		soon("cloud", "29.0.1", "29.1.0", 67*time.Hour)
		calm("blog")
		s.Verdict = green("Rien à faire", txt("Prochaine installation "), at(page.PartIn, s.Plan[0].At))
	case "plugins":
		repo := "example-org/plugin-auth"
		s.Apps = []page.App{{Name: "traefik", Kind: page.KindIssue, Sig: "issue|#331", Say: say(f(p(page.PartAmber, "1 issue"), txt(" depuis l'installation d'un plugin"))), Sheet: &page.Sheet{
			Items: []page.Item{
				{Name: "plugin-auth", Kind: page.KindIssue, Ver: ver("0.24.0", "0.25.1"), Say: say(f(p(page.PartAmber, "1 issue"), txt(" depuis l'installation"))), Rows: []page.Row{row("Installé", txt("le 20/12, surveillé jusqu'au 27/12")),
					{Label: "Issue", Issues: []page.Issue{{N: 331, Title: "Login loop after the update", URL: page.IssueURL(repo, 331)}}},
					row("Revenir", txt("à la 0.24.0 : "), cmd("sudo dockbump revert traefik/traefik --plugin auth")), row("Ignorer", cmd("sudo dockbump ignore-issue "+repo+"#331"))}},
				{Name: "plugin-headers", Kind: page.KindIssue, Ver: ver("1.8.1", "1.8.5"), Say: say(f(p(page.PartAmber, "Attendre"), txt(" : 2 issues signalées"))), Rows: []page.Row{row("Installation", p(page.PartAmber, "bloquée"), txt(" par 2 issues")),
					{Label: "Issues", Issues: []page.Issue{{N: 444, Title: "Crash on `reload`", URL: page.IssueURL(repo, 444)}, {N: 470, Title: "Headers dropped", URL: page.IssueURL(repo, 470), After: "1.8.5"}}},
					row("Ignorer", cmd("sudo dockbump ignore-issue example-org/plugin-headers#444"), p(page.PartBreak, ""), cmd("sudo dockbump ignore-issue example-org/plugin-headers#470"))}},
				{Name: "plugin-geo", Kind: page.KindAuto, Ver: ver("1.2.1", "1.2.2"), Say: say(f(txt("S'installe "), at(page.PartIn, ep(now, 5*time.Hour)))), Rows: []page.Row{{Label: "Installation", Plan: true, Parts: f(at(page.PartIn, ep(now, 5*time.Hour)), txt(", sauf issue bloquante"))}}}},
			Rest: []page.Svc{{Name: "traefik", Ver: "3.8.3", Tag: "v3"}}}}}
		s.Plan = []page.Event{{App: "traefik", Name: "plugin-geo", At: ep(now, 5*time.Hour), Ver: ver("1.2.1", "1.2.2")}}
		calm("blog", "cloud")
		s.Verdict = page.Verdict{Tone: page.ToneAmber, Icon: page.IconWarn, Title: "1 issue depuis une installation", Parts: f(txt("plugin-auth")), Count: 1}
	default: // etats, arret
		reason := p(page.PartRed, "conteneur arrêté 12 s après le démarrage (code 1)")
		s.Apps = []page.App{
			{Name: "blog", Kind: page.KindFail, Ver: ver("6.4.1", "6.4.2"), Sig: "fail", Say: say(f(p(page.PartRed, "Échec"), txt(" : 6.4.2 ne repart pas"))), Sheet: &page.Sheet{
				Rows: []page.Row{row("Tag", tag("6")), row("Problème", reason), row("Revenir", txt("à la 6.4.1 : "), cmd("sudo dockbump revert blog/web")), row("Journal", cmd("sudo docker logs --tail 50 blog-web")), {Label: "Historique", Hist: []page.Hist{{At: ep(now, -20*time.Hour), Text: "6.4.2 ne repart pas"}, {At: ep(now, -9*24*time.Hour), Text: "6.4.0 → 6.4.1"}}}}}},
			{Name: "wiki", Kind: page.KindGrave, Ver: ver("2.3.4", "2.4.1"), Sig: "grave", Say: say(f(txt("Corrige "), flaws(txt("5 failles, ")), flaws(p(page.PartRed, "dont 2 graves"))), f(at(page.PartIn, ep(now, 4*time.Hour+10*time.Minute)))),
				Halt: say(f(txt("Corrige "), flaws(txt("5 failles, ")), flaws(p(page.PartRed, "dont 2 graves"))), f(txt("installation suspendue"))), Sheet: &page.Sheet{
					Rows: []page.Row{row("Tag", tag("2")), {Label: "Installation", Plan: true, Parts: f(at(page.PartIn, ep(now, 4*time.Hour+10*time.Minute)), txt(", "), at(page.PartClock, ep(now, 4*time.Hour+10*time.Minute)))},
						{Label: "Corrigées", Vulns: demoVulns()}, row("Notes", link("2.4.1", page.ReleaseURL("example-org/wiki", "v2.4.1")))}}},
			{Name: "forum", Kind: page.KindSec, Ver: cur("6.1.0"), Sig: "sec", Say: say(f(flaws(txt("1 faille moyenne"))), f(txt("pas encore de correctif"))), Sheet: &page.Sheet{
				Rows: []page.Row{row("Tag", tag("latest")), row("À faire", txt("rien, aucune version ne la corrige encore")), {Label: "Faille", Vulns: &page.Vulns{Groups: []page.VGroup{{Items: []page.VItem{
					{Sev: page.SevMedium, Title: "Injection in the search engine", GHSA: "GHSA-pqrv-wx23-4567", URL: page.AdvisoryURL("example-org/forum", "GHSA-pqrv-wx23-4567")}}}}}}}}},
			{Name: "mail", Kind: page.KindNew, Ver: ver("4.3.0", "4.4.0"), Sig: "new", Say: say(f(txt("Tag à changer"))), Sheet: &page.Sheet{
				Rows: []page.Row{toTag("4.3.0", "v4.4.0"), row("Notes", link("4.4.0", page.ReleaseURL("example-org/mail", "v4.4.0")))}}},
			{Name: "photos", Kind: page.KindNew, Sig: "new", Say: say(f(txt("server : disponible depuis "), at(page.PartSince, ep(now, -3*time.Hour)))), Sheet: &page.Sheet{
				Items: []page.Item{{Name: "server", Kind: page.KindNew, Ver: page.Ver{Img: true}, Rows: []page.Row{row("Tag", tag("release")), row("Version", txt("non indiquée par l'image"))}}},
				Rest:  []page.Svc{{Name: "machine-learning", Ver: "3.4.3", Tag: "v3"}}}},
			{Name: "agenda", Kind: page.KindAsk, Ver: cur("1.29.2"), Sig: "ask", Say: say(f(flaws(txt("Faille à confirmer")), txt(" : deux dépôts possibles"))), Sheet: &page.Sheet{
				Rows: []page.Row{row("Tag", tag("latest")), {Label: "Faille", Vulns: &page.Vulns{Of: "example-org/agenda", Groups: []page.VGroup{{Version: "1.30.0", Notes: page.ReleaseURL("example-org/agenda", "v1.30.0"), Items: []page.VItem{
					{Sev: page.SevHigh, Title: "Stored XSS through the `title` of an event", GHSA: "GHSA-qrvw-2345-6789", URL: page.AdvisoryURL("example-org/agenda", "GHSA-qrvw-2345-6789")}}}}}},
					row("Possibles", txt("example-org/agenda"), p(page.PartBreak, ""), txt("example-org/calendar")),
					row("Choisir", cmd("sudo dockbump edit"), txt(" puis Services › web › Réglages avancés › Dépôt GitHub"))}}},
			{Name: "factures", Kind: page.KindPart, Sig: "part|jeton", Say: say(f(txt("Aucun suivi : jeton d'accès à ajouter"))), Sheet: &page.Sheet{Rows: []page.Row{row("Tag", tag("main")), row("Image", txt("privée sur registry.example.org")),
				row("Accès", txt("jeton en lecture seule : "), cmd("sudo dockbump login registry.example.org"))}}},
			{Name: "dns", Kind: page.KindPart, Ver: page.Ver{}, Sig: "part", Say: say(f(txt("Vérification impossible"))), Sheet: &page.Sheet{Rows: []page.Row{row("Problème", p(page.PartRed, "registre injoignable : délai dépassé (registry.example.org)"))}}},
			{Name: "notes", Kind: page.KindHold, Sig: "hold", Say: say(f(txt("En pause"))), Sheet: &page.Sheet{Rows: []page.Row{row("Tag", tag("1"))}}},
			{Name: "rss", Kind: page.KindOK, Ver: ver("2.17.0", "2.18.0"), Sig: "ok|1", Say: say(f(p(page.PartGreen, "8 failles corrigées"), txt(" "), at(page.PartClock, ep(now, -5*time.Hour)))), Sheet: &page.Sheet{
				Rows: []page.Row{row("Tag", tag("2")), row("Revenir", txt("à la 2.17.0 : "), cmd("sudo dockbump revert rss/rss"))}, Plain: true}},
			{Name: "cloud", Kind: page.KindOK, Ver: cur("29.0.1"), Sig: "ok|major", Say: say(f(txt("Version majeure 30.0.0")), f(txt("sortie le 21/12"))), Sheet: &page.Sheet{
				Rows: []page.Row{row("Tag", tag("29")), row("Majeure", link("30.0.0", page.ReleaseURL("example-org/cloud", "v30.0.0")), txt(", avec le tag "), tag("30"))},
				Rest: []page.Svc{{Name: "app", Ver: "29.0.1"}, {Name: "cron", Ver: "29.0.1"}}, Plain: true}},
			quiet("outils", "1.9.8"),
			{Name: "radio", Kind: page.KindOK, Ver: cur("4.0.2"), Tag: "4", Sig: "ok", Sheet: &page.Sheet{Rows: []page.Row{{Label: "Historique", Hist: []page.Hist{{At: ep(now, -30*time.Hour), Text: "4.0.1 → 4.0.2"}}}}, Plain: true}},
			{Name: "studio", Kind: page.KindGrave, Sig: "grave", Say: say(f(txt("Corrige "), flaws(p(page.PartRed, "1 faille grave")), txt(" dans cache")), f(txt("version majeure"))), Sheet: &page.Sheet{
				Items: []page.Item{
					{Name: "cache", Kind: page.KindGrave, Ver: ver("8.1.13", "9.2.2"), Say: say(f(txt("Corrige "), flaws(p(page.PartRed, "1 faille grave"))), f(txt("version majeure"))),
						Rows: []page.Row{toTag("8", "9"), row("Notes", link("9.2.2", page.ReleaseURL("example-org/cache", "9.2.2")))}},
					{Name: "server, worker", Kind: page.KindNew, Ver: ver("1.8.1", "1.8.3"), Say: say(f(txt("Tag à changer"))),
						Rows: []page.Row{toTag("v1.8.1", "v1.8.3"), row("Notes", link("1.8.3", page.ReleaseURL("example-org/studio", "v1.8.3")))}}},
				Rest: []page.Svc{{Name: "search", Ver: "2.45.5", Tag: "v2.45"}, {Name: "proxy", Ver: "3.8.3-alpine", Tag: "alpine"}}}},
		}
		s.Plan = []page.Event{{App: "wiki", Name: "wiki", At: ep(now, 4*time.Hour+10*time.Minute), Sec: true, Ver: ver("2.3.4", "2.4.1")}}
		s.Verdict = page.Verdict{Tone: page.ToneRed, Icon: page.IconFail, Title: "1 mise à jour a échoué", Parts: f(txt("et 2 applications à mettre à jour")), Count: 3}
		if kind == "arret" {
			s.Start, s.End, s.Timer.Next = ep(now, -200*time.Minute), ep(now, -199*time.Minute), ep(now, -140*time.Minute)
		}
	}
	return s
}

func TestWriteDemos(t *testing.T) {
	out := os.Getenv("DOCKBUMP_PAGE_DEMO")
	if out == "" {
		t.Skip("DOCKBUMP_PAGE_DEMO non défini")
	}
	for _, k := range demoKinds {
		if err := page.Write(filepath.Join(out, k, page.Dir), demoSnapshot(k, time.Now())); err != nil {
			t.Fatal(err)
		}
	}
}
