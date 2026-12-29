package sources

import (
	"reflect"
	"strings"
	"testing"
)

func TestGitHubRepo(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/traefik/traefik":           "traefik/traefik",
		"https://github.com/TheDuffman85/crowdsec-web": "TheDuffman85/crowdsec-web",
		"https://github.com/o/r.git":                   "o/r",
		"git+https://github.com/o/r.git":               "o/r",
		"git@github.com:o/r.git":                       "o/r",
		"github.com/o/r/tree/main/docker":              "o/r",
		"https://www.github.com/o/r/":                  "o/r",
		"https://gitlab.com/o/r":                       "",
		"https://github.com/o":                         "",
		"https://github.com/-bad/r":                    "",
		"https://github.com/o/..":                      "",
		"":                                             "",
	} {
		got, ok := GitHubRepo(in)
		if got != want || ok != (want != "") {
			t.Errorf("GitHubRepo(%q) = %q, %v ; attendu %q", in, got, ok, want)
		}
	}
}

// Ordre fixe : étiquette OCI, label-schema, nom ghcr.io, description Docker Hub (plus cités d'abord) ; sans doublon.
func TestCandidatesOrderAndDedup(t *testing.T) {
	labels := map[string]string{
		"org.opencontainers.image.source": "https://github.com/acme/app-docker",
		"org.label-schema.vcs-url":        "https://github.com/ACME/app-docker.git", // doublon (casse ignorée)
	}
	hub := "Image de github.com/acme/app (voir github.com/acme/app). Empaquetée par github.com/acme/app-docker. " +
		"Basée sur github.com/other/base. Merci à github.com/x/y, github.com/z/w."
	got := Candidates(labels, "ghcr.io/acme/app-image:latest", hub)
	want := []Candidate{
		{"acme/app-docker", FromOCILabel},
		{"acme/app-image", FromGHCR},
		{"acme/app", FromHub},   // cité 2 fois
		{"other/base", FromHub}, // puis par ordre d'apparition
		{"x/y", FromHub},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("obtenu %+v\nattendu %+v", got, want)
	}
	if len(Candidates(nil, "traefik:v3", "")) != 0 {
		t.Error("aucune source : aucun candidat")
	}
}

// fakeGH : GitHub simulé. releases : dépôt -> étiquettes de release (nil : dépôt absent). renamed : ancien -> nouveau.
type fakeGH struct {
	releases map[string][]string
	renamed  map[string]string
	down     bool // panne : toute requête renvoie fail
	fail     int  // code renvoyé en panne (0 : réseau)
	calls    []string
}

func (f *fakeGH) get(path string) (int, any) {
	f.calls = append(f.calls, path)
	if f.down {
		return f.fail, nil
	}
	rest := strings.TrimPrefix(path, "/repos/")
	parts := strings.SplitN(rest, "/", 3)
	repo := parts[0] + "/" + parts[1]
	canon := repo
	if n, ok := f.renamed[repo]; ok {
		canon = n
	}
	tags, ok := f.releases[canon]
	if !ok {
		return 404, nil
	}
	url := func(tag string) any {
		return map[string]any{"html_url": "https://github.com/" + canon + "/releases/tag/" + tag, "tag_name": tag}
	}
	if tag, isTag := strings.CutPrefix(parts[2], "releases/tags/"); isTag {
		for _, t := range tags {
			if t == tag {
				return 200, url(t)
			}
		}
		return 404, nil
	}
	if strings.HasPrefix(parts[2], "releases?") {
		if len(tags) == 0 {
			return 200, []any{}
		}
		return 200, []any{url(tags[0])}
	}
	return 404, nil
}

// Le dépôt d'empaquetage (aucune release) est écarté ; celui qui publie la release de la version est certain.
func TestResolve_PackagingRepoSkippedProductRepoCertain(t *testing.T) {
	f := &fakeGH{releases: map[string][]string{"acme/app-docker": {}, "acme/app": {"v2.11.7", "v2.11.6"}}}
	cands := []Candidate{{"acme/app-docker", FromOCILabel}, {"acme/app", FromHub}}
	r, err := Resolve(f.get, "example/autre:1", cands, "2.11.7")
	if err != nil || r.Repo != "acme/app" || r.Level != Certain || r.Source != FromHub || len(r.Others) != 0 {
		t.Fatalf("obtenu %+v, %v", r, err)
	}
}

func TestResolve_TagFormsAndRename(t *testing.T) {
	f := &fakeGH{releases: map[string][]string{"new-owner/app": {"3.2.0"}}, renamed: map[string]string{"old/app": "new-owner/app"}}
	r, err := Resolve(f.get, "example/autre:1", []Candidate{{"old/app", FromOCILabel}}, "v3.2.0")
	if err != nil || r.Repo != "new-owner/app" || r.Level != Certain {
		t.Fatalf("obtenu %+v, %v (renommage suivi, « v3.2.0 » trouvé sous « 3.2.0 »)", r, err)
	}
	want := []string{"/repos/old/app/releases/tags/v3.2.0", "/repos/old/app/releases/tags/3.2.0"}
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("requêtes %v", f.calls)
	}
}

// Version inconnue, ou absente des releases : premier candidat qui existe et publie des releases, au niveau probable.
func TestResolve_ProbableWhenVersionUnknownOrUnmatched(t *testing.T) {
	f := &fakeGH{releases: map[string][]string{"a/empty": {}, "a/app": {"1.0.0"}}}
	cands := []Candidate{{"a/missing", FromOCILabel}, {"a/empty", FromGHCR}, {"a/app", FromHub}}
	for _, version := range []string{"", "9.9.9"} {
		r, err := Resolve(f.get, "example/autre:1", cands, version)
		if err != nil || r.Repo != "a/app" || r.Level != Probable {
			t.Fatalf("version %q : obtenu %+v, %v", version, r, err)
		}
	}
}

func TestResolve_NoneWithoutValidCandidate(t *testing.T) {
	f := &fakeGH{releases: map[string][]string{"a/empty": {}}}
	r, err := Resolve(f.get, "example/autre:1", []Candidate{{"a/missing", FromOCILabel}, {"a/empty", FromHub}}, "1.0.0")
	if err != nil || r.Repo != "" || r.Level != None {
		t.Fatalf("obtenu %+v, %v", r, err)
	}
	if r, _ := Resolve(f.get, "example/autre:1", nil, "1.0.0"); r.Level != None {
		t.Fatalf("aucun candidat : %+v", r)
	}
}

// Deux candidats publient la release de la version : le premier est retenu, mais seulement « probable ».
func TestResolve_AmbiguousIsOnlyProbable(t *testing.T) {
	f := &fakeGH{releases: map[string][]string{"wrap/app": {"1.2.3"}, "upstream/app": {"v1.2.3"}}}
	r, err := Resolve(f.get, "example/autre:1", []Candidate{{"wrap/app", FromOCILabel}, {"upstream/app", FromHub}}, "1.2.3")
	if err != nil || r.Repo != "wrap/app" || r.Level != Probable || !reflect.DeepEqual(r.Others, []string{"upstream/app"}) {
		t.Fatalf("obtenu %+v, %v", r, err)
	}
}

// Deux dépôts ont publié par hasard le même numéro : celui qui porte le nom de l'image est le bon, s'il n'y a pas de raison d'en
// douter.
func TestResolve_TheRepoNamedLikeTheImageWinsAmongItsSiblings(t *testing.T) {
	server, agent := Candidate{"Acme/server", FromHub}, Candidate{"Acme/agent", FromHub}
	for _, c := range []struct {
		name, image string
		cands       []Candidate
		want        string
		others      []string // vide : certain
	}{
		{"le serveur est cité en premier", "acme/agent:latest", []Candidate{server, agent}, "Acme/agent", nil},
		{"registre, étiquette et empreinte", "docker.io/acme/agent:1@sha256:abc", []Candidate{server, agent}, "Acme/agent", nil},
		{"registre avec un port", "localhost:5000/acme/agent", []Candidate{server, agent}, "Acme/agent", nil},
		{"désigné par l'image et par son nom", "acme/agent", []Candidate{{"Acme/agent", FromOCILabel}, server}, "Acme/agent", nil},
		{"aucun ne porte le nom de l'image", "acme/worker", []Candidate{server, agent}, "Acme/server", []string{"Acme/agent"}},
		{"image sans propriétaire", "agent:latest", []Candidate{server, agent}, "Acme/server", []string{"Acme/agent"}},
		{"nom trop long", "registre.example/acme/agent/web", []Candidate{server, agent}, "Acme/server", []string{"Acme/agent"}},
		{"ré-emballage du logiciel d'un autre", "acme/agent", []Candidate{agent, {"upstream/agent", FromHub}}, "Acme/agent", []string{"upstream/agent"}},
		{"l'image désigne l'autre dépôt", "acme/agent", []Candidate{{"Acme/server", FromOCILabel}, agent}, "Acme/server", []string{"Acme/agent"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeGH{releases: map[string][]string{"Acme/server": {"1.4.0"}, "Acme/agent": {"1.4.0"}, "upstream/agent": {"1.4.0"}}}
			r, err := Resolve(f.get, c.image, c.cands, "1.4.0")
			level := Certain
			if len(c.others) > 0 {
				level = Probable
			}
			if err != nil || r.Repo != c.want || r.Level != level || !reflect.DeepEqual(r.Others, c.others) {
				t.Fatalf("obtenu %+v, %v", r, err)
			}
		})
	}
	// le nom ne suffit pas : sans la release de la version, rien n'est certain
	f := &fakeGH{releases: map[string][]string{"Acme/server": {"1.4.0"}, "Acme/agent": {"1.3.0"}}}
	if r, err := Resolve(f.get, "acme/agent", []Candidate{server, agent}, "1.4.0"); err != nil || r.Repo != "Acme/server" {
		t.Fatalf("seul le serveur publie cette version : %+v, %v", r, err)
	}
}

// Une panne (réseau, limite de débit) n'est pas une réponse : erreur, à réessayer.
func TestResolve_OutageIsAnError(t *testing.T) {
	for _, code := range []int{0, 403, 429, 500} {
		f := &fakeGH{down: true, fail: code}
		r, err := Resolve(f.get, "example/autre:1", []Candidate{{"a/app", FromOCILabel}}, "1.0.0")
		if err == nil || !reflect.DeepEqual(r, Result{}) {
			t.Fatalf("code %d : obtenu %+v, %v", code, r, err)
		}
		if _, err := Resolve(f.get, "example/autre:1", []Candidate{{"a/app", FromOCILabel}}, ""); err == nil {
			t.Fatalf("code %d (version inconnue) : erreur attendue", code)
		}
	}
}

func TestTagForms(t *testing.T) {
	cases := map[string][]string{
		"3.6.2":                             {"3.6.2", "v3.6.2"},
		"v3.6.2":                            {"v3.6.2", "3.6.2"},
		"0.21.2-alpine":                     {"0.21.2-alpine", "v0.21.2-alpine", "0.21.2", "v0.21.2"},
		"v2.1.0+build5":                     {"v2.1.0+build5", "2.1.0+build5", "2.1.0", "v2.1.0"},
		"18-vectorchord0.5.3-pgvector0.8.1": {"18-vectorchord0.5.3-pgvector0.8.1", "v18-vectorchord0.5.3-pgvector0.8.1"},
	}
	for in, want := range cases {
		if got := tagForms(in); !reflect.DeepEqual(got, want) {
			t.Errorf("tagForms(%q) = %v, attendu %v", in, got, want)
		}
	}
}

// Une image de variante (`-alpine`) est confirmée par la release du numéro seul.
func TestResolve_VariantSuffixConfirmedByCoreRelease(t *testing.T) {
	gh := &fakeGH{releases: map[string][]string{"o/agent": {"v0.21.2"}}}
	r, err := Resolve(gh.get, "example/autre:1", []Candidate{{"o/agent", FromOCILabel}}, "0.21.2-alpine")
	if err != nil || r.Level != Certain || r.Repo != "o/agent" {
		t.Fatalf("obtenu %+v, %v", r, err)
	}
}
