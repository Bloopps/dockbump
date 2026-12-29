package pagesrv

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/page"
)

const testHost = "192.0.2.10:8095"

var fixedNow = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func newTest(t *testing.T, snap *page.Snapshot) (*Server, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), page.Dir)
	if snap != nil {
		if err := page.Write(dir, snap); err != nil {
			t.Fatal(err)
		}
	}
	return New(Options{Dir: dir, Host: testHost, Now: func() time.Time { return fixedNow }}), dir
}

func get(s *Server, method, path, host string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+host+path, nil)
	r.Host = host
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestServer_RoutesAndHeaders(t *testing.T) {
	s, _ := newTest(t, demoSnapshot("etats", fixedNow))
	for path, ct := range map[string]string{"/": "text/html", "/app.js": "text/javascript", "/app.css": "text/css", "/etat.json": "application/json"} {
		for _, m := range []string{http.MethodGet, http.MethodHead} {
			w := get(s, m, path, testHost)
			if w.Code != 200 {
				t.Fatalf("%s %s : code %d", m, path, w.Code)
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), ct) {
				t.Errorf("%s : type %q", path, w.Header().Get("Content-Type"))
			}
			h := w.Header()
			if h.Get("Content-Security-Policy") != csp || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
				t.Errorf("%s %s : en-têtes de sécurité manquants : %v", m, path, h)
			}
			if m == http.MethodHead && w.Body.Len() != 0 {
				t.Errorf("HEAD %s : corps non vide", path)
			}
			if m == http.MethodGet && w.Body.Len() == 0 {
				t.Errorf("GET %s : corps vide", path)
			}
		}
	}
	if got := get(s, "GET", "/etat.json", testHost).Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("/etat.json : Cache-Control %q", got)
	}
}

func TestServer_CSPForbidsEverythingButItself(t *testing.T) {
	for _, want := range []string{"default-src 'none'", "script-src 'self'", "style-src 'self'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP sans %q : %s", want, csp)
		}
	}
	if strings.Contains(csp, "unsafe") || strings.Contains(csp, "http") || strings.Contains(csp, "*") {
		t.Errorf("CSP trop large : %s", csp)
	}
}

// Sur la machine elle-même, « localhost » marche quand le serveur y écoute, avec le bon port seulement ; un refus dit où aller.
func TestServer_AcceptsLocalhostOnlyWhenItListensThere(t *testing.T) {
	code := func(s *Server, host string) (int, string) {
		w := get(s, "GET", "/", host)
		return w.Code, w.Body.String()
	}
	for _, local := range []bool{false, true} {
		s := New(Options{Dir: t.TempDir(), Host: testHost, Local: local})
		for _, h := range []string{"localhost:8095", "127.0.0.1:8095"} {
			if c, _ := code(s, h); (c == 200) != local {
				t.Errorf("Local %v, Host %q : code %d", local, h, c)
			}
		}
		for _, h := range []string{"localhost", "localhost:9999", "localhost.evil.example:8095", "homelab:8095"} {
			if c, body := code(s, h); c != http.StatusMisdirectedRequest || !strings.Contains(body, "https://"+testHost+"/") {
				t.Errorf("Host %q : code %d, %q", h, c, body)
			}
		}
	}
}

func TestLoopback_ListensOnTheSamePortOrNotAtAll(t *testing.T) {
	ln := Loopback("192.0.2.10:0")
	if ln == nil || !strings.HasPrefix(ln.Addr().String(), "127.0.0.1:") {
		t.Fatalf("écoute locale : %v", ln)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	if again := Loopback("192.0.2.10:" + port); again != nil {
		t.Error("port déjà pris : pas d'écoute locale, sans erreur")
	}
	if Loopback("127.0.0.1:8095") != nil {
		t.Error("déjà sur le bouclage")
	}
}

func TestServer_RefusesOtherHosts(t *testing.T) { // rebinding DNS : seul l'en-tête Host « adresse:port » passe
	s, _ := newTest(t, demoSnapshot("calme", fixedNow))
	for _, h := range []string{"evil.example.org", "evil.example.org:8095", "192.0.2.10", "192.0.2.10:9999", "127.0.0.1:8095", "", "192.0.2.10:8095.evil.example.org"} {
		for _, p := range []string{"/", "/etat.json", "/app.js"} {
			r := httptest.NewRequest("GET", p, nil)
			r.Host = h
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != http.StatusMisdirectedRequest {
				t.Errorf("Host %q %s : code %d, attendu 421", h, p, w.Code)
			}
			if strings.Contains(w.Body.String(), "calme") || strings.Contains(w.Body.String(), "blog") {
				t.Errorf("Host %q : l'état fuit dans un refus", h)
			}
		}
	}
}

func TestServer_MethodsAndUnknownRoutes(t *testing.T) {
	s, _ := newTest(t, demoSnapshot("calme", fixedNow))
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS"} {
		w := get(s, m, "/etat.json", testHost)
		if w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s : code %d, Allow %q", m, w.Code, w.Header().Get("Allow"))
		}
	}
	for _, p := range []string{"/x", "/etat", "/etat.json/", "/app.js.map", "/../etc/passwd", "/web/index.html", "/index.html", "/page.json", "/state.json", "//app.js"} {
		if w := get(s, "GET", p, testHost); w.Code != 404 {
			t.Errorf("%s : code %d, attendu 404", p, w.Code)
		}
	}
	// 404 et 405 portent aussi les en-têtes de sécurité
	if get(s, "GET", "/x", testHost).Header().Get("Content-Security-Policy") == "" {
		t.Error("404 sans CSP")
	}
	// la chaîne de requête n'ouvre rien d'autre
	if w := get(s, "GET", "/etat.json?../../state.json", testHost); w.Code != 200 || strings.Contains(w.Body.String(), "webhook") {
		t.Errorf("chaîne de requête : code %d", w.Code)
	}
}

func decode(t *testing.T, w *httptest.ResponseRecorder) State {
	t.Helper()
	var st State
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("/etat.json illisible : %v\n%s", err, w.Body.String())
	}
	return st
}

func TestServer_StateContent(t *testing.T) {
	snap := demoSnapshot("etats", fixedNow)
	s, _ := newTest(t, snap)
	st := decode(t, get(s, "GET", "/etat.json", testHost))
	if st.Schema != page.Schema || st.Now != fixedNow.Unix() || st.Snapshot == nil || len(st.Snapshot.Apps) != len(snap.Apps) || st.Screen != nil {
		t.Fatalf("état inattendu : %+v", st)
	}
	if st.Down != nil || st.Snapshot.Timer == nil || st.Snapshot.Timer.Next != fixedNow.Add(52*time.Minute).Unix() {
		t.Errorf("passage à l'heure : l'outil tourne, heure prévue gardée ; reçu %+v %+v", st.Down, st.Snapshot.Timer)
	}
}

func TestServer_StateErrors(t *testing.T) {
	// aucun instantané
	s, dir := newTest(t, nil)
	st := decode(t, get(s, "GET", "/etat.json", testHost))
	if st.Snapshot != nil || !reflect.DeepEqual(st.Screen, screenEmpty) {
		t.Errorf("sans instantané : %+v", st)
	}
	// instantané illisible
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, page.File), []byte("{pas du json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st = decode(t, get(s, "GET", "/etat.json", testHost)); st.Snapshot != nil || !reflect.DeepEqual(st.Screen, screenBroken) {
		t.Errorf("instantané cassé : %+v", st)
	}
	// format plus récent : l'outil a changé de version, pas ce processus ; plus ancien : le prochain passage l'écrira
	if err := os.WriteFile(filepath.Join(dir, page.File), []byte(`{"schema": 99, "apps": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if st = decode(t, get(s, "GET", "/etat.json", testHost)); st.Snapshot != nil || !reflect.DeepEqual(st.Screen, screenNewer) {
		t.Errorf("format plus récent : %+v", st)
	}
	if err := os.WriteFile(filepath.Join(dir, page.File), []byte(`{"schema": 1, "apps": [{"when": "x"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if st = decode(t, get(s, "GET", "/etat.json", testHost)); st.Snapshot != nil || !reflect.DeepEqual(st.Screen, screenOld) {
		t.Errorf("format plus ancien : %+v", st)
	}
	// un passage est en cours : son résultat arrive, rien à lancer ; sauf si c'est la page qu'il faut redémarrer
	mark := func(age time.Duration) func() {
		end := page.Begin(dir)
		at := fixedNow.Add(-age)
		if err := os.Chtimes(filepath.Join(dir, "en-cours"), at, at); err != nil {
			t.Fatal(err)
		}
		return end
	}
	for _, c := range []struct {
		body string
		age  time.Duration
		want *Screen
	}{
		{"", time.Minute, screenRuns}, {"{pas du json", time.Minute, screenRuns}, {`{"schema": 1}`, time.Minute, screenRuns},
		{`{"schema": 99}`, time.Minute, screenNewer}, {"", time.Hour, screenEmpty},
	} {
		os.Remove(filepath.Join(dir, page.File))
		if c.body != "" {
			if err := os.WriteFile(filepath.Join(dir, page.File), []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		end := mark(c.age)
		if st = decode(t, get(s, "GET", "/etat.json", testHost)); !reflect.DeepEqual(st.Screen, c.want) {
			t.Errorf("passage en cours depuis %v, instantané %q : %+v", c.age, c.body, st.Screen)
		}
		end()
	}
	// l'erreur ne recopie ni le chemin ni le contenu du fichier
	if strings.Contains(get(s, "GET", "/etat.json", testHost).Body.String(), dir) {
		t.Error("le chemin du dossier d'état fuit dans /etat.json")
	}
}

func TestServer_NeverServesSecrets(t *testing.T) {
	snap := demoSnapshot("etats", fixedNow)
	s, dir := newTest(t, snap)
	// à côté de l'instantané : rien d'autre ne doit être joignable, même s'il traîne dans le dossier
	for _, f := range []string{"state.json", "webhook", "secret.txt"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("https://discord.example.org/api/webhooks/1/hunter2"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"/", "/app.js", "/app.css", "/etat.json", "/state.json", "/webhook", "/secret.txt", "/page/state.json"} {
		body := get(s, "GET", p, testHost).Body.String()
		for _, bad := range []string{"hunter2", "webhooks/", "ghp_", "github_pat_"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contient %q", p, bad)
			}
		}
	}
}

func TestServer_DownInState(t *testing.T) {
	snap := demoSnapshot("calme", fixedNow)
	snap.Timer = &page.Timer{Active: "active", Next: fixedNow.Add(-45 * time.Minute).Unix()} // le passage prévu manque depuis 45 min
	s, _ := newTest(t, snap)
	st := decode(t, get(s, "GET", "/etat.json", testHost))
	if st.Down == nil || st.Down.Cmd != cmdStatus || st.Snapshot == nil || st.Snapshot.Timer == nil || st.Snapshot.Timer.Next != snap.Timer.Next {
		t.Errorf("passage manquant : %+v", st)
	}
	snap.Timer.Next = fixedNow.Add(20 * time.Minute).Unix()
	s, _ = newTest(t, snap)
	if st = decode(t, get(s, "GET", "/etat.json", testHost)); st.Down != nil {
		t.Errorf("prochain passage dans 20 min : dit arrêté %+v", st.Down)
	}
}

func TestServe_StopsGracefullyOnCancel(t *testing.T) {
	s, _ := newTest(t, demoSnapshot("calme", fixedNow))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s = New(Options{Dir: s.dir, Host: ln.Addr().String(), Now: s.now})
	cert := newCert(t, "", net.ParseIP("127.0.0.1"), time.Now())
	pool := x509.NewCertPool()
	pool.AddCert(cert.classic.cur.Leaf)
	pool.AddCert(cert.pq.cur.Leaf)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, DisableKeepAlives: true}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln, nil, cert, s) }()
	resp, err := client.Get("https://" + s.host + "/etat.json")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("code %d", resp.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("arrêt : %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("le serveur ne s'arrête pas")
	}
	if resp, err := client.Get("https://" + s.host + "/"); err == nil {
		resp.Body.Close()
		t.Error("le serveur répond encore après l'arrêt")
	}
}

func TestListenAt_RefusesPublicAndWildcard(t *testing.T) {
	for _, a := range []string{"0.0.0.0:0", ":0", "[::]:0", "[::1]:0", "8.8.8.8:8095", "203.0.113.5:8095", "192.0.2.10", "127.0.0.1:0x10", "localhost:80", "127.0.0.1:70000"} {
		if ln, _, err := ListenAt(a); err == nil {
			ln.Close()
			t.Errorf("%s : écoute acceptée", a)
		}
	}
	ln, host, err := ListenAt("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if !strings.HasPrefix(host, "127.0.0.1:") {
		t.Errorf("adresse %q", host)
	}
}

func TestHTTPServer_HasBoundedTimeoutsAndHeaders(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler())
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.WriteTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Errorf("délais non bornés : %v %v %v %v", srv.ReadHeaderTimeout, srv.ReadTimeout, srv.WriteTimeout, srv.IdleTimeout)
	}
	if srv.MaxHeaderBytes <= 0 || srv.MaxHeaderBytes > 64<<10 {
		t.Errorf("taille d'en-têtes : %d", srv.MaxHeaderBytes)
	}
}

func TestValidPort(t *testing.T) {
	for p, ok := range map[int]bool{0: false, -1: false, 1: true, 8095: true, 65535: true, 65536: false} {
		if (validPort(p) == nil) != ok {
			t.Errorf("port %d : %v", p, validPort(p))
		}
	}
}

func TestListen_RefusesInvalidPortsBeforeAnythingElse(t *testing.T) {
	for _, p := range []int{0, -1, 65536, 100000} {
		if ln, _, err := Listen(p); err == nil {
			ln.Close()
			t.Errorf("port %d accepté", p)
		}
	}
}

// Un écart ferait recharger la page sans fin ; un numéro oublié laisserait un onglet ouvert dessiner un format qu'il ne connaît pas.
func TestThePageScriptExpectsTheSnapshotFormat(t *testing.T) {
	js, err := assets.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("const SCHEMA = %d,", page.Schema); !strings.Contains(string(js), want) {
		t.Errorf("app.js n'attend pas le format %d", page.Schema)
	}
}

// Une nature inconnue du script l'arrêterait en plein dessin : la page resterait blanche.
func TestThePageScriptKnowsEveryKind(t *testing.T) {
	js, err := assets.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for kind := range page.Rank {
		if !strings.Contains(string(js), " "+kind+`: ["`) {
			t.Errorf("app.js ne connaît pas la nature %q", kind)
		}
	}
}
