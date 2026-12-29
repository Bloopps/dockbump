package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/tomlmini"
)

func choices(t *testing.T, src string) (*Choices, error) {
	t.Helper()
	doc, err := tomlmini.Parse([]byte(src))
	if err != nil {
		t.Fatalf("TOML : %v", err)
	}
	return ParseChoices(doc)
}

const ownerExample = `delai   = "3d"
fenetre = "02:00-05:00"

[traefik]
mode = "auto"

[boutique]
mode  = "auto"
delai = "1d"
garder_ancienne_image = true

[boutique.web]
delai = "2d"
verifier_url = "https://boutique.example/health"
codes_attendus = [200]

[immich]
ignorer = ["immich-machine-learning"]

[pocket-id]
mode = "auto"
depot = "pocket-id/pocket-id"
securite = "alerte"
`

func TestChoices_OwnerExampleAndInheritance(t *testing.T) {
	c, err := choices(t, ownerExample)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range c.Stacks {
		names = append(names, s.Name)
	}
	if !reflect.DeepEqual(names, []string{"traefik", "boutique", "immich", "pocket-id"}) {
		t.Errorf("piles %v", names)
	}
	web := c.Resolve("boutique", "web")
	if web.Mode != "auto" || web.Delai != 2*86400 || !web.Garder || web.Fenetre != (textutil.Window{Start: 120, End: 300, Set: true}) ||
		web.VerifierURL != "https://boutique.example/health" || !reflect.DeepEqual(web.Codes, []int{200}) || !web.Notes {
		t.Errorf("boutique/web : %+v", web)
	}
	if sync := c.Resolve("boutique", "sync"); sync.Delai != 86400 || sync.VerifierURL != "" {
		t.Errorf("boutique/sync hérite de la pile : %+v", sync)
	}
	if im := c.Resolve("immich", "server"); im.Mode != "notify" || im.Delai != 3*86400 {
		t.Errorf("immich : défaut notify, délai de la racine : %+v", im)
	}
	if p := c.Resolve("pocket-id", "pocket-id"); !reflect.DeepEqual(p.Depot, []string{"pocket-id/pocket-id"}) || p.Securite != "alert" {
		t.Errorf("pocket-id : %+v", p)
	}
	if !reflect.DeepEqual(c.Stack("immich").Ignorer, []string{"immich-machine-learning"}) || c.Stack("absente") != nil {
		t.Error("ignorer / pile absente")
	}
	if d := c.Resolve("absente", "x"); d.Mode != "notify" || d.DelaiSecurite != 6*3600 || d.SeveriteMin != "high" || d.AttenteSante != 180 {
		t.Errorf("défauts : %+v", d)
	}
}

func TestChoices_Refusals(t *testing.T) {
	cases := map[string]string{
		"[settings]\nstate_file = \"/x\"\n":          "ancien format",
		"[[service]]\nname = \"a\"\n":                "ancien format",
		"[[pile]]\n":                                 "n'est pas accepté",
		"mode = \"auto\"\n":                          "se règle par application",
		"verifier_url = \"https://x\"\n":             "se règle par service",
		"[a]\nverifier_url = \"https://x\"\n":        "se règle par service ([a.service])",
		"[a]\nmod = \"auto\"\n":                      "réglage inconnu : « mod ».\nVouliez-vous dire « mode » ?",
		"[a]\nmode = \"automatique\"\n":              "mode doit valoir",
		"[A]\n":                                      "nom d'application non valide",
		"[a.b]\n":                                    "l'application a n'est pas suivie",
		"[a]\n[a.b]\nignorer = [\"x\"]\n":            "se règle par application",
		"[a]\nignorer = [\"b\"]\n[a.b]\n":            "dans « ignorer »",
		"[a]\ndelai = \"3 jours\"\n":                 "delai",
		"[a]\nfenetre = \"25:00-26:00\"\n":           "fenetre",
		"[a]\ndepot = \"pas un dépôt\"\n":            "depot doit être",
		"[a]\nsecurite = \"fast\"\n":                 "doit valoir rapide ou alerte",
		"[a]\n[a.b]\nverifier_url = \"https://x\"\n": "s'accompagne de codes_attendus",
		"[a]\n[a.b]\ncodes_attendus = [200]\n":       "codes_attendus nécessite verifier_url",
		"[a]\n[a.b]\nverifier_url = \"ftp://x\"\ncodes_attendus = [200]\n": "http://",
		"[a]\nnotes_ignorer = [\"(\"]\n":                                   "expression non valide",
		"[a]\nnotes = \"oui\"\n":                                           "true ou false",
	}
	for src, want := range cases {
		_, err := choices(t, src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q : %v, attendu %q", src, err, want)
		}
	}
}

func TestChoices_EmptyFileFollowsNothing(t *testing.T) {
	c, err := choices(t, "# rien\n")
	if err != nil || len(c.Stacks) != 0 {
		t.Fatalf("%+v %v", c, err)
	}
}

// « plugins » : mode des plugins Traefik, par pile ou par service, mêmes valeurs que « mode ». Non écrit : "" (le plan
// prend alors le mode du service).
func TestChoices_PluginsModeIsAStackOrServiceChoice(t *testing.T) {
	c, err := choices(t, "[traefik]\nmode = \"notify\"\nplugins = \"auto\"\n\n[web]\nmode = \"auto\"\n\n[web.proxy]\nplugins = \"manual\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if e := c.Resolve("traefik", "traefik"); e.Mode != "notify" || e.Plugins != "auto" {
		t.Errorf("traefik : %+v", e)
	}
	if e := c.Resolve("web", "app"); e.Plugins != "" {
		t.Errorf("non écrit : %q", e.Plugins)
	}
	if e := c.Resolve("web", "proxy"); e.Plugins != "manual" {
		t.Errorf("par service : %q", e.Plugins)
	}
	for src, want := range map[string]string{
		"[traefik]\nplugins = \"rapide\"\n": "plugins doit valoir auto, notify ou manual",
		"[traefik]\nplugins = true\n":       "plugins doit valoir auto, notify ou manual",
		"plugins = \"auto\"\n":              "se règle par application",
	} {
		if _, err := choices(t, src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q : %v", src, err)
		}
	}
}

func TestChoices_GithubReadingInterval(t *testing.T) {
	for text, want := range map[string]int64{"": 3600, "lecture_github = \"1h\"\n": 3600, "lecture_github = \"4h\"\n": 4 * 3600, "lecture_github = \"7d\"\n": 7 * 86400} {
		if c, err := choices(t, text+"[app]\n"); err != nil || c.Github != want {
			t.Errorf("%q : %+v, %v", text, c, err)
		}
	}
	for text, want := range map[string]string{"lecture_github = \"30m\"\n[app]\n": "doit aller de 1h à 7d", "lecture_github = \"8d\"\n[app]\n": "doit aller de 1h à 7d",
		"lecture_github = \"souvent\"\n[app]\n": "lecture_github : ", "[app]\nlecture_github = \"2h\"\n": "lecture_github"} {
		if _, err := choices(t, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q : %v", text, err)
		}
	}
}
