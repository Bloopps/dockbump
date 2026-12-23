package smoke

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStatusDoesNotFollowRedirects(t *testing.T) {
	var hits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, target.URL, http.StatusFound)
		case "/ua":
			if r.Header.Get("User-Agent") != "dockbump/1.0" {
				w.WriteHeader(http.StatusTeapot)
			}
		case "/denied":
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()
	for path, want := range map[string]int{"/redirect": 302, "/ua": 200, "/denied": 403, "/nope-ok": 200} {
		if got := Status(srv.URL+path, time.Second); got != want {
			t.Errorf("%s : %d ; attendu %d", path, got, want)
		}
	}
	if hits != 0 {
		t.Errorf("la redirection a été suivie (%d requête(s))", hits)
	}
}

func TestStatusUnreachable(t *testing.T) {
	if got := Status("http://127.0.0.1:9/", time.Second); got != 0 {
		t.Errorf("injoignable : %d", got)
	}
	if got := Status("://invalide", time.Second); got != 0 {
		t.Errorf("URL invalide : %d", got)
	}
}

func TestPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	if got := Port(srv.Listener.Addr().String(), time.Second); !got.Open || got.Code != 502 {
		t.Errorf("HTTP : %+v", got)
	}
	// un port qui accepte mais ne parle pas HTTP (ferme aussitôt) : ouvert, sans code
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("\x00\x01pas du http\n"))
			c.Close()
		}
	}()
	if got := Port(ln.Addr().String(), time.Second); !got.Open || got.Code != 0 {
		t.Errorf("autre protocole : %+v", got)
	}
	addr := ln.Addr().String()
	ln.Close()
	if got := Port(addr, time.Second); got.Open {
		t.Errorf("port fermé : %+v", got)
	}
}
