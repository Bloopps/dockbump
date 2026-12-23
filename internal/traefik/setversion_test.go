package traefik

import (
	"strings"
	"testing"
)

// onlyLineChanged vérifie que before et after ne diffèrent que par la ligne n (à partir de 0), qui doit valoir want.
func onlyLineChanged(t *testing.T, before, after string, n int, want string) {
	t.Helper()
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	if len(a) != len(b) {
		t.Fatalf("nombre de lignes changé : %d → %d\n%s", len(a), len(b), after)
	}
	for i := range a {
		if i == n {
			if b[i] != want {
				t.Fatalf("ligne %d = %q, attendu %q", i+1, b[i], want)
			}
			continue
		}
		if a[i] != b[i] {
			t.Fatalf("ligne %d modifiée : %q → %q", i+1, a[i], b[i])
		}
	}
}

const yamlStatic = `# configuration statique
entryPoints:
  web:
    address: ":80"
experimental:
  plugins:
    crowdsec: # bouncer
      moduleName: github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin
      version: v1.7.1 # suivi par dockbump
    "oidc-auth":
      moduleName: "github.com/hslatman/oidc-auth"
      version: 'v0.21.0'
    geo:
      Version:   "v0.3.0"   # majuscule, espaces
      moduleName: github.com/example/geo
`

func TestSetVersionYAMLChangesOnlyThatValue(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		line          int
		want          string
	}{
		{"crowdsec", "v1.8.5", 8, "      version: v1.8.5 # suivi par dockbump"},
		{"oidc-auth", "v0.25.1", 11, "      version: 'v0.25.1'"},
		{"geo", "v0.4.0-rc.1", 13, `      Version:   "v0.4.0-rc.1"   # majuscule, espaces`},
	} {
		out, err := SetVersion([]byte(yamlStatic), "traefik.yml", tc.name, tc.version)
		if err != nil {
			t.Fatalf("%s : %v", tc.name, err)
		}
		onlyLineChanged(t, yamlStatic, string(out), tc.line, tc.want)
		got, err := Parse(out, "traefik.yml")
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range got {
			if p.Name == tc.name && p.Version != tc.version {
				t.Fatalf("%s relu en %q", tc.name, p.Version)
			}
		}
	}
}

func TestSetVersionKeepsCRLFAndBOM(t *testing.T) {
	src := "\ufeffexperimental:\r\n  plugins:\r\n    crowdsec:\r\n      moduleName: github.com/a/b\r\n      version: v1.7.1\r\n"
	out, err := SetVersion([]byte(src), "traefik.yaml", "crowdsec", "v1.8.5")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(src, "v1.7.1", "v1.8.5", 1)
	if string(out) != want {
		t.Fatalf("got %q\nwant %q", out, want)
	}
}

func TestSetVersionYAMLQuotedKey(t *testing.T) {
	src := "experimental:\n  plugins:\n    a:\n      \"moduleName\": github.com/a/b\n      \"version\" : \"v1.0.0\"\n"
	out, err := SetVersion([]byte(src), "traefik.yml", "a", "v1.0.1")
	if err != nil {
		t.Fatal(err)
	}
	onlyLineChanged(t, src, string(out), 4, "      \"version\" : \"v1.0.1\"")
}

func TestSetVersionTOML(t *testing.T) {
	src := `[entryPoints.web]
  address = ":80"

[experimental.plugins.crowdsec]
  moduleName = "github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin"
  version = "v1.7.1" # suivi

[experimental.plugins."oidc-auth"]
	moduleName = 'github.com/hslatman/oidc-auth'
	"version"='v0.21.0'
`
	out, err := SetVersion([]byte(src), "traefik.toml", "crowdsec", "v1.8.5")
	if err != nil {
		t.Fatal(err)
	}
	onlyLineChanged(t, src, string(out), 5, `  version = "v1.8.5" # suivi`)
	out, err = SetVersion([]byte(src), "traefik.toml", "oidc-auth", "v0.25.1")
	if err != nil {
		t.Fatal(err)
	}
	onlyLineChanged(t, src, string(out), 9, "\t\"version\"='v0.25.1'")
}

func TestSetVersionRefusesWhatItCannotEditSafely(t *testing.T) {
	block := "experimental:\n  plugins:\n    a:\n      moduleName: github.com/a/b\n      version: v1.0.0\n"
	for _, tc := range []struct {
		why, src, file, name, version string
		reason                        string // raison attendue : le contrôle qui refuse, pas un autre
	}{
		{"plugin absent", block, "traefik.yml", "b", "v1.0.1", "absent de la configuration"},
		{"version vide", block, "traefik.yml", "a", "", "refusée"},
		{"guillemet dans la version", block, "traefik.yml", "a", `v1"`, "refusée"},
		{"espace dans la version", block, "traefik.yml", "a", "v1 # x", "refusée"},
		{"saut de ligne", block, "traefik.yml", "a", "v1\nb: c", "refusée"},
		{"version trop longue", block, "traefik.yml", "a", "v" + strings.Repeat("1", 41), "refusée"},
		{"sans v et sans guillemets", block, "traefik.yml", "a", "1.10", "sans « v »"},
		{"sans ligne version", "experimental:\n  plugins:\n    a:\n      moduleName: github.com/a/b\n", "traefik.yml", "a", "v1.0.1", "0 lignes « version »"},
		{"version en double", block + "---\n" + block, "traefik.yml", "a", "v1.0.1", "2 lignes « version »"},
		{"clé répétée", block + "      version: v1.0.0\n", "traefik.yml", "a", "v1.0.1", "2 lignes « version »"},
		{"table flux", "experimental:\n  plugins:\n    a: { moduleName: github.com/a/b, version: v1.0.0 }\n", "traefik.yml", "a", "v1.0.1", "en ligne"},
		{"plugins en flux", "experimental:\n  plugins: { a: { moduleName: github.com/a/b, version: v1.0.0 } }\n", "traefik.yml", "a", "v1.0.1", "en ligne"},
		{"flux et bloc", "experimental:\n  plugins:\n    a: { version: v1.0.0 }\n    a:\n      version: v1.0.0\n", "traefik.yml", "a", "v1.0.1", "en ligne"},
		{"échappement", "experimental:\n  plugins:\n    a:\n      version: \"v1\\u002e0\"\n", "traefik.yml", "a", "v1.0.1", "échappement"},
		{"valeur vide", "experimental:\n  plugins:\n    a:\n      version: # rien\n", "traefik.yml", "a", "v1.0.1", "valeur vide"},
		{"TOML en ligne", "[experimental.plugins]\n  a = { moduleName = \"github.com/a/b\", version = \"v1.0.0\" }\n", "traefik.toml", "a", "v1.0.1", "en ligne"},
		{"TOML en double", "[experimental.plugins.a]\nversion = \"v1.0.0\"\nversion = \"v1.0.0\"\n", "traefik.toml", "a", "v1.0.1", "2 lignes « version »"},
		{"format inconnu", block, "traefik.json", "a", "v1.0.1", "format inconnu"},
		{"fichier illisible", "experimental:\n\tplugins: {}\n", "traefik.yml", "a", "v1.0.1", "tabulation"},
	} {
		out, err := SetVersion([]byte(tc.src), tc.file, tc.name, tc.version)
		if err == nil {
			t.Errorf("%s : accepté\n%s", tc.why, out)
		} else if !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s : refusé pour une autre raison : %v", tc.why, err)
		}
	}
}

// Relecture : tout autre écart que la version visée est refusé.
func TestSameExceptVersion(t *testing.T) {
	before := []Plugin{{"a", "github.com/a/a", "v1.0.0"}, {"b", "github.com/b/b", "v2.0.0"}}
	ok := []Plugin{{"a", "github.com/a/a", "v1.0.1"}, {"b", "github.com/b/b", "v2.0.0"}}
	if err := SameExceptVersion(before, ok, "a", "v1.0.1"); err != nil {
		t.Fatal(err)
	}
	for why, after := range map[string][]Plugin{
		"version non écrite":  before,
		"autre version":       {{"a", "github.com/a/a", "v1.0.2"}, before[1]},
		"autre plugin changé": {ok[0], {"b", "github.com/b/b", "v2.0.1"}},
		"module changé":       {{"a", "github.com/a/x", "v1.0.1"}, before[1]},
		"plugin en moins":     ok[:1],
		"plugin en plus":      append(append([]Plugin{}, ok...), Plugin{"c", "github.com/c/c", "v1"}),
		"ordre changé":        {{"b", "github.com/b/b", "v2.0.0"}, {"a", "github.com/a/a", "v1.0.1"}},
	} {
		if err := SameExceptVersion(before, after, "a", "v1.0.1"); err == nil {
			t.Errorf("%s : accepté", why)
		}
	}
}

func TestReplaceValueRefusesBrokenLines(t *testing.T) {
	for _, line := range []string{
		"version v1",       // pas de séparateur
		"version:",         // rien après
		"version:   \r",    // rien après, CRLF
		`version: "v1`,     // guillemet non fermé
		`"version: v1`,     // clé non fermée
		`version: 'it''s'`, // apostrophe doublée
		`version: "a\"b"`,  // échappement
	} {
		if out, err := replaceValue(line, "v2", false); err == nil {
			t.Errorf("%q accepté : %q", line, out)
		}
	}
	if _, err := replaceValue(`version = v1`, "v2", true); err == nil {
		t.Error("TOML sans guillemets accepté")
	}
}
