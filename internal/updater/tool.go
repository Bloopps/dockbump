package updater

import (
	"errors"
	"strings"

	"github.com/Bloopps/dockbump/internal/selfupdate"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Mise à jour de dockbump lui-même (réglage « maj_dockbump »). Par défaut, une nouvelle version est annoncée, une fois. En
// « auto », elle est installée après le délai, dans la plage horaire, et seulement si elle est de la même lignée
// (selfupdate.SameLine) : une version qui peut demander une action reste annoncée.

// toolPoll : au plus une lecture de la dernière release par période.
const toolPoll = 6 * 3600

// Tool : ce que le passage sait du programme en cours. nil : rien n'est vérifié (tests du cœur).
type Tool struct {
	Current  string // version en cours (« v1.2.3 » ; une compilation locale n'est jamais comparée)
	Arch     string // architecture des binaires (« amd64 »)
	Mode     string // auto, notify ou manual
	Cooldown int64
	Window   textutil.Window
	// Install remplace le programme par celui de cette release. nil : le programme en cours n'est pas celui du passage automatique.
	Install func(tag string) error
}

// toolUpdate annonce ou installe une nouvelle version de l'outil. Renvoie faux si une installation a été refusée ou a échoué.
func (u *Updater) toolUpdate(apply bool) bool {
	t := u.tool
	u.toolError = ""
	if t == nil || t.Mode == "manual" {
		return true
	}
	if _, released := selfupdate.ParseTag(t.Current); !released {
		return true
	}
	rel := u.toolRelease(false)
	if rel == nil || !selfupdate.Newer(rel.Tag, t.Current) {
		return true
	}
	move := strings.TrimPrefix(t.Current, "v") + " → " + strings.TrimPrefix(rel.Tag, "v")
	link := "https://github.com/" + selfupdate.Repo + "/releases/tag/" + rel.Tag
	announce := func(why string) bool {
		u.add(secNew, Fact{Mark: MarkReady, Who: "dockbump", Text: move + why, More: []string{"sudo dockbump update", link}})
		u.alert(false, []string{"dockbump:" + rel.Tag}, "dockbump "+move+why, "Pour l'installer : sudo dockbump update\n"+link, "info", "dockbump", "outil")
		return true
	}
	switch {
	case !t.installs() || (!apply && u.passage == "check"): // minuteur en observation : rien ne s'installera seul
		return announce("")
	case !selfupdate.SameLine(rel.Tag, t.Current):
		return announce(" (version majeure : lisez ses notes avant de l'installer)")
	}
	wait := func(text string) bool {
		u.log("  dockbump " + move + " : " + text)
		u.add(secNew, Fact{Mark: MarkWait, Who: "dockbump", Text: move + " · " + text})
		return true
	}
	if left := rel.Ready + t.Cooldown - u.now(); left > 0 {
		return wait("installation dans " + textutil.FmtDuration(left))
	}
	if !textutil.InWindow(t.Window, u.minutes()) {
		return wait("prête, sera installée dans la plage horaire")
	}
	if !apply || u.run.DryRun() {
		return wait("prête, sera installée à la prochaine vérification automatique")
	}
	// relue juste avant : une release retirée ou dont les fichiers ont changé depuis n'est pas installée
	if now := u.toolRelease(true); now == nil || now.Tag != rel.Tag || now.Ready != rel.Ready {
		return wait("la version publiée a changé ou n'a pas pu être relue. Nouvel essai à la prochaine vérification")
	}
	err := t.Install(rel.Tag)
	var dl *selfupdate.DownloadError
	switch {
	case errors.As(err, &dl): // réseau : rien n'est remplacé, on réessaie sans déranger
		u.add(secCheck, Fact{Mark: MarkWarn, Who: "dockbump", Text: move + " : " + textutil.CleanText(err.Error(), 200) + ". Nouvel essai à la prochaine vérification"})
		return true
	case err != nil:
		text := textutil.CleanText(err.Error(), 300)
		u.toolError = text
		u.done(MarkFail, "dockbump", move+" : installation échouée, l'ancienne version reste en place ("+text+")", nil)
		u.alert(false, []string{"dockbump-echec:" + rel.Tag + ":" + text}, "dockbump "+move+" : non installée",
			"L'ancienne version reste en place.\n"+text+"\n"+link, "error", "dockbump", "echec")
		return false
	}
	u.state.ToolDone = &state.ToolDone{At: u.now(), From: t.Current, To: rel.Tag}
	u.report.Add("maj", "dockbump : "+move, link, "ok")
	u.done(MarkOK, "dockbump", move, []string{link})
	return true
}

// toolRelease : la dernière release publiée de l'outil, en cache (toolPoll) sauf si fresh. nil : aucune, ou illisible.
func (u *Updater) toolRelease(fresh bool) *state.ToolRelease {
	rec, now := u.state.Tool, u.now()
	if rec == nil {
		rec = &state.ToolRelease{}
	}
	if !fresh && rec.Tag != "" && now-rec.Fetched < toolPoll {
		return rec
	}
	if !fresh && u.quota().down { // dit pour toutes les lectures (githubFacts)
		u.quota().miss(rec.Fetched, rec.Tag != "")
		return nil
	}
	if !fresh && !u.mayRead(selfupdate.Repo+"/latest", "latest") { // part de l'heure dépensée : à son tour, comme les listes
		if rec.Tag == "" {
			return nil
		}
		return rec
	}
	code, body, etag := u.askGithub("/repos/"+selfupdate.Repo+"/releases/latest", rec.Etag)
	switch {
	case code == 304 && rec.Tag != "":
		cp := *rec
		cp.Fetched = now
		u.state.Tool = &cp
		return &cp
	case code == 404: // aucune release publiée
		u.state.Tool = nil
		return nil
	case code == 200:
		tag, ready, err := parseToolRelease(body, selfupdate.Asset(u.tool.Arch))
		if err != nil {
			u.state.Tool = nil
			u.add(secCheck, Fact{Mark: MarkWarn, Who: "dockbump", Text: "dernière version illisible (" + err.Error() + ")"})
			return nil
		}
		u.state.Tool = &state.ToolRelease{Etag: etag, Fetched: now, Ready: ready, Tag: tag}
		return u.state.Tool
	}
	if throttled(code) {
		u.quota().miss(rec.Fetched, rec.Tag != "")
		return nil
	}
	u.add(secCheck, Fact{Mark: MarkWarn, Who: "dockbump", Text: githubDown(code) + ". Nouvel essai à la prochaine vérification"})
	return nil
}

// parseToolRelease lit une release : son étiquette, et l'heure depuis laquelle ses fichiers n'ont plus bougé. Un fichier remplacé après
// la publication fait repartir le délai de zéro.
func parseToolRelease(body any, asset string) (tag string, ready int64, err error) {
	m, _ := body.(map[string]any)
	tag, _ = m["tag_name"].(string)
	if _, ok := selfupdate.ParseTag(tag); !ok {
		return "", 0, errors.New("tag de release inattendu")
	}
	if textutil.Truthy(m["draft"]) || textutil.Truthy(m["prerelease"]) {
		return "", 0, errors.New("pré-version")
	}
	date := func(v any) bool {
		s, _ := v.(string)
		at, ok := textutil.ParseISO(strings.ReplaceAll(s, "Z", "+00:00"))
		ready = max(ready, at)
		return ok
	}
	if !date(m["published_at"]) {
		return "", 0, errors.New("date de publication absente")
	}
	missing := map[string]bool{asset: true, "SHA256SUMS": true}
	list, _ := m["assets"].([]any)
	for _, a := range list {
		f, _ := a.(map[string]any)
		name, _ := f["name"].(string)
		if missing[name] && date(f["updated_at"]) {
			delete(missing, name)
		}
	}
	if len(missing) > 0 {
		return "", 0, errors.New("fichiers de la release absents")
	}
	return tag, ready, nil
}
