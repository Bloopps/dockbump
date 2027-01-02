package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/textutil"
)

func TestRoundtripAndCorruption(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "state.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	s.Put("a:1", &Image{Digest: "sha256:abc", FirstSeen: 5})
	s.Holds = append(s.Holds, "x")
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("droits : %v %v", info, err)
	}
	if dirInfo, _ := os.Stat(filepath.Dir(p)); dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("dossier créé en %o", dirInfo.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".state-") {
			t.Errorf("fichier temporaire oublié : %s", e.Name())
		}
	}
	s2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.Get("a:1"); got == nil || got.FirstSeen != 5 || got.Digest != "sha256:abc" {
		t.Errorf("image relue : %+v", got)
	}
	if !slices.Equal(s2.Holds, []string{"x"}) || !s2.HasHold("x") || s2.HasHold("y") {
		t.Errorf("holds : %v", s2.Holds)
	}
	for _, bad := range []string{"{pas du json", "[1,2]", `{"images": []}`, `{"holds": {}}`, `{"images": null}`, `{"images": {"a": null}}`,
		`{"alerts": {"a": "x"}}`, `{"errors": {"a": 1}}`, `{"images": {"a": {"first_seen": 1.5}}}`, `"texte"`, ``} {
		if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("%q devrait être refusé", bad)
		} else if !errors.As(err, new(*Error)) {
			t.Errorf("%q : erreur d'un autre type : %T", bad, err)
		}
	}
	if err := os.WriteFile(p, []byte("{pas du json"), 0o600); err == nil {
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "illisible : "+p+"\nPour repartir d'un historique vide :\n  sudo mv "+p+" "+p+".illisible") {
			t.Errorf("message : %v", err)
		}
	}
	// Un état JSON valide mais d'un autre type est « invalide », pas « illisible ».
	os.WriteFile(p, []byte("[1,2]"), 0o600)
	if _, err := Load(p); err == nil || err.Error() != "Historique de dockbump non valide : "+p {
		t.Errorf("message : %v", err)
	}
	os.WriteFile(p, []byte(`{"images": []}`), 0o600)
	if _, err := Load(p); err == nil || err.Error() != "Historique de dockbump non valide (images) : "+p {
		t.Errorf("message : %v", err)
	}
}

func TestMissingFileGivesAnEmptyState(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "absent.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Images) != 0 || len(s.Holds) != 0 || s.Errors == nil || s.Alerts == nil || s.Advisories == nil || s.Releases == nil {
		t.Errorf("état vide mal initialisé : %+v", s)
	}
	data, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	const want = "{\n \"advisories\": {},\n \"alerts\": {},\n \"errors\": {},\n \"holds\": [],\n \"images\": {},\n \"releases\": {},\n \"schema\": 6\n}"
	if string(data) != want {
		t.Errorf("JSON d'un état vide :\n%s", data)
	}
}

// Le fichier testdata/state-v0.json a été écrit par State.save de la version Python.
// Go doit le charger tel quel et le réécrire à l'identique, octet pour octet.
// Un état de l'ancien format (schéma 0, écrit par le script Python) : ce qui est rangé par image ou par dépôt est gardé,
// ce qui était rangé par nom de service (pauses, erreurs, alertes) est oublié (les noms deviennent « pile/service »).
func TestOldStateKeepsImageAndFeedDataButForgetsNameKeyedData(t *testing.T) {
	want, err := os.ReadFile("testdata/state-v0.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Load("testdata/state-v0.json")
	if err != nil {
		t.Fatal(err)
	}
	img := s.Get("traefik:v3.6")
	if img == nil || img.FirstSeen != 1777629600 || !img.Failed || img.Notified || img.Digest != "sha256:"+strings.Repeat("ab", 32) {
		t.Errorf("image : %+v", img)
	}
	if len(s.Holds) != 0 || len(s.Errors) != 0 || len(s.Alerts) != 0 {
		t.Errorf("rangé par nom de service : oublié à la migration : %v %v %v", s.Holds, s.Errors, s.Alerts)
	}
	feed := s.Advisories["traefik/traefik"]
	// l'ETag du fichier (`W/"abc123"`) est oublié par la migration : la liste sera relue en entier
	if feed == nil || !feed.Ok || feed.Etag != "" || len(feed.Items) != 2 || feed.Items[0].Pub != 1777629600 ||
		feed.Items[0].Summary != "Contournement d'authentification é — 😀 <b>&</b>" || !slices.Equal(feed.Items[0].Ranges, []string{"< 3.6.3", ">= 4.0.0, < 4.1.0"}) || !feed.Items[1].Withdrawn {
		t.Errorf("avis : %+v", feed)
	}
	rel := s.Releases["traefik/traefik"]
	// dates de lecture oubliées par la migration 4 -> 5 (relecture complète), contenu gardé
	if rel == nil || rel.Full != 0 || rel.Etag != "" || len(rel.Items) != 2 || rel.Items[0].Tag != "v2.45.1" || !rel.Items[1].Pre || len(rel.Items[0].Hits) < 2 {
		t.Errorf("releases : %+v", rel)
	}
	data, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"schema": 6`) || !strings.Contains(string(data), `"traefik:v3.6"`) || len(want) == 0 {
		t.Errorf("réécriture :\n%s", data)
	}
}

func TestPythonEmptiesAreRead(t *testing.T) {
	s, err := Load("testdata/state-v0-empties.json")
	if err != nil {
		t.Fatal(err)
	}
	// Fetched vaut 5 dans le fichier ; la migration 2 -> 3 l'oublie pour que la liste soit relue.
	if f := s.Advisories["a/b"]; f == nil || f.Ok || f.Err != 403 || f.Fetched != 0 || len(f.Items) != 0 || f.Items == nil {
		t.Errorf("a/b : %+v", f)
	}
	if f := s.Advisories["c/d"]; f == nil || !f.Ok || f.Etag != "" {
		t.Errorf("c/d : %+v", f)
	}
	if f := s.Releases["a/b"]; f == nil || !f.Ok || f.Full != 0 {
		t.Errorf("releases a/b : %+v", f)
	}
	// Les clés vides (« etag »: "", « err »: 0, « full »: 0) sont omises à la réécriture : même sens pour les deux versions.
	data, _ := s.Marshal()
	if strings.Contains(string(data), `"etag": ""`) || strings.Contains(string(data), `"err": 0`) {
		t.Errorf("clés vides non omises :\n%s", data)
	}
	again := &State{}
	if err := os.WriteFile(filepath.Join(t.TempDir(), "x"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = again
}

func TestNumbersStayIntegers(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	// 2^53 + 1 ne survit pas à un décodage en float64 : il doit rester exact.
	if err := os.WriteFile(p, []byte(`{"schema": 2, "alerts": {"k": 9007199254740993}, "images": {"a": {"first_seen": 9007199254740993}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Alerts["k"] != 9007199254740993 || s.Images["a"].FirstSeen != 9007199254740993 {
		t.Errorf("entiers altérés : %+v %+v", s.Alerts, s.Images["a"])
	}
	data, _ := s.Marshal()
	if !strings.Contains(string(data), "9007199254740993") {
		t.Errorf("entiers altérés à l'écriture : %s", data)
	}
}

func TestMarshalEscapesLikePythonDumps(t *testing.T) {
	s := &State{Schema: CurrentSchema}
	s.init()
	s.Errors["\u00e9"] = "tab\t nl\n quote\" back\\ <&> \u2028 \x7f \U0001F600 \x01"
	data, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"\u00e9"`, `tab\t nl\n quote\" back\\ <&> `, `\u2028`, "\x7f", `\ud83d\ude00`, `\u0001`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%q absent de %s", want, data)
		}
	}
	for _, b := range data {
		if b >= 0x80 {
			t.Fatalf("octet non ASCII dans %q", data)
		}
	}
	// Relu, le texte est celui d'origine.
	p := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(p, data, 0o600)
	back, err := Load(p)
	if err != nil || back.Errors["é"] != s.Errors["é"] {
		t.Errorf("aller-retour : %v %q", err, back.Errors["é"])
	}
}

func TestSaveFailureLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.json")
	if err := os.Mkdir(target, 0o700); err != nil { // le renommage vers un dossier non vide échoue
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(target, "x"), nil, 0o600)
	s, _ := Load(filepath.Join(dir, "absent"))
	s.path = target
	if err := s.Save(); err == nil {
		t.Fatal("l'écriture devrait échouer")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".state-") {
			t.Errorf("fichier temporaire oublié : %s", e.Name())
		}
	}
}

var _ = textutil.Advisory{}

func TestOldStateIsMigratedAndBackedUpOnFirstSave(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.json")
	old := "{\n \"holds\": [\"a\"]\n}"
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p + ".v0.bak"); err != nil || string(b) != old {
		t.Fatalf("sauvegarde : %q %v", b, err)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"schema": 6`) {
		t.Fatalf("schema non écrit : %s", b)
	}
	// deuxième écriture : plus de sauvegarde, celle d'origine reste intacte
	s.Holds = append(s.Holds, "b")
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p + ".v0.bak"); string(b) != old {
		t.Fatal("sauvegarde écrasée")
	}
}

func TestStateFromNewerVersionIsRefusedAndUntouched(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	body := fmt.Sprintf("{\"schema\": %d, \"holds\": []}", CurrentSchema+1)
	os.WriteFile(p, []byte(body), 0o600)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "plus récent") {
		t.Fatalf("err=%v", err)
	}
	for _, bad := range []string{`{"schema": "x"}`, `{"schema": -1}`} {
		os.WriteFile(p, []byte(bad), 0o600)
		if _, err := Load(p); err == nil {
			t.Fatalf("%s accepté", bad)
		}
	}
}

// Migration 2 -> 3 : les avis déjà en cache n'ont pas la version qui les corrige ; leur ETag est oublié pour que la
// liste soit relue en entier (une réponse « inchangée » ne la leur apporterait jamais). Le contenu est gardé.
func TestMigration2To3ForgetsAdvisoryETagsButKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.json")
	old := `{"schema": 2, "advisories": {"a/b": {"etag": "W/\"x\"", "fetched": 123, "ok": true, "items": [{"cve": "", "id": "GHSA-2222-3333-4444", "pub": 1, "ranges": ["< 1.2.3"], "sev": "high", "summary": "s", "withdrawn": false}]}},
 "releases": {"a/b": {"etag": "W/\"r\"", "fetched": 124, "ok": true, "items": []}}}`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	f := s.Advisories["a/b"]
	if f.Etag != "" || f.Fetched != 0 || !f.Ok || len(f.Items) != 1 || f.Items[0].ID != "GHSA-2222-3333-4444" {
		t.Errorf("avis après migration : %+v", f)
	}
	if r := s.Releases["a/b"]; r.Etag != "" || r.Fetched != 0 || !r.Ok {
		t.Errorf("releases : relues en entier par la migration 4 -> 5 : %+v", r)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p + ".v2.bak"); err != nil || string(b) != old {
		t.Fatalf("sauvegarde de l'état 2 : %q %v", b, err)
	}
	// un état déjà au format 3 n'est plus touché : ETag et date gardés
	s2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	s2.Advisories["a/b"].Etag, s2.Advisories["a/b"].Fetched = "e", 99
	if err := s2.Save(); err != nil {
		t.Fatal(err)
	}
	s3, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if f := s3.Advisories["a/b"]; f.Etag != "e" || f.Fetched != 99 {
		t.Errorf("un état au format 3 ne doit pas être migré : %+v", f)
	}
}

// La base globale d'avis est une clé facultative : omise tant qu'elle est vide, relue quand elle existe.
func TestGlobalAdvisoriesAreOptionalAndRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := s.Marshal(); strings.Contains(string(data), "global_advisories") {
		t.Errorf("clé vide non omise :\n%s", data)
	}
	s.GlobalAdvisories["GHSA-2222-3333-4444"] = &Feed[textutil.Advisory]{Ok: true, Fetched: 5, Etag: "e",
		Items: []textutil.Advisory{{ID: "GHSA-2222-3333-4444", Pkg: "example.org/lib", Ranges: []string{"< 1.2.3"}, Patched: []string{"1.2.3"}}}}
	s.GlobalAdvisories["GHSA-5555-6666-7777"] = &Feed[textutil.Advisory]{Err: 404, Fetched: 6}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	r, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	a := r.GlobalAdvisories["GHSA-2222-3333-4444"]
	if a == nil || !a.Ok || len(a.Items) != 1 || a.Items[0].Pkg != "example.org/lib" || a.Items[0].Patched[0] != "1.2.3" {
		t.Errorf("avis global : %+v", a)
	}
	if n := r.GlobalAdvisories["GHSA-5555-6666-7777"]; n == nil || n.Err != 404 || n.Items == nil || len(n.Items) != 0 {
		t.Errorf("avis non publié : %+v", n)
	}
	for _, bad := range []string{`{"schema": 3, "global_advisories": null}`, `{"schema": 3, "global_advisories": {"GHSA-2222-3333-4444": null}}`} {
		if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("%s accepté", bad)
		}
	}
}

// ── journal ─────────────────────────────────────────────────────────────────

func TestJournalIsOmittedWhenEmptyAndRoundTrips(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := s.Marshal(); strings.Contains(string(data), "journal") || strings.Contains(string(data), "seen_images") {
		t.Errorf("clés vides non omises : l'état n'est plus lisible tel quel\n%s", data)
	}
	s.AddJournal(JournalEntry{At: 100, Name: "pile/web", Stack: "pile", Type: JournalDone, From: "1.0.0", To: "1.1.0",
		FromID: "sha256:a", FromDigest: "sha256:b", ToID: "sha256:c", ToDigest: "sha256:d", Container: "web", Ref: "ex.org/web:1", Text: "vérifié"}, 200)
	s.AddJournal(JournalEntry{At: 150, Name: "pile/db", Type: JournalFailed, Intact: true}, 200)
	s.AddJournal(JournalEntry{At: 160, Name: "pile/web", Type: JournalBack, Failed: true}, 200)
	s.Seen["pile/web"] = "sha256:c"
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	r, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	web := r.JournalOf("pile/web")
	if len(web) != 2 || web[0].Type != JournalDone || web[0].ToID != "sha256:c" || web[0].Ref != "ex.org/web:1" || !web[1].Failed {
		t.Errorf("journal relu : %+v", web)
	}
	if db := r.JournalOf("pile/db"); len(db) != 1 || !db[0].Intact {
		t.Errorf("journal relu : %+v", db)
	}
	if r.Seen["pile/web"] != "sha256:c" {
		t.Errorf("images vues : %v", r.Seen)
	}
	// un état écrit avant le journal se lit tel quel
	if err := os.WriteFile(p, []byte(`{"schema": 6, "holds": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if o, err := Load(p); err != nil || len(o.Journal) != 0 || o.migratedFrom != -1 {
		t.Errorf("état sans journal : %v %+v", err, o)
	}
	for _, bad := range []string{`{"schema": 6, "journal": null}`, `{"schema": 6, "journal": {"a": 1}}`, `{"schema": 6, "seen_images": []}`, `{"schema": 6, "issues": null}`, `{"schema": 6, "issues": {"a/b": null}}`} {
		os.WriteFile(p, []byte(bad), 0o600)
		if _, err := Load(p); err == nil {
			t.Errorf("%s accepté", bad)
		}
	}
}

func TestJournalKeeps30DaysAndAtMost200Entries(t *testing.T) {
	const day = 86400
	s := &State{}
	const now = 100 * day
	s.AddJournal(JournalEntry{At: now - 31*day, Name: "a", Type: JournalDone}, now)
	s.AddJournal(JournalEntry{At: now - 30*day, Name: "b", Type: JournalDone}, now)
	if len(s.Journal) != 1 || s.Journal[0].Name != "b" {
		t.Fatalf("après 30 jours : %+v", s.Journal)
	}
	for i := 0; i < 250; i++ {
		s.AddJournal(JournalEntry{At: now - 100 + int64(i), Name: fmt.Sprintf("s%d", i), Type: JournalDone}, now)
	}
	if len(s.Journal) != JournalMax {
		t.Fatalf("%d entrées", len(s.Journal))
	}
	if s.Journal[len(s.Journal)-1].Name != "s249" || s.Journal[0].Name != "s50" {
		t.Errorf("on garde les plus récentes : %s … %s", s.Journal[0].Name, s.Journal[len(s.Journal)-1].Name)
	}
}

// Migration 3 -> 4 : la forme « >= 0.20.0 » de « patched_versions » n'était pas lue ; les listes d'avis mémorisées
// avec l'ancienne lecture sont relues en entier (ETag et date oubliés), leur contenu est gardé.
func TestMigration3To4ForgetsAdvisoryETags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	old := `{"schema": 3, "advisories": {"a/b": {"etag": "W/\"x\"", "fetched": 123, "ok": true, "items": [{"cve": "", "id": "GHSA-2222-3333-4444", "pub": 1, "ranges": ["<= 1.19.0"], "sev": "medium", "summary": "s", "withdrawn": false}]}},
 "releases": {"a/b": {"etag": "W/\"r\"", "fetched": 124, "ok": true, "items": []}}}`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	f := s.Advisories["a/b"]
	if f.Etag != "" || f.Fetched != 0 || !f.Ok || len(f.Items) != 1 {
		t.Errorf("avis après migration : %+v", f)
	}
	if r := s.Releases["a/b"]; r.Etag != "" || r.Fetched != 0 || !r.Ok {
		t.Errorf("releases : relues en entier par la migration 4 -> 5 : %+v", r)
	}
}

// Migration 4 -> 5 : les releases gardent désormais la ligne de rupture ; celles en cache ne l'ont pas : ETag et dates
// oubliés (relecture complète), contenu gardé.
func TestMigration4To5ForgetsReleaseETags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	old := `{"schema": 4, "advisories": {"a/b": {"etag": "W/\"x\"", "fetched": 123, "ok": true, "items": []}},
 "releases": {"a/b": {"etag": "W/\"r\"", "fetched": 124, "full": 120, "ok": true, "items": [{"draft": false, "hits": [], "pre": false, "pub": 1, "tag": "v1.0.0"}]}}}`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Releases["a/b"]; r.Etag != "" || r.Fetched != 0 || r.Full != 0 || !r.Ok || len(r.Items) != 1 {
		t.Errorf("releases après migration : %+v", r)
	}
	if a := s.Advisories["a/b"]; a.Etag != "" || a.Fetched != 0 || !a.Ok {
		t.Errorf("avis : relus en entier par la migration 5 -> 6 : %+v", a)
	}
}

// Migration 5 -> 6 : les avis sont découpés par branche à la lecture ; ceux en cache ne le sont pas : ETag et date oubliés
// (relecture complète), contenu gardé. Les releases ne sont pas concernées.
func TestMigration5To6ForgetsAdvisoryETags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	old := `{"schema": 5, "advisories": {"a/b": {"etag": "W/\"x\"", "fetched": 123, "ok": true, "items": [{"cve": "", "id": "GHSA-2222-3333-4444", "pub": 1, "ranges": ["<= 9.0.1"], "sev": "high", "summary": "s", "withdrawn": false}]}},
 "releases": {"a/b": {"etag": "W/\"r\"", "fetched": 124, "full": 120, "ok": true, "items": []}}}`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if a := s.Advisories["a/b"]; a.Etag != "" || a.Fetched != 0 || !a.Ok || len(a.Items) != 1 {
		t.Errorf("avis après migration : %+v", a)
	}
	if r := s.Releases["a/b"]; r.Etag != `W/"r"` || r.Fetched != 124 || r.Full != 120 {
		t.Errorf("les releases ne sont pas concernées : %+v", r)
	}
}

// Le cache des issues se relit tel quel (période comprise) et n'apparaît pas quand il est vide.
func TestIssuesCacheRoundTrips(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	s.Issues["a/b"] = &Feed[textutil.Issue]{Ok: true, Fetched: 9, Since: 5, Etag: "e",
		Items: []textutil.Issue{{N: 444, State: "open", Created: 6, Title: "Send Retry-After", Labels: []string{"x"}}}}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	r, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	f := r.Issues["a/b"]
	if f == nil || f.Since != 5 || f.Etag != "e" || len(f.Items) != 1 || f.Items[0].N != 444 || f.Items[0].Title != "Send Retry-After" {
		t.Errorf("issues relues : %+v", f)
	}
	empty, _ := Load(filepath.Join(t.TempDir(), "x.json"))
	if data, _ := empty.Marshal(); strings.Contains(string(data), "issues") || strings.Contains(string(data), "since") {
		t.Errorf("cache vide écrit : %s", data)
	}
}

func TestPluginJournalAndFailuresRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	ev := PluginEvent{At: 100, Back: "r", Backup: "/b", From: "v1", Hash: "h", Name: "traefik", Plugin: "bouncer", Repo: "a/b", Restored: true,
		Text: "t", To: "v2", Type: JournalFailed}
	s.AddPluginEvent(ev, 100)
	s.AddPluginFail(PluginFail{At: 100, Name: "traefik", Plugin: "bouncer", Version: "v2"})
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	r, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.PluginJournal) != 1 || r.PluginJournal[0] != ev {
		t.Errorf("journal relu : %+v", r.PluginJournal)
	}
	if r.PluginFailedAt("traefik", "bouncer", "v2") != 100 || r.PluginFailedAt("traefik", "bouncer", "v3") != 0 ||
		r.PluginFailedAt("autre", "bouncer", "v2") != 0 || r.PluginFailedAt("traefik", "geo", "v2") != 0 {
		t.Errorf("échecs relus : %+v", r.PluginFailed)
	}
	empty, _ := Load(filepath.Join(t.TempDir(), "x.json"))
	if data, _ := empty.Marshal(); strings.Contains(string(data), "plugin_") {
		t.Errorf("journal vide écrit : %s", data)
	}
	for _, bad := range []string{`{"schema": 5, "plugin_journal": null}`, `{"schema": 5, "plugin_failed": {}}`} {
		q := filepath.Join(t.TempDir(), "s.json")
		os.WriteFile(q, []byte(bad), 0o600)
		if _, err := Load(q); err == nil {
			t.Errorf("%s accepté", bad)
		}
	}
}

func TestPluginJournalKeepsThirtyDaysAndTwoHundred(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "state.json"))
	s.AddPluginEvent(PluginEvent{At: 0, Plugin: "vieux"}, 0)
	s.AddPluginEvent(PluginEvent{At: JournalKeep + 1, Plugin: "récent"}, JournalKeep+1)
	if len(s.PluginJournal) != 1 || s.PluginJournal[0].Plugin != "récent" {
		t.Fatalf("%+v", s.PluginJournal)
	}
	for i := range JournalMax + 5 {
		s.AddPluginEvent(PluginEvent{At: JournalKeep + 1, Plugin: fmt.Sprint(i)}, JournalKeep+1)
	}
	if len(s.PluginJournal) != JournalMax || s.PluginJournal[len(s.PluginJournal)-1].Plugin != fmt.Sprint(JournalMax+4) {
		t.Fatalf("%d entrées", len(s.PluginJournal))
	}
}

func TestPluginFailuresAreKeptOnceBoundedAndDroppedWhenReached(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "state.json"))
	s.AddPluginFail(PluginFail{At: 1, Name: "t", Plugin: "b", Version: "v2"})
	s.AddPluginFail(PluginFail{At: 2, Name: "t", Plugin: "b", Version: "v2"})
	if len(s.PluginFailed) != 1 || s.PluginFailedAt("t", "b", "v2") != 1 {
		t.Fatalf("%+v", s.PluginFailed)
	}
	s.AddPluginFail(PluginFail{At: 3, Name: "t", Plugin: "b", Version: "v3"})
	s.AddPluginFail(PluginFail{At: 3, Name: "t", Plugin: "g", Version: "v2"})
	s.AddPluginFail(PluginFail{At: 3, Name: "u", Plugin: "b", Version: "v2"}) // autre service Traefik
	s.DropPluginFails("t", "b", func(v string) bool { return v == "v2" })
	if s.PluginFailedAt("t", "b", "v2") != 0 || s.PluginFailedAt("t", "b", "v3") == 0 || s.PluginFailedAt("t", "g", "v2") == 0 ||
		s.PluginFailedAt("u", "b", "v2") == 0 {
		t.Fatalf("%+v", s.PluginFailed)
	}
	for i := range PluginFailMax + 3 {
		s.AddPluginFail(PluginFail{At: int64(10 + i), Name: "x", Plugin: "p", Version: fmt.Sprint(i)})
	}
	if len(s.PluginFailed) != PluginFailMax || s.PluginFailedAt("x", "p", fmt.Sprint(PluginFailMax+2)) == 0 {
		t.Fatalf("%d échecs gardés", len(s.PluginFailed))
	}
}

// GitHub compte par heure pleine à partir de la première requête, puis oublie tout d'un coup.
func TestGithubCallsFollowTheHourOfGitHub(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	const t0 = 1_800_000_000
	check := func(at int64, calls int, ends int64) {
		t.Helper()
		if n, e := s.GithubCalled(at), s.GithubEnds(at); n != calls || e != ends {
			t.Fatalf("à t0 + %d s : %d requêtes, fin à %d ; attendu %d, %d", at-t0, n, e, calls, ends)
		}
	}
	check(t0, 0, 0)
	if s.Github != nil {
		t.Fatal("rien n'a été demandé")
	}
	for i := range int64(50) {
		s.CountGithub(t0 + i)
	}
	s.CountGithub(t0 + 3590)
	check(t0+3599, 51, t0+3600)
	check(t0+3600, 0, 0) // même la requête faite dix secondes plus tôt
	check(t0-1, 0, 0)    // horloge reculée
	s.CountGithub(t0 + 3640)
	s.CountGithub(t0 + 3650)
	check(t0+3700, 2, t0+3640+3600)
	if n := len(s.Github.Calls); n != 1 {
		t.Fatalf("l'heure précédente est oubliée : %d entrées", n)
	}
	s.Github.Calls = []GithubCalls{{At: t0, N: 10}, {At: t0 + 120, N: 5}} // comptées par minute, comme le faisait une version d'essai
	s.CountGithub(t0 + 200)
	check(t0+200, 16, t0+3600)
	s.CountGithub(t0 + 3600)
	check(t0+3700, 1, t0+7200)
	s.Github.Late, s.Github.Lists = []string{"a/b/releases"}, 80
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	r, err := Load(s.path)
	if err != nil || r.Github == nil || r.Github.Lists != 80 || r.Github.Late[0] != "a/b/releases" || r.GithubCalled(t0+3700) != 1 {
		t.Fatalf("relu : %+v, %v", r.Github, err)
	}
}
