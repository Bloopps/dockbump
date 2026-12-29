package textutil

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const day = 86400

// ── TestHelpers ─────────────────────────────────────────────────────────────

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]int64{"0": 0, "30m": 1800, "6h": 21600, "3d": 3 * day, "1w": 7 * day, " 3d ": 3 * day} {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %d, %v ; attendu %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "3", "d", "3 jours", "-1d", "1.5d", "3D", "99999999999999999999d", "9223372036854775807w"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) devrait échouer", bad)
		} else if !strings.Contains(err.Error(), "durée invalide") || !strings.Contains(err.Error(), "exemples : 30m, 6h, 3d, 1w, 0") {
			t.Errorf("message inattendu : %v", err)
		}
	}
	if _, err := ParseDuration("3"); err == nil || err.Error() != "durée invalide : '3' (exemples : 30m, 6h, 3d, 1w, 0)" {
		t.Errorf("message : %v", err)
	}
}

func TestFmtDuration(t *testing.T) {
	for in, want := range map[int64]string{0: "0 s", 59: "59 s", 60: "1 min", 3599: "59 min", 3600: "1 h", 6 * 3600: "6 h", 86400: "1 j", 3 * 86400: "3 j"} {
		if got := FmtDuration(in); got != want {
			t.Errorf("FmtDuration(%d) = %q ; attendu %q", in, got, want)
		}
	}
}

func TestSplitRef(t *testing.T) {
	cases := []struct{ in, repo, tag, digest string }{
		{"traefik:v3.6", "traefik", "v3.6", ""},
		{"traefik", "traefik", "latest", ""},
		{"ghcr.io/org/app:main", "ghcr.io/org/app", "main", ""},
		{"localhost:5000/app", "localhost:5000/app", "latest", ""},
		{"localhost:5000/app:1.2", "localhost:5000/app", "1.2", ""},
		{"app:1@sha256:abc", "app", "1", "sha256:abc"},
	}
	for _, c := range cases {
		repo, tag, digest := SplitRef(c.in)
		if repo != c.repo || tag != c.tag || digest != c.digest {
			t.Errorf("SplitRef(%q) = %q %q %q ; attendu %q %q %q", c.in, repo, tag, digest, c.repo, c.tag, c.digest)
		}
	}
}

func TestWindows(t *testing.T) {
	w, err := ParseWindow("")
	if err != nil || w.Set {
		t.Fatalf("fenêtre vide : %+v, %v", w, err)
	}
	if !InWindow(w, 999) {
		t.Error("sans fenêtre : toujours dedans")
	}
	w, err = ParseWindow("02:00-05:00")
	if err != nil {
		t.Fatal(err)
	}
	for minutes, want := range map[int]bool{120: true, 299: true, 300: false, 60: false} {
		if got := InWindow(w, minutes); got != want {
			t.Errorf("02:00-05:00 à %d min : %v", minutes, got)
		}
	}
	night, _ := ParseWindow("22:00-04:00")
	for minutes, want := range map[int]bool{23 * 60: true, 3 * 60: true, 12 * 60: false, 4 * 60: false, 22 * 60: true} {
		if got := InWindow(night, minutes); got != want {
			t.Errorf("22:00-04:00 à %d min : %v", minutes, got)
		}
	}
	for _, bad := range []string{"2-5", "25:00-26:00", "02:00-02:00", "02:61-03:00", "nuit"} {
		if _, err := ParseWindow(bad); err == nil {
			t.Errorf("ParseWindow(%q) devrait échouer", bad)
		}
	}
	if _, err := ParseWindow("02:00-02:00"); err == nil || err.Error() != "fenêtre vide : '02:00-02:00'" {
		t.Errorf("message : %v", err)
	}
}

// ── TestVersions ────────────────────────────────────────────────────────────

func TestParseVersion(t *testing.T) {
	good := map[string]Version{"3.6.3": {3, 6, 3, 1}, "v3.6.3": {3, 6, 3, 1}, "3.6.3-rc1": {3, 6, 3, 0}, "3.6.3+build5": {3, 6, 3, 1}}
	for in, want := range good {
		if got, ok := ParseVersion(in); !ok || got != want {
			t.Errorf("ParseVersion(%q) = %v, %v ; attendu %v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "latest", "3.6", "3", "v3.x.1", "3.6.3.1", "1.0.0 beta", "99999999999999999999.0.0"} {
		if _, ok := ParseVersion(bad); ok {
			t.Errorf("ParseVersion(%q) devrait être illisible", bad)
		}
	}
}

func TestRanges(t *testing.T) {
	cases := []struct {
		v, r string
		want bool
	}{
		{"3.6.2", "< 3.6.3", true}, {"3.6.3", "< 3.6.3", false}, {"3.6.4", "< 3.6.3", false},
		{"3.0.0", ">= 3.0.0, < 3.6.3", true}, {"2.11.9", ">= 3.0.0, < 3.6.3", false},
		{"3.6.3", "<= 3.6.3", true}, {"3.6.3", "> 3.6.3", false}, {"3.6.3", "= 3.6.3", true},
		{"3.6.3", "3.6.3", true}, {"v3.6.2", "< 3.6.3", true}, {"3.6.3-rc1", "< 3.6.3", true},
		{"1.9.9", "< 1.10.0", true}, {"1.10.0", "< 1.10", false}, {"2.0.0", "< 10.0.0", true},
	}
	for _, c := range cases {
		got, err := InRange(c.v, c.r)
		if err != nil || got != c.want {
			t.Errorf("%s dans %s : %v, %v ; attendu %v", c.v, c.r, got, err, c.want)
		}
	}
}

func TestUnreadableNeverGuesses(t *testing.T) {
	for _, c := range [][2]string{{"latest", "< 3.6.3"}, {"3.6.2", ""}, {"3.6.2", "autour de 3.6"}, {"3.6.2", "<< 3"}, {"3.6.2", ">= x.y"}} {
		if _, err := InRange(c[0], c[1]); err == nil {
			t.Errorf("InRange(%q, %q) devrait échouer", c[0], c[1])
		}
	}
	// Comme en Python : la première contrainte qui échoue conclut, les suivantes ne sont pas lues.
	if got, err := InRange("3.6.3", "< 3.0.0, n'importe quoi"); err != nil || got {
		t.Errorf("évaluation paresseuse : %v, %v", got, err)
	}
}

func TestSevRank(t *testing.T) {
	for in, want := range map[string]int{"low": 0, "medium": 1, "HIGH": 2, "Critical": 3, "": 1, "inconnue": 1} {
		if got := SevRank(in); got != want {
			t.Errorf("SevRank(%q) = %d ; attendu %d", in, got, want)
		}
	}
}

func TestCleanText(t *testing.T) {
	if got := CleanText("a\n\n b\x00c\t d", 200); got != "a b c d" {
		t.Errorf("got %q", got)
	}
	if got := len([]rune(CleanText(strings.Repeat("x", 999), 200))); got != 200 {
		t.Errorf("limite : %d", got)
	}
	if got := CleanValue(nil, 200); got != "" {
		t.Errorf("nil : %q", got)
	}
	// Bornes en caractères, pas en octets.
	if got := CleanText(strings.Repeat("é", 300), 200); len([]rune(got)) != 200 {
		t.Errorf("runes : %d", len([]rune(got)))
	}
	// Espaces insécables, séparateurs de ligne, caractères de formatage : remplacés par une espace.
	if got := CleanText("a\u00a0b\u2028c\u200bd\u202ee", 200); got != "a b c d e" {
		t.Errorf("got %q", got)
	}
	if got := CleanText("naïve — 日本語 ✅", 200); got != "naïve — 日本語 ✅" {
		t.Errorf("le texte imprimable est conservé : %q", got)
	}
	if got := CleanText("\xff\xfe ok", 200); got != "�� ok" {
		t.Errorf("octets invalides : %q", got)
	}
}

func TestShortID(t *testing.T) {
	if got := ShortID("sha256:0123456789abcdef0123"); got != "0123456789ab" {
		t.Errorf("got %q", got)
	}
	if got := ShortID("id-court"); got != "id-court" {
		t.Errorf("got %q", got)
	}
	if got := len(ShortID(strings.Repeat("z", 100))); got != 40 {
		t.Errorf("borné à 40 : %d", got)
	}
}

func TestRepr(t *testing.T) {
	cases := map[string]string{"abc": "'abc'", "l'eau": `"l'eau"`, `a"b'c`: `'a"b\'c'`, "a\nb": `'a\nb'`, "": "''", "é": "'é'", "\x00": `'\x00'`, `\`: `'\\'`}
	for in, want := range cases {
		if got := Repr(in); got != want {
			t.Errorf("Repr(%q) = %s ; attendu %s", in, got, want)
		}
	}
}

// advisory construit un avis GitHub (JSON décodé), comme la fonction de test du Python.
func advisory(now int64, over map[string]any) map[string]any {
	a := map[string]any{
		"ghsa_id": "GHSA-2222-3333-4444", "cve_id": "CVE-2026-12345", "severity": "high",
		"published_at": time.Unix(now-3600, 0).UTC().Format(time.RFC3339), "summary": "Contournement d'authentification",
		"withdrawn_at": nil,
		"vulnerabilities": []any{map[string]any{"package": map[string]any{"ecosystem": "go", "name": "x"},
			"vulnerable_version_range": "< 3.6.3", "patched_versions": "3.6.3"}},
	}
	for k, v := range over {
		a[k] = v
	}
	return a
}

func TestCompactAdvisory(t *testing.T) {
	const now = 1_000_000
	a, ok := CompactAdvisory(advisory(now, nil))
	if !ok || a.ID != "GHSA-2222-3333-4444" || a.CVE != "CVE-2026-12345" || a.Sev != "high" || !slices.Equal(a.Ranges, []string{"< 3.6.3"}) {
		t.Fatalf("avis : %+v, %v", a, ok)
	}
	if a.Pub != now-3600 || a.Withdrawn {
		t.Errorf("pub/withdrawn : %+v", a)
	}
	if w, _ := CompactAdvisory(advisory(now, map[string]any{"withdrawn_at": "2026-01-01T00:00:00Z"})); !w.Withdrawn {
		t.Error("un avis retiré doit l'indiquer")
	}
	if c, _ := CompactAdvisory(advisory(now, map[string]any{"cve_id": "pas-un-cve"})); c.CVE != "" {
		t.Errorf("CVE invalide : %q", c.CVE)
	}
	if c, _ := CompactAdvisory(advisory(now, map[string]any{"published_at": "2026-05-01T10:00:00Z"})); c.Pub != 1777629600 {
		t.Errorf("date en Z : %d", c.Pub)
	}
	for _, bad := range []any{nil, 3.0, map[string]any{}, map[string]any{"ghsa_id": "GHSA-aaaa-bbbb-cccc"},
		advisory(now, map[string]any{"published_at": "hier"}), advisory(now, map[string]any{"ghsa_id": "n'importe quoi"}),
		advisory(now, map[string]any{"published_at": nil})} {
		if _, ok := CompactAdvisory(bad); ok {
			t.Errorf("devrait être refusé : %v", bad)
		}
	}
	weird, _ := CompactAdvisory(advisory(now, map[string]any{"summary": "@everyone\n```rm -rf```\x00" + strings.Repeat("z", 500)}))
	if strings.Contains(weird.Summary, "\n") || len([]rune(weird.Summary)) > 200 {
		t.Errorf("résumé non nettoyé : %q", weird.Summary)
	}
	// Plages absentes ou invalides : ignorées, la liste reste vide (et non nulle : « [] » dans l'état).
	e, _ := CompactAdvisory(advisory(now, map[string]any{"vulnerabilities": []any{map[string]any{"vulnerable_version_range": "  "}, "x", nil}}))
	if e.Ranges == nil || len(e.Ranges) != 0 {
		t.Errorf("plages : %#v", e.Ranges)
	}
}

// ── TestReleaseScan ─────────────────────────────────────────────────────────

func kinds(text string, weak bool) []string {
	set := map[string]bool{}
	for _, h := range ScanNotes(text) {
		if h.W == weak {
			set[h.K] = true
		}
	}
	out := []string{}
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestParseReleaseVersion(t *testing.T) {
	good := map[string]Version{"v2.45.1": {2, 45, 1, 1}, "24.04": {24, 4, 0, 1}, "2026.7.8": {2026, 7, 8, 1}, "3.7.0-rc1": {3, 7, 0, 0}, "1.2.3+build": {1, 2, 3, 1}}
	for in, want := range good {
		if got, ok := ParseReleaseVersion(in); !ok || got != want {
			t.Errorf("ParseReleaseVersion(%q) = %v, %v ; attendu %v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "latest", "main", "18-vectorchord0.5.3", "release-1.2.3", "1", "1.2.3.4", "v1.x", "1.2 beta", "1234567.1.1"} {
		if _, ok := ParseReleaseVersion(bad); ok {
			t.Errorf("ParseReleaseVersion(%q) devrait être illisible", bad)
		}
	}
	rc, _ := ParseReleaseVersion("3.7.0-rc1")
	final, _ := ParseReleaseVersion("3.7.0")
	if rc.Compare(final) >= 0 {
		t.Error("une pré-version est plus petite")
	}
	a, _ := ParseReleaseVersion("v24.4.0")
	b, _ := ParseReleaseVersion("v24.22.0")
	if a.Compare(b) >= 0 {
		t.Error("comparaison numérique et non textuelle")
	}
}

func TestStrongPatterns(t *testing.T) {
	cases := map[string][]string{
		"Fixes CVE-2026-12345 and cve-2025-1234567":                        {"CVE"},
		"see GHSA-qxcr-4rv3-v23r":                                          {"GHSA"},
		"This is a Security Fix release":                                   {"correctif de sécurité"},
		"several security fixes, a security update, the security advisory": {"correctif de sécurité"},
		"a vulnerability, several vulnerabilities, vulnerable to":          {"vulnérabilité"},
		"remote code execution (RCE), xss, SSRF and CSRF":                  {"RCE/XSS/SSRF/CSRF"},
		"SQL injection in search":                                          {"injection SQL"},
		"privilege escalation":                                             {"élévation de privilèges"},
		"authentication bypass and auth bypass and authorization bypass":   {"contournement d'authentification"},
		"path traversal when extracting":                                   {"path traversal"},
	}
	for text, want := range cases {
		if got := kinds(text, false); !slices.Equal(got, want) {
			t.Errorf("%q : %v ; attendu %v", text, got, want)
		}
	}
}

func TestNearMissesDoNotMatch(t *testing.T) {
	for _, text := range []string{"CVE-2026-123", "CVE-26-12345", "GHSA-aaaa-bbbb-cccc-dddd", "GHSA-qxcr-4rv3", "GHSA-ILIL-1111-OOOO",
		"securityfix", "insecurity fixes", "the security of fixes", "ARCEUS", "XSSX", "ssrfs", "preSQL injection",
		"xCVE-2026-12345", "CVE-2026-12345x", "sql  injected", "privileged escalation", "authbypass", "unauth_bypass",
		"path-traversals-of", "traversal path"} {
		// « sql  injected » et « path-traversals-of » : à comparer avec le comportement du Python (même liste).
		if got := kinds(text, false); len(got) != 0 {
			t.Errorf("%q ne devrait rien trouver : %v", text, got)
		}
	}
}

func TestWordBoundariesAreUnicode(t *testing.T) {
	// En Python, \b suit la notion Unicode de « caractère de mot » : une lettre accentuée colle au motif.
	for _, text := range []string{"éCVE-2026-12345", "CVE-2026-12345é", "ñsecurity fix", "security fixé", "éSSRF", "日本security fix"} {
		if got := kinds(text, false); len(got) != 0 {
			t.Errorf("%q ne devrait rien trouver : %v", text, got)
		}
	}
	if got := kinds("(CVE-2026-12345)", false); !slices.Equal(got, []string{"CVE"}) {
		t.Errorf("ponctuation : %v", got)
	}
	if got := kinds("été: security fix, éé", false); !slices.Equal(got, []string{"correctif de sécurité"}) {
		t.Errorf("espace + ponctuation : %v", got)
	}
	// Après un rejet, la recherche continue : le second CVE, bien isolé, est trouvé.
	hits := ScanNotes("xCVE-2026-1111 puis CVE-2026-2222")
	if len(hits) != 1 || hits[0].T != "CVE-2026-2222" {
		t.Errorf("hits : %+v", hits)
	}
}

func TestSecurityAloneIsWeak(t *testing.T) {
	if got := kinds("Improve security of the login page", true); !slices.Equal(got, []string{"security"}) {
		t.Errorf("faible : %v", got)
	}
	if got := kinds("Improve security of the login page", false); len(got) != 0 {
		t.Errorf("fort : %v", got)
	}
	if got := kinds("x-security-y", true); !slices.Equal(got, []string{"security"}) {
		t.Errorf("tirets : frontière de mot : %v", got)
	}
	for _, text := range []string{"insecurity", "Securityx", "mysecurity", "security_level"} {
		if got := kinds(text, true); len(got) != 0 {
			t.Errorf("%q : %v", text, got)
		}
	}
	if got := kinds("a security fix", false); !slices.Equal(got, []string{"correctif de sécurité"}) {
		t.Errorf("got %v", got)
	}
}

func TestHitsAreDeduplicatedAndBounded(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(strings.Repeat("CVE-2026-1111 ", 500))
	for i := 2000; i < 2100; i++ {
		fmt.Fprintf(&sb, " CVE-2026-%04d", i)
	}
	var strong, weak []Hit
	for _, h := range ScanNotes(sb.String()) {
		if h.W {
			weak = append(weak, h)
		} else {
			strong = append(strong, h)
		}
	}
	if len(strong) != MaxStrongHits {
		t.Errorf("fortes : %d ; attendu %d", len(strong), MaxStrongHits)
	}
	seen := map[string]bool{}
	for _, h := range strong {
		if seen[h.T] {
			t.Errorf("doublon %q", h.T)
		}
		seen[h.T] = true
	}
	if len(weak) > MaxWeakHits {
		t.Errorf("faibles : %d", len(weak))
	}
	many := ScanNotes(strings.Repeat("a security note. ", 50))
	if len(many) != MaxWeakHits {
		t.Errorf("signaux faibles : %d ; attendu %d", len(many), MaxWeakHits)
	}
	for _, h := range ScanNotes(strings.Repeat("x", 500) + " vulnerable \n\x00 @everyone " + strings.Repeat("y", 500)) {
		if n := len([]rune(h.X)); n > 160 {
			t.Errorf("extrait de %d caractères", n)
		}
		if n := len([]rune(h.T)); n > 60 {
			t.Errorf("texte de %d caractères", n)
		}
		if strings.Contains(h.X, "\n") {
			t.Errorf("saut de ligne dans l'extrait : %q", h.X)
		}
	}
}

func TestOnlyTheHeadOfAHugeNoteIsRead(t *testing.T) {
	text := strings.Repeat("a ", MaxNotes/2) + " CVE-2026-9999"
	if got := ScanNotes(text); len(got) != 0 {
		t.Errorf("la fin de la note ne doit pas être lue : %+v", got)
	}
	// Bornes en caractères : 65 536 « é » (2 octets chacun) puis un CVE : hors limite.
	if got := ScanNotes(strings.Repeat("é", MaxNotes) + " CVE-2026-9999"); len(got) != 0 {
		t.Errorf("limite en caractères : %+v", got)
	}
	if got := ScanNotes(strings.Repeat("é", MaxNotes-20) + " CVE-2026-9999"); len(got) != 1 {
		t.Errorf("dans la limite : %+v", got)
	}
	start := time.Now()
	ScanNotes("vulnerab" + strings.Repeat("a", 70000) + " auth" + strings.Repeat("x", 70000) + strings.Repeat(" ", 70000) + "security fix")
	ScanNotes(strings.Repeat("auth ", 20000) + strings.Repeat("path ", 20000))
	ScanNotes(strings.Repeat("xCVE-2026-1111 ", 5000))
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("motifs bornés : %v", d)
	}
	if got := ScanNotes(""); len(got) != 0 {
		t.Errorf("vide : %+v", got)
	}
}

func release(now int64, tag, body string, over map[string]any) map[string]any {
	r := map[string]any{
		"tag_name": tag, "name": tag, "body": body, "prerelease": false, "draft": false,
		"published_at": time.Unix(now-3600, 0).UTC().Format(time.RFC3339), "html_url": "https://evil.example/phish",
	}
	for k, v := range over {
		r[k] = v
	}
	return r
}

func TestCompactRelease(t *testing.T) {
	const now = 1_000_000
	r, ok := CompactRelease(release(now, "v2.45.1", "Fixes CVE-2026-12345", nil))
	if !ok || r.Tag != "v2.45.1" || r.Draft || r.Pre {
		t.Fatalf("release : %+v, %v", r, ok)
	}
	if r.Pub <= 0 || len(r.Hits) == 0 || r.Hits[0].T != "CVE-2026-12345" {
		t.Errorf("pub/hits : %+v", r)
	}
	if p, _ := CompactRelease(release(now, "v1.0.0", "", map[string]any{"prerelease": true})); !p.Pre {
		t.Error("préversion")
	}
	d, _ := CompactRelease(release(now, "v1.0.0", "", map[string]any{"draft": true, "published_at": nil}))
	if !d.Draft || d.Pub != 0 {
		t.Errorf("un brouillon n'a pas de date de publication : %+v", d)
	}
	// Sans date de publication, la date de création sert.
	c, _ := CompactRelease(release(now, "v1.0.0", "", map[string]any{"published_at": nil, "created_at": "2026-05-01T10:00:00Z"}))
	if c.Pub != 1777629600 {
		t.Errorf("created_at : %d", c.Pub)
	}
	for _, bad := range []any{nil, 3.0, []any{}, map[string]any{}, map[string]any{"tag_name": 5.0},
		release(now, "", "", nil), release(now, "a/b", "", nil), release(now, "../x", "", nil), release(now, "v1 0", "", nil),
		release(now, strings.Repeat("x", 200), "", nil), release(now, "-rf", "", nil), release(now, "v1\n2", "", nil)} {
		if _, ok := CompactRelease(bad); ok {
			t.Errorf("devrait être refusé : %v", bad)
		}
	}
	e, ok := CompactRelease(map[string]any{"tag_name": "v1.0.0", "body": nil})
	if !ok || e.Hits == nil || len(e.Hits) != 0 {
		t.Errorf("corps absent : %#v", e)
	}
}

func TestFloatingTagsAndMajorTag(t *testing.T) {
	for tag, want := range map[string]bool{"latest": true, "main": true, "v3": false, "3.6": false, "": false} {
		if got := IsFloating(tag); got != want {
			t.Errorf("IsFloating(%q) = %v", tag, got)
		}
	}
	for v, want := range map[string]string{"v3.6.2": "v3", "17.2": "17", "1.4.0-alpine": "1", "8": "8", "": "", "latest": "", "v": "", "2.x": "2"} {
		if got := MajorTag(v); got != want {
			t.Errorf("MajorTag(%q) = %q, attendu %q", v, got, want)
		}
	}
}

// ── version corrigée des avis ───────────────────────────────────────────────

// Réponse réelle de GitHub (avis d'un dépôt, puis de la base globale) : plusieurs branches, chacune avec sa version.
func TestCompactAdvisory_PatchedVersionPerRange(t *testing.T) {
	repo := map[string]any{"ghsa_id": "GHSA-2222-3333-4444", "published_at": "2026-05-01T10:00:00Z", "severity": "medium", "summary": "s",
		"vulnerabilities": []any{
			map[string]any{"package": map[string]any{"ecosystem": "go", "name": "example.org/lib/v4"}, "vulnerable_version_range": "<= v4.1.6", "patched_versions": "v4.1.7"},
			map[string]any{"package": map[string]any{"ecosystem": "go", "name": "example.org/lib/v3"}, "vulnerable_version_range": "all", "patched_versions": ""},
		}}
	a, ok := CompactAdvisory(repo)
	if !ok || !slices.Equal(a.Ranges, []string{"<= v4.1.6", "all"}) || !slices.Equal(a.Patched, []string{"4.1.7", ""}) {
		t.Fatalf("avis du dépôt : %+v", a)
	}
	if a.Pkg != "" {
		t.Errorf("le paquet n'est gardé que pour la base globale : %q", a.Pkg)
	}
	if got := a.PatchedFor("4.1.2"); got != "4.1.7" {
		t.Errorf("PatchedFor(4.1.2) = %q", got)
	}
	if got := a.PatchedFor("4.2.0"); got != "" {
		t.Errorf("hors de toute plage : %q", got)
	}

	global := map[string]any{"ghsa_id": "GHSA-2222-3333-4444", "cve_id": "CVE-2024-28180", "published_at": "2024-03-07T22:54:44Z", "severity": "medium", "summary": "s",
		"vulnerabilities": []any{
			map[string]any{"package": map[string]any{"ecosystem": "go", "name": "example.org/lib/v4"}, "vulnerable_version_range": "< 4.0.1", "first_patched_version": "4.0.1"},
			map[string]any{"package": map[string]any{"ecosystem": "go", "name": "example.org/lib/v3"}, "vulnerable_version_range": "< 3.0.3", "first_patched_version": "3.0.3"},
			map[string]any{"package": map[string]any{"ecosystem": "go", "name": "example.org/old"}, "vulnerable_version_range": "<= 2.6.0", "first_patched_version": nil},
		}}
	g, ok := CompactGlobalAdvisory(global)
	if !ok || g.Pkg != "example.org/lib/v4" || g.CVE != "CVE-2024-28180" || !slices.Equal(g.Patched, []string{"4.0.1", "3.0.3", ""}) {
		t.Fatalf("avis global : %+v", g)
	}
	// plusieurs paquets dont les numéros se recoupent : une seule plage contient la version, ou on ne devine pas
	if got := g.PatchedFor("4.0.0"); got != "4.0.1" {
		t.Errorf("PatchedFor(4.0.0) = %q, attendu 4.0.1", got)
	}
	if got := g.PatchedFor("3.0.1"); got != "" {
		t.Errorf("deux plages contiennent 3.0.1, avec des versions différentes : %q", got)
	}
	if got := g.PatchedFor("2.5.0"); got != "" {
		t.Errorf("une plage sans correctif parmi d'autres : %q", got)
	}
	// plages d'un même paquet : celle qui contient la version donne la sienne
	same := Advisory{Ranges: []string{"< 2.11.8", ">= 3.0.0, < 3.0.2"}, Patched: []string{"2.11.8", "3.0.2"}}
	if same.PatchedFor("2.11.5") != "2.11.8" || same.PatchedFor("3.0.1") != "3.0.2" || same.PatchedFor("3.0.2") != "" {
		t.Errorf("branches d'un même paquet : %q %q %q", same.PatchedFor("2.11.5"), same.PatchedFor("3.0.1"), same.PatchedFor("3.0.2"))
	}
}

func TestCompactAdvisory_PatchedOmittedWhenUnknownOrUnreadable(t *testing.T) {
	now := int64(1_000_000)
	for name, vuln := range map[string]map[string]any{
		"absente":      {"vulnerable_version_range": "< 1.2.3"},
		"nulle":        {"vulnerable_version_range": "< 1.2.3", "first_patched_version": nil},
		"vide":         {"vulnerable_version_range": "< 1.2.3", "patched_versions": ""},
		"texte libre":  {"vulnerable_version_range": "< 1.2.3", "patched_versions": "next release, see <b>notes</b>"},
		"pas du texte": {"vulnerable_version_range": "< 1.2.3", "patched_versions": 123},
	} {
		a, ok := CompactAdvisory(advisory(now, map[string]any{"vulnerabilities": []any{vuln}}))
		if !ok || a.Patched != nil || len(a.Ranges) != 1 {
			t.Errorf("%s : %+v", name, a)
		}
		if a.PatchedFor("1.0.0") != "" {
			t.Errorf("%s : version inventée", name)
		}
	}
	// les avis d'un dépôt écrivent souvent « >= 0.20.0 » (réponse réelle de GitHub, avis beszel GHSA-wqvf-7262-m7g8)
	a, _ := CompactAdvisory(advisory(now, map[string]any{"vulnerabilities": []any{
		map[string]any{"vulnerable_version_range": ">= 0.9.0, <= 1.19.0", "patched_versions": ">= 0.20.0"}}}))
	if !slices.Equal(a.Patched, []string{"0.20.0"}) {
		t.Errorf("« >= 0.20.0 » : %+v", a)
	}
	for _, unread := range []string{"> 0.20.0", ">= 0.20.0, < 1.0.0", "<= 0.20.0", ">=", "0.20.0, 0.19.5 and above", "0.20.0,"} {
		a, _ := CompactAdvisory(advisory(now, map[string]any{"vulnerabilities": []any{
			map[string]any{"vulnerable_version_range": "< 1.2.3", "patched_versions": unread}}}))
		if a.Patched != nil {
			t.Errorf("%q lu comme %v : on ne devine pas", unread, a.Patched)
		}
	}
	// un nom de paquet piégé n'est pas gardé
	g, _ := CompactGlobalAdvisory(advisory(now, map[string]any{"vulnerabilities": []any{
		map[string]any{"package": map[string]any{"name": "<script>alert(1)</script>"}, "vulnerable_version_range": "< 1.2.3"}}}))
	if g.Pkg != "" {
		t.Errorf("paquet piégé gardé : %q", g.Pkg)
	}
}

// Une plage qui touche sa propre version corrigée ET la dernière release, alors que la version corrigée est sortie,
// s'arrête à la version corrigée. Tout autre désaccord garde la plage écrite.
func TestTrimContradictions_OnlyASelfContradictoryRangeStopsAtItsFix(t *testing.T) {
	// cas réel : beszel GHSA-wqvf-7262-m7g8, « <= 1.19.0 » au lieu de « <= 0.19.0 », dernière release 0.21.2
	beszel := Advisory{Ranges: []string{">= 0.9.0, <= 1.19.0"}, Patched: []string{"0.20.0"}}
	got := beszel.TrimContradictions("0.21.2")
	if !slices.Equal(got.Ranges, []string{">= 0.9.0, <= 1.19.0, < 0.20.0"}) {
		t.Fatalf("plage : %v", got.Ranges)
	}
	if !slices.Equal(beszel.Ranges, []string{">= 0.9.0, <= 1.19.0"}) {
		t.Errorf("l'avis d'origine (cache) ne change pas : %v", beszel.Ranges)
	}
	for v, want := range map[string]bool{"0.21.2": false, "0.20.0": false, "0.19.0": true, "0.8.0": false} {
		if in, err := InRange(v, got.Ranges[0]); err != nil || in != want {
			t.Errorf("%s touchée : %v %v, attendu %v", v, in, err, want)
		}
	}
	if got.PatchedFor("0.19.0") != "0.20.0" {
		t.Errorf("version corrigée : %q", got.PatchedFor("0.19.0"))
	}

	unchanged := map[string]struct {
		a      Advisory
		latest string
	}{
		"dernière release inconnue":         {beszel, ""},
		"dernière release illisible":        {beszel, "latest"},
		"version corrigée pas sortie":       {Advisory{Ranges: []string{"<= 1.19.0"}, Patched: []string{"0.22.0"}}, "0.21.2"},
		"dernière release hors plage":       {Advisory{Ranges: []string{"< 3.7.14"}, Patched: []string{"3.6.3"}}, "3.7.14"},
		"régression : correctif hors plage": {Advisory{Ranges: []string{">= 0.21.0"}, Patched: []string{"0.20.0"}}, "0.21.2"},
		"plage cohérente":                   {Advisory{Ranges: []string{"< 0.20.0"}, Patched: []string{"0.20.0"}}, "0.21.2"},
		"sans version corrigée":             {Advisory{Ranges: []string{"<= 1.19.0"}}, "0.21.2"},
		"version corrigée vide":             {Advisory{Ranges: []string{"<= 1.19.0"}, Patched: []string{""}}, "0.21.2"},
		"version corrigée X.Y":              {Advisory{Ranges: []string{"<= 1.19.0"}, Patched: []string{"0.20"}}, "0.21.2"},
		"plage illisible":                   {Advisory{Ranges: []string{"all"}, Patched: []string{"0.20.0"}}, "0.21.2"},
	}
	for name, c := range unchanged {
		if got := c.a.TrimContradictions(c.latest); !slices.Equal(got.Ranges, c.a.Ranges) {
			t.Errorf("%s : %v devenu %v", name, c.a.Ranges, got.Ranges)
		}
	}
	// plusieurs plages : seule celle qui se contredit change
	multi := Advisory{Ranges: []string{"< 2.11.8", ">= 3.0.0, <= 13.0.1"}, Patched: []string{"2.11.8", "3.0.2"}}
	if got := multi.TrimContradictions("3.1.0"); !slices.Equal(got.Ranges, []string{"< 2.11.8", ">= 3.0.0, <= 13.0.1, < 3.0.2"}) {
		t.Errorf("plusieurs plages : %v", got.Ranges)
	}
}

// Lignes réelles (notes de plugins Traefik) : celles qui annoncent une rupture, et celles qui n'en sont pas.
func TestBreakingLine_RealNotes(t *testing.T) {
	for _, body := range []string{
		"## Changelog\n\n> [!IMPORTANT]\n> This is a major upgrade with breaking changes and removed deprecations.",
		"* ✨ [BREAKING-CHANGE] Add CrowdsecAppsecBodyLimit by @someone",
		"## Breaking Changes\n- option renamed",
		"## Attention: Breaking Changes",
		"Note: This is a breaking change!",
		"> [!WARNING]\n> Configuration format changed",
		"⚠ the old key is ignored",
		"Incompatible with Traefik < 3.0",
	} {
		if BreakingLine(body) == "" {
			t.Errorf("rupture non vue : %q", body)
		}
	}
	for _, body := range []string{
		"* chore: migrate website from npm to bun",
		"* test: migrate e2e tests to keycloak",
		"This release has no breaking changes.",
		"Non-breaking: new option",
		"Fixes without breaking anything",
		"* fix(geoblock): never put an IP header value on countryHeader",
		"",
	} {
		if got := BreakingLine(body); got != "" {
			t.Errorf("fausse rupture %q dans %q", got, body)
		}
	}
	if got := BreakingLine("ok\n## Breaking   Changes \x1b[31m\nsuite"); got != "## Breaking Changes [31m" {
		t.Errorf("ligne nettoyée : %q", got)
	}
	if got := BreakingLine(strings.Repeat("a", MaxNotes) + "\nBREAKING"); got != "" {
		t.Errorf("au-delà de MaxNotes : %q", got)
	}
}

func TestCompactIssue_KeepsUsefulFieldsAndSkipsPullRequests(t *testing.T) {
	is, ok := CompactIssue(map[string]any{"number": float64(444), "state": "closed", "state_reason": "completed",
		"created_at": "2026-11-29T10:00:00Z", "closed_at": "2026-12-01T10:00:00Z", "title": "Send <b>Retry-After</b>\x1b[0m",
		"labels": []any{map[string]any{"name": "bug"}, map[string]any{"name": " good first issue "}, "nope"}, "body": "SECRET"})
	if !ok || is.N != 444 || is.State != "closed" || is.Reason != "completed" || is.Closed == 0 || is.Created == 0 ||
		is.Title != "Send <b>Retry-After</b> [0m" || !slices.Equal(is.Labels, []string{"bug", "good first issue"}) {
		t.Fatalf("issue : %+v %v", is, ok)
	}
	for name, v := range map[string]any{
		"pull request":   map[string]any{"number": float64(1), "state": "open", "created_at": "2026-11-29T10:00:00Z", "pull_request": map[string]any{}},
		"numéro absent":  map[string]any{"state": "open", "created_at": "2026-11-29T10:00:00Z"},
		"numéro décimal": map[string]any{"number": 1.5, "state": "open", "created_at": "2026-11-29T10:00:00Z"},
		"état inconnu":   map[string]any{"number": float64(1), "state": "locked", "created_at": "2026-11-29T10:00:00Z"},
		"date illisible": map[string]any{"number": float64(1), "state": "open", "created_at": "hier"},
		"pas un objet":   "x",
	} {
		if _, ok := CompactIssue(v); ok {
			t.Errorf("%s accepté", name)
		}
	}
	if is, _ := CompactIssue(map[string]any{"number": float64(2), "state": "open", "created_at": "2026-11-29T10:00:00Z", "state_reason": "<script>"}); is.Reason != "" {
		t.Errorf("raison piégée gardée : %q", is.Reason)
	}
	if is, ok := CompactIssue(map[string]any{"number": float64(3), "state": "open", "created_at": "2026-11-29T10:00:00Z", "pull_request": nil}); !ok || is.N != 3 {
		t.Errorf("pull_request nul : une issue")
	}
}

func TestIssueMarks_RequestsQuestionsDocsAndBugs(t *testing.T) {
	for _, is := range []Issue{
		{Title: "[FEATURE] OCI image with build"}, {Title: "[Feat] x"}, {Title: "Feature request: Z"},
		{Title: "[Question] how?"}, {Title: "[Docs] typo"}, {Title: "x", Labels: []string{"enhancement"}},
		{Title: "x", Labels: []string{"type: feature"}}, {Title: "x", Labels: []string{"question"}}, {Title: "x", Labels: []string{"documentation"}},
	} {
		if !is.NotABug() {
			t.Errorf("devrait être écartée : %+v", is)
		}
	}
	for _, is := range []Issue{
		{Title: "Send Retry-After with bans answered 429"}, {Title: "[BUG] crash"}, {Title: "Plugin Analyzer has detected a problem."},
		{Title: "crash", Labels: []string{"question", "bug"}}, {Title: "[FEATURE] x", Labels: []string{"kind/bug"}},
	} {
		if is.NotABug() {
			t.Errorf("devrait bloquer : %+v", is)
		}
	}
	for is, want := range map[*Issue]bool{
		{Title: "[BUG] upload cut"}: true, {Title: "🐛 Bug: leak"}: true, {Title: "x", Labels: []string{"bug"}}: true,
		{Title: "x", Labels: []string{"Type: Bug"}}: true, {Title: "Tested OK with 3.8.1"}: false, {Title: "debugging tips"}: false,
	} {
		if is.MarkedBug() != want {
			t.Errorf("MarkedBug(%+v) = %v", *is, !want)
		}
	}
}
