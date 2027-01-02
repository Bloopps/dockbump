package registry

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func dg(n int) string {
	sum := sha256.Sum256([]byte(strconv.Itoa(n)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// fakeRegistry simule un registre (jeton Bearer, /tags/list paginé, HEAD des manifestes) et l'API Docker Hub.
type fakeRegistry struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	tags       map[string][]string          // dépôt -> étiquettes, dans l'ordre du registre
	digests    map[string]map[string]string // dépôt -> étiquette -> empreinte annoncée par le registre
	hub        map[string][]hubTag          // dépôt -> étiquettes de l'API Docker Hub
	hubStatus  int                          // code de l'API Docker Hub (0 : 200)
	pageSize   int
	noHeader   bool // HEAD sans Docker-Content-Digest
	badHeader  bool // Docker-Content-Digest invalide
	realm      string
	heads      int
	gets       []string
	tokenAuths []string       // en-têtes Authorization reçus par /token
	denied     map[string]int // dépôt -> code renvoyé par /token (dépôt privé sans identifiants)
}

func newFake(t *testing.T) *fakeRegistry {
	f := &fakeRegistry{t: t, tags: map[string][]string{}, digests: map[string]map[string]string{}, hub: map[string][]hubTag{}, pageSize: 1000}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	f.realm = f.srv.URL + "/token"
	return f
}

func (f *fakeRegistry) add(repo, tag, digest string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tags[repo] = append(f.tags[repo], tag)
	if f.digests[repo] == nil {
		f.digests[repo] = map[string]string{}
	}
	f.digests[repo][tag] = digest
}

func (f *fakeRegistry) client() *Client {
	return New(Options{BaseURL: f.srv.URL, HubAPI: f.srv.URL})
}

func (f *fakeRegistry) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	if r.Method == http.MethodGet {
		f.gets = append(f.gets, r.URL.RequestURI())
	}
	switch {
	case path == "/token":
		f.tokenAuths = append(f.tokenAuths, r.Header.Get("Authorization"))
		repo := strings.TrimSuffix(strings.TrimPrefix(r.URL.Query().Get("scope"), "repository:"), ":pull")
		if code := f.denied[repo]; code != 0 {
			w.WriteHeader(code)
			return
		}
		if r.URL.Query().Get("service") != "fake" {
			http.Error(w, "service", http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"token": "jeton-" + strings.ReplaceAll(repo, "/", "_")})
		return
	case strings.HasPrefix(path, "/v2/repositories/"):
		repo := strings.TrimSuffix(strings.TrimPrefix(path, "/v2/repositories/"), "/tags")
		if f.hubStatus != 0 {
			w.WriteHeader(f.hubStatus)
			return
		}
		tags, ok := f.hub[repo]
		if !ok {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"next": nil, "results": tags})
		return
	}
	// Registre : jeton obligatoire.
	repo, rest, found := strings.Cut(strings.TrimPrefix(path, "/v2/"), "/tags/list")
	isTags := found && rest == ""
	if !isTags {
		var tag string
		if i := strings.LastIndex(path, "/manifests/"); i >= 0 {
			repo, tag = strings.TrimPrefix(path[:i], "/v2/"), path[i+len("/manifests/"):]
		}
		if r.Header.Get("Authorization") != "Bearer jeton-"+strings.ReplaceAll(repo, "/", "_") {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm=%q,service="fake",scope="repository:%s:pull"`, f.realm, repo))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodHead {
			f.heads++ // toute requête HEAD compte, même sur une étiquette absente
		}
		d, ok := f.digests[repo][tag]
		if !ok {
			http.NotFound(w, r)
			return
		}
		body := []byte(`{"schemaVersion":2,"tag":"` + tag + `"}`)
		if r.Method == http.MethodHead {
			switch {
			case f.badHeader:
				w.Header().Set("Docker-Content-Digest", "sha256:pas-hexa")
			case !f.noHeader:
				w.Header().Set("Docker-Content-Digest", d)
			}
			return
		}
		w.Write(body)
		return
	}
	if r.Header.Get("Authorization") != "Bearer jeton-"+strings.ReplaceAll(repo, "/", "_") {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm=%q,service="fake"`, f.realm))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	all, ok := f.tags[repo]
	if !ok {
		http.NotFound(w, r)
		return
	}
	start := 0
	if last := r.URL.Query().Get("last"); last != "" {
		for i, t := range all {
			if t == last {
				start = i + 1
			}
		}
	}
	end := min(start+f.pageSize, len(all))
	if end < len(all) {
		w.Header().Set("Link", fmt.Sprintf(`</v2/%s/tags/list?last=%s&n=1000>; rel="next"`, repo, all[end-1]))
	}
	json.NewEncoder(w).Encode(map[string]any{"name": repo, "tags": all[start:end]})
}

func TestParseRef(t *testing.T) {
	for _, c := range []struct {
		in   string
		want Ref
		ok   bool
	}{
		{"traefik:v3", Ref{"docker.io", "library/traefik", "v3"}, true},
		{"traefik", Ref{"docker.io", "library/traefik", "latest"}, true},
		{"docker.io/wollomatic/socket-proxy:1", Ref{"docker.io", "wollomatic/socket-proxy", "1"}, true},
		{"index.docker.io/library/caddy:2@sha256:" + strings.Repeat("a", 64), Ref{"docker.io", "library/caddy", "2"}, true},
		{"ghcr.io/theduffman85/crowdsec-web-ui:latest", Ref{"ghcr.io", "theduffman85/crowdsec-web-ui", "latest"}, true},
		{"localhost:5000/app:1.0", Ref{"localhost:5000", "app", "1.0"}, true},
		{"ghcr.io/Majuscules/app:1", Ref{}, false},
		{"ghcr.io/a/b:bad tag", Ref{}, false},
	} {
		got, ok := ParseRef(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("ParseRef(%q) = %+v, %v ; attendu %+v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestPatternAccept(t *testing.T) {
	for _, c := range []struct {
		ref  string
		yes  []string
		none []string
	}{
		{"latest", []string{"2.45.5", "2.45", "v1.0.0", "2026.12.8"}, []string{"2.0.0-rc1", "1-alpine", "1", "latest", "0.21.2-alpine"}},
		{"main", []string{"1.2.3"}, []string{"main-1.2.3"}},
		{"alpine", []string{"0.21.2-alpine"}, []string{"0.21.2", "0.21.2-slim"}},
		{"latest-alpine", []string{"1.2.3-alpine"}, []string{"1.2.3"}},
		{"1", []string{"1.13.1", "1.2"}, []string{"2.0.0", "11.0.0"}},
		{"v3.6", []string{"v3.6.2", "3.6.0"}, []string{"3.7.0", "3.60.1"}},
		{"18-alpine", []string{"18.1-alpine", "18.1.2-alpine"}, []string{"18.1", "17.9-alpine"}},
		{"v1.8.1", []string{"v1.8.1", "1.8.1"}, []string{"1.8.2", "1.8"}},
	} {
		p := patternOf(c.ref)
		for _, tag := range c.yes {
			if _, ok := p.accept(tag); !ok {
				t.Errorf("%s : %s devrait être candidate", c.ref, tag)
			}
		}
		for _, tag := range c.none {
			if _, ok := p.accept(tag); ok {
				t.Errorf("%s : %s ne devrait pas être candidate", c.ref, tag)
			}
		}
	}
}

func TestSortPrefersHighestThenMostPrecise(t *testing.T) {
	p := patternOf("latest")
	var cands []candidate
	for _, tag := range []string{"2.45", "2.9.9", "2.45.5", "v2.46.0", "2.45.10"} {
		c, _ := p.accept(tag)
		cands = append(cands, c)
	}
	sortCandidates(cands)
	var got []string
	for _, c := range cands {
		got = append(got, c.tag)
	}
	want := []string{"v2.46.0", "2.45.10", "2.45.5", "2.45", "2.9.9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ordre %v, attendu %v", got, want)
	}
}

// Cas réel du 18/12 (ghcr.io) : `latest` porte l'empreinte de 2026.12.8 ; 2026.12.9 est plus récente mais différente.
func TestVersionOf_GenericRegistryPaginatedWithToken(t *testing.T) {
	f := newFake(t)
	f.pageSize = 2
	repo := "theduffman85/crowdsec-web-ui"
	f.add(repo, "latest", dg(9))
	f.add(repo, "2026.12.9", dg(9))
	f.add(repo, "2026.12.8", dg(8))
	f.add(repo, "2026.12.7", dg(7))
	f.add(repo, "main", dg(8))
	f.add(repo, "2026.12.8-rc1", dg(8))
	m, err := f.client().VersionOf("ghcr.io/"+repo+":latest", dg(8))
	if err != nil || m != (Match{Version: "2026.12.8", Tag: "2026.12.8"}) {
		t.Fatalf("obtenu %+v, %v", m, err)
	}
	if f.heads != 2 {
		t.Errorf("%d requêtes HEAD, attendu 2 (la plus récente puis la bonne)", f.heads)
	}
}

func TestVersionOf_FloatingMajorAndVariant(t *testing.T) {
	f := newFake(t)
	repo := "henrygd/beszel-agent"
	f.add(repo, "0.21.2", dg(1))
	f.add(repo, "0.21.2-alpine", dg(2))
	f.add(repo, "0.21.1-alpine", dg(3))
	m, err := f.client().VersionOf("ghcr.io/"+repo+":alpine", dg(2))
	if err != nil || m != (Match{Version: "0.21.2", Tag: "0.21.2-alpine"}) {
		t.Fatalf("obtenu %+v, %v", m, err)
	}
	f2 := newFake(t)
	f2.add("wollomatic/socket-proxy", "2.0.0", dg(20))
	f2.add("wollomatic/socket-proxy", "1.13.1", dg(13))
	m, err = f2.client().VersionOf("ghcr.io/wollomatic/socket-proxy:1", dg(13))
	if err != nil || m.Version != "1.13.1" {
		t.Fatalf("obtenu %+v, %v", m, err)
	}
}

// Docker Hub : l'API (le site) propose, le registre confirme. Plusieurs étiquettes au même digest : la plus précise.
func TestVersionOf_DockerHubConfirmedByRegistry(t *testing.T) {
	f := newFake(t)
	repo := "portainer/portainer-ce"
	f.hub[repo] = []hubTag{{"latest", dg(46)}, {"2.46.0", dg(46)}, {"2.45", dg(45)}, {"2.45.5", dg(45)}, {"2.45.4", dg(44)}}
	f.add(repo, "2.45.5", dg(45))
	m, err := f.client().VersionOf(repo+":latest", dg(45))
	if err != nil || m != (Match{Version: "2.45.5", Tag: "2.45.5"}) {
		t.Fatalf("obtenu %+v, %v", m, err)
	}
	if f.heads != 1 {
		t.Errorf("%d requêtes HEAD, attendu 1 (confirmation)", f.heads)
	}
	for _, g := range f.gets {
		if strings.Contains(g, "/tags/list") {
			t.Errorf("liste du registre lue alors que Docker Hub a répondu : %s", g)
		}
	}
}

// Le site Docker Hub ne fait pas foi à lui seul : si le registre annonce une autre empreinte, pas de version.
func TestVersionOf_DockerHubNotConfirmedGivesNoVersion(t *testing.T) {
	f := newFake(t)
	repo := "portainer/portainer-ce"
	f.hub[repo] = []hubTag{{"2.45.5", dg(45)}}
	f.add(repo, "2.45.5", dg(99))
	m, err := f.client().VersionOf(repo+":latest", dg(45))
	if !errors.Is(err, ErrNoMatch) || m != (Match{}) {
		t.Fatalf("obtenu %+v, %v ; attendu ErrNoMatch", m, err)
	}
}

func TestVersionOf_DockerHubDownFallsBackToRegistry(t *testing.T) {
	f := newFake(t)
	f.hubStatus = http.StatusInternalServerError
	f.add("library/caddy", "2.11.7", dg(7))
	f.add("library/caddy", "2.11.6", dg(6))
	m, err := f.client().VersionOf("caddy:2", dg(6))
	if err != nil || m.Version != "2.11.6" {
		t.Fatalf("obtenu %+v, %v", m, err)
	}
}

func TestVersionOf_NoMatchIsBoundedAndDefinitive(t *testing.T) {
	f := newFake(t)
	repo := "acme/app"
	for i := 0; i < MaxProbes+15; i++ {
		f.add(repo, fmt.Sprintf("1.%d.0", i), dg(i))
	}
	_, err := f.client().VersionOf("ghcr.io/"+repo+":latest", dg(1000))
	if !errors.Is(err, ErrNoMatch) {
		t.Fatalf("erreur %v, attendu ErrNoMatch", err)
	}
	if f.heads != MaxProbes {
		t.Errorf("%d requêtes HEAD, attendu %d au plus", f.heads, MaxProbes)
	}
}

func TestVersionOf_NetworkErrorIsNotNoMatch(t *testing.T) {
	f := newFake(t)
	url := f.srv.URL
	f.srv.Close()
	c := New(Options{BaseURL: url, HubAPI: url})
	_, err := c.VersionOf("ghcr.io/a/b:latest", dg(1))
	if err == nil || errors.Is(err, ErrNoMatch) {
		t.Fatalf("erreur %v : une panne n'est pas une réponse définitive", err)
	}
}

func TestVersionOf_RejectsBadInput(t *testing.T) {
	c := newFake(t).client()
	if _, err := c.VersionOf("ghcr.io/a/b:latest", "sha256:court"); err == nil {
		t.Error("empreinte invalide acceptée")
	}
	if _, err := c.VersionOf("ghcr.io/A/b:latest", dg(1)); err == nil {
		t.Error("référence invalide acceptée")
	}
}

func TestDigest_HeadWithoutHeaderHashesManifest(t *testing.T) {
	f := newFake(t)
	f.noHeader = true
	f.add("a/b", "1.0.0", dg(1))
	d, err := f.client().Digest(Ref{"ghcr.io", "a/b", ""}, "1.0.0")
	sum := sha256.Sum256([]byte(`{"schemaVersion":2,"tag":"1.0.0"}`))
	if err != nil || d != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("obtenu %s, %v", d, err)
	}
}

func TestDigest_InvalidHeaderRejected(t *testing.T) {
	f := newFake(t)
	f.badHeader = true
	f.add("a/b", "1.0.0", dg(1))
	if d, err := f.client().Digest(Ref{"ghcr.io", "a/b", ""}, "1.0.0"); err == nil {
		t.Fatalf("empreinte invalide acceptée : %s", d)
	}
}

func TestAuth_CredentialsSentToTokenEndpoint(t *testing.T) {
	f := newFake(t)
	f.add("prive/app", "1.0.0", dg(1))
	c := New(Options{BaseURL: f.srv.URL, HubAPI: f.srv.URL, Creds: func(host string) (string, string) {
		if host == "ghcr.io" {
			return "moi", "secret"
		}
		return "", ""
	}})
	if _, err := c.Digest(Ref{"ghcr.io", "prive/app", ""}, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("moi:secret"))
	if len(f.tokenAuths) != 1 || f.tokenAuths[0] != want {
		t.Errorf("en-têtes reçus par /token : %q", f.tokenAuths)
	}
}

// Un jeton ne se demande qu'en HTTPS (sauf adresse de test) : un défi qui pointe ailleurs est refusé.
func TestAuth_RealmOutsideHTTPSRefused(t *testing.T) {
	f := newFake(t)
	f.realm = "http://127.0.0.1:1/token"
	f.add("a/b", "1.0.0", dg(1))
	_, err := f.client().Digest(Ref{"ghcr.io", "a/b", ""}, "1.0.0")
	if err == nil || !strings.Contains(err.Error(), "adresse de jeton refusée") {
		t.Fatalf("erreur %v", err)
	}
}

func TestParseChallenge(t *testing.T) {
	s, p := parseChallenge(`Bearer realm="https://auth.docker.io/token",service="registry.docker.io",scope="repository:library/x:pull,push"`)
	if s != "bearer" || p["realm"] != "https://auth.docker.io/token" || p["service"] != "registry.docker.io" || p["scope"] != "repository:library/x:pull,push" {
		t.Errorf("%s %v", s, p)
	}
	if s, _ := parseChallenge(`Basic realm="r"`); s != "basic" {
		t.Errorf("schéma %s", s)
	}
}

func TestNextLinkOnlyRelative(t *testing.T) {
	if got := nextLink(`</v2/a/b/tags/list?last=x&n=1000>; rel="next"`); got != "/v2/a/b/tags/list?last=x&n=1000" {
		t.Errorf("obtenu %q", got)
	}
	f := newFake(t)
	f.pageSize = 1
	f.add("a/b", "1.0.0", dg(1))
	f.add("a/b", "1.1.0", dg(2))
	tags, err := f.client().Tags(Ref{"ghcr.io", "a/b", ""})
	if err != nil || !reflect.DeepEqual(tags, []string{"1.0.0", "1.1.0"}) {
		t.Fatalf("obtenu %v, %v", tags, err)
	}
}

func TestDockerConfigCreds(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"auths":{"https://index.docker.io/v1/":{"auth":"` + base64.StdEncoding.EncodeToString([]byte("hub:mdp")) + `"},` +
		`"ghcr.io":{"username":"gh","password":"tok"},"bad.example":{"auth":"%%%"}},"credsStore":"desktop"}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	creds := DockerConfigCreds(dir)
	for host, want := range map[string][2]string{"docker.io": {"hub", "mdp"}, "ghcr.io": {"gh", "tok"}, "bad.example": {"", ""}, "quay.io": {"", ""}} {
		u, p := creds(host)
		if u != want[0] || p != want[1] {
			t.Errorf("%s : %q %q", host, u, p)
		}
	}
	if u, _ := DockerConfigCreds(filepath.Join(dir, "absent"))("docker.io"); u != "" {
		t.Error("dossier absent : identifiants inventés")
	}
}

func TestAvailable(t *testing.T) {
	f := newFake(t)
	f.add("library/traefik", "v3", dg(1))
	f.add("o/private", "1", dg(2))
	f.denied = map[string]int{"o/private": http.StatusForbidden}
	c := f.client()
	cases := map[string]bool{"traefik:v3": true, "traefik:v9": false, "library/absent:1": false, "o/private:1": false}
	for img, want := range cases {
		got, err := c.Available(img)
		if err != nil || got != want {
			t.Errorf("%s : %v, %v ; attendu %v", img, got, err, want)
		}
	}
	f.srv.Close()
	if _, err := c.Available("traefik:v3"); err == nil {
		t.Error("registre injoignable : une erreur, pas « absente »")
	}
}

// Une étiquette inconnue n'est pas une panne : l'une ne se propose pas, l'autre ne permet de rien conclure.
func TestTagDigest(t *testing.T) {
	f := newFake(t)
	f.add("library/traefik", "v3", dg(1))
	c := f.client()
	if d, err := c.TagDigest("traefik:v3"); err != nil || d != dg(1) {
		t.Errorf("obtenu %q, %v", d, err)
	}
	if d, err := c.TagDigest("traefik:v9"); err != nil || d != "" {
		t.Errorf("étiquette inconnue : obtenu %q, %v", d, err)
	}
	if _, err := c.TagDigest("pas une image"); err == nil {
		t.Error("référence invalide acceptée")
	}
	f.srv.Close()
	if _, err := c.TagDigest("traefik:v3"); err == nil {
		t.Error("registre injoignable : une erreur, pas « absente »")
	}
}

func TestFullTag(t *testing.T) {
	for _, c := range []struct{ tag, release, want string }{{"v4", "4.0.1", "v4.0.1"}, {"9", "v9.1.2", "9.1.2"}, {"18-alpine", "18.6", "18.6-alpine"},
		{"latest", "4.0.1", ""}, {"v4", "nightly", ""}, {"v4", "4.0.1-rc1", ""}} {
		if got := FullTag(c.tag, c.release); got != c.want {
			t.Errorf("FullTag(%q, %q) = %q, attendu %q", c.tag, c.release, got, c.want)
		}
	}
}

func TestNextTags(t *testing.T) {
	for _, c := range []struct{ tag, release, want string }{
		{"v1.8.1", "v1.8.3", "v1.8.3 1.8.3"},
		{"3.9.0", "v3.10.0", "3.10.0 v3.10.0"}, // l'image n'a pas le « v » de sa release
		{"8", "9.1.2", "9 v9"},
		{"v3", "v4.0.1", "v4 4"},
		{"v3.6", "v4.1.2", "v4.1 4.1"},
		{"18-alpine", "19.2.0", "19-alpine v19-alpine"},
		{"0.21.2-alpine", "v0.22.0", "0.22.0-alpine v0.22.0-alpine"},
		{"24.04.1", "24.10", ""},     // la release ne dit pas la version complète
		{"latest", "v2.0.0", ""},     // rien à changer
		{"v1.8.1", "nightly", ""},    // illisible
		{"v1.8.1", "v2.0.0-rc1", ""}, // préversion
	} {
		if got := strings.Join(NextTags(c.tag, c.release), " "); got != c.want {
			t.Errorf("NextTags(%q, %q) = %q, attendu %q", c.tag, c.release, got, c.want)
		}
	}
}

func TestWithLoginKeepsTheRestOfTheFile(t *testing.T) {
	read := func(raw []byte) func(string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return DockerConfigCreds(dir)
	}
	for _, start := range []string{"", " \n", "{}", `{"auths":null}`} {
		raw, err := WithLogin([]byte(start), "ghcr.io", "moi", "je:ton")
		if err != nil {
			t.Fatalf("%q : %v", start, err)
		}
		if u, p := read(raw)("ghcr.io"); u != "moi" || p != "je:ton" {
			t.Errorf("%q : %q %q", start, u, p)
		}
	}
	old := `{"auths":{"docker.io":{"auth":"eDp5"},"https://index.docker.io/v1/":{"auth":"eDp5"},"quay.io":{"auth":"eDp5","email":"z"}},"psFormat":"table","credHelpers":{"autre.example":"pass"}}`
	raw, err := WithLogin([]byte(old), "docker.io", "moi", "b")
	if err != nil {
		t.Fatal(err)
	}
	creds := read(raw)
	if u, p := creds("docker.io"); u != "moi" || p != "b" {
		t.Errorf("docker.io : %q %q", u, p)
	}
	if u, _ := creds("quay.io"); u != "x" {
		t.Errorf("quay.io : %q", u)
	}
	if s := string(raw); strings.Count(s, "docker.io") != 1 || !strings.Contains(s, "https://index.docker.io/v1/") || !strings.Contains(s, `"psFormat": "table"`) ||
		!strings.Contains(s, `"email": "z"`) || !strings.Contains(s, "autre.example") {
		t.Errorf("fichier :\n%s", s)
	}
	for _, bad := range []string{"{", "[]", `"SECRET"`, "null", `{"auths":[]}`, `{"auths":"SECRET"}`} {
		if out, err := WithLogin([]byte(bad), "ghcr.io", "a", "b"); err == nil || out != nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%q : %q, %v", bad, out, err)
		}
	}
	// un gestionnaire d'identifiants passerait avant : la connexion écrite ici ne servirait jamais à docker
	for _, helper := range []string{`{"credsStore":"pass"}`, `{"credHelpers":{"ghcr.io":"pass"}}`} {
		if _, err := WithLogin([]byte(helper), "ghcr.io", "a", "b"); !errors.Is(err, ErrHelper) {
			t.Errorf("%s : %v", helper, err)
		}
	}
}

func TestHostOf(t *testing.T) {
	for in, want := range map[string]string{"ghcr.io": "ghcr.io", "https://GHCR.io/": "ghcr.io", "ghcr.io/acme/app": "ghcr.io", "docker.io": "docker.io",
		"https://index.docker.io/v1/": "docker.io", "hub.docker.com": "docker.io", "registre.example:5000": "registre.example:5000", "localhost": "localhost",
		"": "", "ghp_abcdef": "", "a b.c": "", "-p": "", "ghcr.io;x": ""} {
		if got, ok := HostOf(in); ok != (want != "") || ok && got != want {
			t.Errorf("%q : %q %v", in, got, ok)
		}
	}
}

// Un registre protégé par un simple mot de passe (Basic) : sans compte ou avec un mauvais, l'image est illisible, comme sur les autres
// registres ; ce n'est pas une panne, donc la connexion peut être proposée.
func TestAvailable_BasicRegistry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user, pass, _ := req.BasicAuth(); user != "moi" || pass != "secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="Registry"`)
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	for creds, want := range map[[2]string]bool{{"", ""}: false, {"moi", "faux"}: false, {"moi", "secret"}: true} {
		c := New(Options{BaseURL: srv.URL, HubAPI: srv.URL, Creds: func(string) (string, string) { return creds[0], creds[1] }})
		if got, err := c.Available("registre.example/app:1"); err != nil || got != want {
			t.Errorf("%q : %v, %v ; attendu %v", creds, got, err, want)
		}
	}
}
