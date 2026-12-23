package traefik

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseYAMLBlock(t *testing.T) {
	src := `# configuration statique
entryPoints:
  web:
    address: ":80"
experimental:
  plugins:
    crowdsec: # bouncer
      moduleName: github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin
      version: v1.7.1
    "oidc-auth":
      moduleName: "github.com/hslatman/oidc-auth"
      version: 'v0.21.0'
    local:
      moduleName: ./local-plugin
`
	got, err := Parse([]byte(src), "traefik.yml")
	if err != nil {
		t.Fatal(err)
	}
	want := []Plugin{
		{Name: "crowdsec", ModuleName: "github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin", Version: "v1.7.1"},
		{Name: "oidc-auth", ModuleName: "github.com/hslatman/oidc-auth", Version: "v0.21.0"},
		{Name: "local", ModuleName: "./local-plugin", Version: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("obtenu %#v\nattendu %#v", got, want)
	}
}

func TestParseYAMLFlow(t *testing.T) {
	src := `api: {}
experimental:
  plugins: { geoblock: { moduleName: "github.com/PascalAndY/geo-block", version: "v1.1.4" }, bouncer: { version: v1.8.1, moduleName: github.com/a/b } }
`
	got, err := Parse([]byte(src), "traefik.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := []Plugin{
		{Name: "geoblock", ModuleName: "github.com/PascalAndY/geo-block", Version: "v1.1.4"},
		{Name: "bouncer", ModuleName: "github.com/a/b", Version: "v1.8.1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("obtenu %#v\nattendu %#v", got, want)
	}
}

func TestParseYAMLInlinePluginTable(t *testing.T) {
	src := `experimental:
  plugins:
    bouncer: { moduleName: github.com/a/b, version: v2.0.0 }
`
	got, err := Parse([]byte(src), "traefik.yml")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (Plugin{"bouncer", "github.com/a/b", "v2.0.0"}) {
		t.Errorf("obtenu %#v", got)
	}
}

func TestParseYAMLFlowExperimental(t *testing.T) {
	src := `experimental: { plugins: { bouncer: { moduleName: "github.com/a/b", version: "v2.0.0" } } }
`
	got, err := Parse([]byte(src), "traefik.yml")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (Plugin{"bouncer", "github.com/a/b", "v2.0.0"}) {
		t.Errorf("obtenu %#v", got)
	}
}

func TestParseYAMLIndentedDocumentAndCRLF(t *testing.T) {
	src := "---\r\napi:\r\n  dashboard: true\r\nexperimental:\r\n  plugins:\r\n    geoblock:\r\n      moduleName: github.com/a/b\r\n      version: v1.0.0\r\n...\r\n"
	got, err := Parse([]byte(src), "traefik.yml")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (Plugin{"geoblock", "github.com/a/b", "v1.0.0"}) {
		t.Errorf("obtenu %#v", got)
	}
}

func TestParseYAMLWithoutPluginsOrWithLists(t *testing.T) {
	src := `entryPoints:
  web:
    address: ":80"
certificatesResolvers:
  le:
    acme:
      domains:
        - example.fr
        - www.example.fr
`
	got, err := Parse([]byte(src), "traefik.yml")
	if err != nil || len(got) != 0 {
		t.Errorf("obtenu %#v, %v", got, err)
	}
}

func TestParseTOMLDottedTables(t *testing.T) {
	src := `# config Traefik
[entryPoints.web]
  address = ":80"

[experimental.plugins.crowdsec]
  moduleName = "github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin"
  version = "v1.7.1"

[experimental.plugins."oidc-auth"]
  moduleName = 'github.com/hslatman/oidc-auth'
  version = 'v0.21.0'
  [experimental.plugins.oidc-auth.settings]
    version = "ignored"
`
	got, err := Parse([]byte(src), "traefik.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := []Plugin{
		{Name: "crowdsec", ModuleName: "github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin", Version: "v1.7.1"},
		{Name: "oidc-auth", ModuleName: "github.com/hslatman/oidc-auth", Version: "v0.21.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("obtenu %#v\nattendu %#v", got, want)
	}
}

func TestParseTOMLInlinePlugins(t *testing.T) {
	src := `[experimental.plugins]
geoblock = { moduleName = "github.com/a/b", version = "v1.1.4" }
`
	got, err := Parse([]byte(src), "traefik.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (Plugin{"geoblock", "github.com/a/b", "v1.1.4"}) {
		t.Errorf("obtenu %#v", got)
	}
}

func TestParseRejectsBadPluginVersionType(t *testing.T) {
	if _, err := Parse([]byte("[experimental.plugins.a]\nversion = 3\n"), "traefik.toml"); err == nil {
		t.Error("une version TOML non textuelle doit être refusée")
	}
}

func TestReadPlugins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "traefik.yml")
	if err := os.WriteFile(path, []byte("experimental:\n  plugins:\n    a:\n      moduleName: github.com/x/y\n      version: v1.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPlugins(path)
	if err != nil || len(got) != 1 || got[0].Version != "v1.0.0" {
		t.Fatalf("obtenu %#v, %v", got, err)
	}
	if _, err := ReadPlugins(filepath.Join(dir, "absent.yml")); err == nil {
		t.Error("fichier absent : erreur attendue")
	}
	if _, err := ReadPlugins(dir); err == nil {
		t.Error("dossier : erreur attendue")
	}
	if _, err := Parse(nil, "traefik.conf"); err == nil || !strings.Contains(err.Error(), "format inconnu") {
		t.Errorf("extension inconnue : %v", err)
	}
	big := filepath.Join(dir, "big.yml")
	if err := os.WriteFile(big, make([]byte, MaxConfigSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPlugins(big); err == nil || !strings.Contains(err.Error(), "trop grand") {
		t.Errorf("fichier trop grand : %v", err)
	}
}

func TestGitHubRepo(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"github.com/hslatman/oidc-auth", "hslatman/oidc-auth", true},
		{"https://github.com/hslatman/oidc-auth", "hslatman/oidc-auth", true},
		{"git@github.com:hslatman/oidc-auth", "", false}, // moduleName Traefik n'est pas une URL SSH
		{"github.com/owner/repo/v2", "owner/repo", true},
		{"github.com/owner/repo.git", "owner/repo", true},
		{"github.com/owner/repo/sub/pkg", "owner/repo", true},
		{"github.com/owner", "", false},
		{"gitlab.com/owner/repo", "", false},
		{"../local", "", false},
		{"github.com/owner/re po", "", false},
	} {
		got, ok := GitHubRepo(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("%q : %q, %v (attendu %q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

// Traefik ignore la casse des clés de sa configuration statique (paerser) : `modulename` est lu comme `moduleName`.
// Sans cela, le plugin serait vu sans module et jamais comparé, sans alerte.
func TestParseKeysIgnoreCaseLikeTraefik(t *testing.T) {
	want := []Plugin{{Name: "Bouncer", ModuleName: "github.com/a/b", Version: "v1.7.1"}}
	for _, c := range []struct{ file, src string }{
		{"traefik.yml", "Experimental:\n  PLUGINS:\n    Bouncer:\n      modulename: github.com/a/b\n      Version: v1.7.1\n"},
		{"traefik.yml", "experimental:\n  plugins: { Bouncer: { MODULENAME: github.com/a/b, version: v1.7.1 } }\n"},
		{"traefik.yml", "EXPERIMENTAL: { Plugins: { Bouncer: { modulename: github.com/a/b, VERSION: v1.7.1 } } }\n"},
		{"traefik.toml", "[Experimental.Plugins.Bouncer]\n  modulename = \"github.com/a/b\"\n  VERSION = \"v1.7.1\"\n"},
		{"traefik.toml", "[experimental.PLUGINS]\n  Bouncer = { ModuleName = \"github.com/a/b\", version = \"v1.7.1\" }\n"},
	} {
		got, err := Parse([]byte(c.src), c.file)
		if err != nil {
			t.Fatalf("%s : %v", c.src, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s\nobtenu %#v\nattendu %#v", c.src, got, want)
		}
	}
}

// Un moduleName ou une version en bloc multiligne (| ou >) est refusé : lu tel quel, « >- » deviendrait le module et
// le plugin ne serait jamais comparé, sans alerte. Un bloc multiligne ailleurs dans le fichier ne crée pas de plugin.
func TestParseYAMLBlockScalars(t *testing.T) {
	for _, src := range []string{
		"experimental:\n  plugins:\n    p:\n      moduleName: >-\n        github.com/a/b\n",
		"experimental:\n  plugins:\n    p:\n      moduleName: github.com/a/b\n      version: |\n        v1.0.0\n",
	} {
		if _, err := Parse([]byte(src), "traefik.yml"); err == nil || !strings.Contains(err.Error(), "plusieurs lignes") {
			t.Errorf("%q : erreur attendue, obtenu %v", src, err)
		}
	}
	src := "log:\n  format: |\n    experimental:\n      plugins:\n        faux:\n          moduleName: github.com/x/y\n"
	got, err := Parse([]byte(src), "traefik.yml")
	if err != nil || len(got) != 0 {
		t.Errorf("bloc multiligne hors plugins : obtenu %#v, %v", got, err)
	}
}
