package page

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLinksAreBuiltOnlyFromValidatedIdentifiers(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{ReleaseURL("example/app", "v1.2.3"), "https://github.com/example/app/releases/tag/v1.2.3"},
		{ReleaseURL("Example-Org/app_2.x", "2026.12.11"), "https://github.com/Example-Org/app_2.x/releases/tag/2026.12.11"},
		{AdvisoryURL("example/app", "GHSA-2222-3333-4444"), "https://github.com/example/app/security/advisories/GHSA-2222-3333-4444"},
		{AdvisoryURL("", "GHSA-2222-3333-4444"), "https://github.com/advisories/GHSA-2222-3333-4444"},
		{CVEURL("CVE-2026-116587"), "https://www.cve.org/CVERecord?id=CVE-2026-116587"},
	} {
		if c.got != c.want {
			t.Errorf("obtenu %q, attendu %q", c.got, c.want)
		}
	}
}

func TestInvalidIdentifiersGiveNoLink(t *testing.T) {
	for _, repo := range []string{"", "example", "example/", "/app", "a/b/c", "example/app?x=1", "example/app#x", "exa mple/app", "../x/app",
		"example/..", "-bad/app", "example/app\n", "https://evil.example/x/app", "ex@mple/app"} {
		if ReleaseURL(repo, "v1.0.0") != "" || AdvisoryURL(repo, "GHSA-2222-3333-4444") != "" && repo != "" {
			t.Errorf("dépôt %q accepté", repo)
		}
	}
	for _, tag := range []string{"", "v1/../x", "v1?x=1", "v1 2", "v1#frag", "../../x", "v1\n", strings.Repeat("a", 80), "-v1", "v1%2e"} {
		if ReleaseURL("example/app", tag) != "" {
			t.Errorf("étiquette %q acceptée", tag)
		}
	}
	for _, id := range []string{"", "GHSA-1", "ghsa-2222-3333-4444", "GHSA-2222-3333-4444/x", "GHSA-2222-3333-444a", "GHSA-aaaa-bbbb-cccc", "../x", "GHSA-2222-3333-4444?x"} {
		if AdvisoryURL("", id) != "" || AdvisoryURL("example/app", id) != "" {
			t.Errorf("GHSA %q accepté", id)
		}
	}
	for _, id := range []string{"", "CVE-26-1", "cve-2026-1111", "CVE-2026-111", "CVE-2026-1111&x=1", "CVE-2026-1111 ", "CVE-2026-1111/../x"} {
		if CVEURL(id) != "" {
			t.Errorf("CVE %q accepté", id)
		}
	}
	if AdvisoryURL("../x", "GHSA-2222-3333-4444") != "" {
		t.Error("dépôt invalide accepté pour un avis")
	}
}

func TestOnlyExactReleaseURLsAreValid(t *testing.T) {
	if !ValidReleaseURL(ReleaseURL("example/app", "v1.0.0")) {
		t.Error("une adresse construite par l'outil doit être valide")
	}
	for _, u := range []string{"", "http://github.com/example/app/releases/tag/v1", "https://evil.example/example/app/releases/tag/v1",
		"https://github.com/example/app/releases/tag/v1?x=1", "https://github.com/example/app/releases/tag/v1/../x",
		"https://github.com/example/app/releases/tag/v1 ", "javascript:alert(1)", "https://github.com.evil.example/a/b/releases/tag/v1"} {
		if ValidReleaseURL(u) {
			t.Errorf("%q accepté", u)
		}
	}
}

func TestWriteIsAtomicReadableAndRoundTrips(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Dir)
	in := &Snapshot{Start: 100, End: 160, Cmd: "run", Exit: 1, Apps: []App{{Name: "web", Kind: KindSec, Ver: Ver{From: "1.0", To: "1.1"}, Say: [][]Part{{{K: PartIn, At: 500}}},
		Sheet: &Sheet{Rows: []Row{{Label: "Étiquette", Parts: []Part{{K: PartTag, T: "v3"}}}}}}},
		Off: &Off{Sum: "1 service", Items: []OffItem{{Name: "web/db", Why: "Image construite sur ce serveur"}}}, Settings: []string{"Notifications : Discord"}}
	if err := Write(dir, in); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, File))
	if err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("fichier : %v %v", st, err)
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o755 {
		t.Errorf("dossier en %v : le serveur de la page doit pouvoir le lire", d.Mode().Perm())
	}
	if list, _ := os.ReadDir(dir); len(list) != 1 {
		t.Errorf("fichier temporaire laissé : %v", list)
	}
	out, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	in.Schema = Schema // posé à l'écriture
	if !reflect.DeepEqual(in, out) {
		t.Errorf("lecture inexacte : %+v", out)
	}
	// une seconde écriture remplace la première
	in.Exit = 0
	if err := Write(dir, in); err != nil {
		t.Fatal(err)
	}
	if out, _ = Read(dir); out.Exit != 0 {
		t.Error("l'instantané n'a pas été remplacé")
	}
}

func TestReadRefusesAnUnknownFormatAndGarbage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, File), []byte(`{"schema": 99, "apps": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); !errors.Is(err, ErrSchema) {
		t.Errorf("format inconnu accepté : %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, File), []byte(`{"schema": 1, "apps": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); !errors.Is(err, ErrOld) {
		t.Errorf("format d'avant : %v, attendu ErrOld", err)
	}
	if err := os.WriteFile(filepath.Join(dir, File), []byte(`{pas du json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Error("JSON illisible accepté")
	}
	if _, err := Read(filepath.Join(dir, "absent")); err == nil {
		t.Error("dossier absent accepté")
	}
}

func TestRanksFollowTheGravityOrder(t *testing.T) {
	order := []string{KindFail, KindIssue, KindGrave, KindSec, KindNew, KindAuto, KindAsk, KindPart, KindHold, KindOK}
	for i := 1; i < len(order); i++ {
		if Rank[order[i-1]] >= Rank[order[i]] {
			t.Errorf("%s doit être plus grave que %s", order[i-1], order[i])
		}
	}
}

func TestRunningLastsFromBeginToEndAndExpires(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Dir)
	if Running(dir, time.Now(), time.Minute) {
		t.Error("aucun passage n'a commencé")
	}
	end := Begin(dir)
	if !Running(dir, time.Now(), time.Minute) || Running(dir, time.Now().Add(2*time.Minute), time.Minute) {
		t.Error("en cours dès le début, plus au-delà de la durée donnée (passage tué)")
	}
	if end(); Running(dir, time.Now(), time.Minute) {
		t.Error("le passage est fini")
	}
	blocked := filepath.Join(t.TempDir(), "fichier")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	Begin(blocked)() // un dossier impossible à écrire n'arrête pas un passage
}
