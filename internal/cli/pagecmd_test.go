package cli

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/page"
)

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// startPage lance `dockbump page` dans le processus, sur le bouclage.
func startPage(t *testing.T, state string, vars map[string]string, args ...string) (addr string, stop func() int, out *lockedBuf, errOut *lockedBuf) {
	t.Helper()
	out, errOut = &lockedBuf{}, &lockedBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	env := &Env{Stdout: out, Stderr: errOut, Version: "test", PageContext: ctx,
		Getenv: func(k string) string {
			if k == "STATE_DIRECTORY" {
				return state
			}
			return vars[k]
		}}
	done := make(chan int, 1)
	go func() { done <- Main(append([]string{"page"}, args...), env) }()
	re := regexp.MustCompile(`https://([0-9.]+:[0-9]+)/`)
	for i := 0; i < 200; i++ {
		if m := re.FindStringSubmatch(out.String()); m != nil {
			addr = m[1]
			break
		}
		select {
		case code := <-done:
			cancel()
			t.Fatalf("la page s'est arrêtée (code %d) : %s %s", code, out, errOut)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if addr == "" {
		cancel()
		t.Fatalf("aucune adresse annoncée : %s %s", out, errOut)
	}
	return addr, func() int { cancel(); return <-done }, out, errOut
}

func fetch(t *testing.T, url string) (int, string) {
	t.Helper()
	// le certificat est vérifié dans internal/pagesrv ; ici, seulement ce que la commande sert
	resp, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}).Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestPage_ServesTheSnapshotOfTheStateDirectory(t *testing.T) {
	state := t.TempDir()
	snap := &page.Snapshot{Start: 1797854340, End: 1797854400, Cmd: "check", Apps: []page.App{{Name: "blog", Kind: page.KindOK, Ver: page.Ver{Cur: "6.4.2"}, Sig: "ok"}}}
	if err := page.Write(filepath.Join(state, page.Dir), snap); err != nil {
		t.Fatal(err)
	}
	addr, stop, _, _ := startPage(t, state, map[string]string{"DOCKBUMP_PAGE_ADDR": "127.0.0.1:0"})
	code, body := fetch(t, "https://"+addr+"/etat.json")
	if code != 200 || !strings.Contains(body, `"name":"blog"`) {
		t.Fatalf("code %d : %s", code, body)
	}
	if code, body := fetch(t, "https://"+addr+"/"); code != 200 || !strings.Contains(body, "app.js") {
		t.Errorf("page d'accueil : %d", code)
	}
	if got := stop(); got != 0 {
		t.Errorf("arrêt propre : code %d", got)
	}
}

// Le certificat survit au redémarrage : le navigateur ne redemande pas de l'accepter.
func TestPage_KeepsItsCertificateInItsOwnDirectory(t *testing.T) {
	state, cache := t.TempDir(), t.TempDir()
	print := regexp.MustCompile(`[0-9A-F:]{95}`)
	var seen []string
	for range 2 {
		_, stop, out, _ := startPage(t, state, map[string]string{"DOCKBUMP_PAGE_ADDR": "127.0.0.1:0", "CACHE_DIRECTORY": cache})
		stop()
		m := print.FindAllString(out.String(), -1)
		if len(m) != 2 || strings.Contains(out.String(), "ne peut pas être conservé") {
			t.Fatalf("empreinte non annoncée, ou certificat dit non gardé : %s", out)
		}
		seen = append(seen, strings.Join(m, " "))
	}
	if seen[0] != seen[1] {
		t.Errorf("certificat refait au redémarrage : %v", seen)
	}
}

func TestPage_NeedsNoConfigurationNoLockAndWritesNothing(t *testing.T) {
	state := t.TempDir()
	addr, stop, _, _ := startPage(t, state, map[string]string{"DOCKBUMP_PAGE_ADDR": "127.0.0.1:0", "CONFIGURATION_DIRECTORY": filepath.Join(t.TempDir(), "absent")})
	if code, body := fetch(t, "https://"+addr+"/etat.json"); code != 200 || !strings.Contains(body, "Aucune vérification enregistrée") {
		t.Errorf("sans instantané : %d %s", code, body)
	}
	stop()
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Errorf("la page a écrit dans le dossier d'état : %v", entries)
	}
}

func TestPage_RefusesNonLoopbackTestAddressAndBadPorts(t *testing.T) {
	for _, a := range []string{"0.0.0.0:0", "192.168.1.5:0", "8.8.8.8:80", "[::]:0", "localhost:0"} {
		var out, errOut lockedBuf
		env := &Env{Stdout: &out, Stderr: &errOut, Getenv: func(k string) string {
			if k == "DOCKBUMP_PAGE_ADDR" {
				return a
			}
			return ""
		}, PageContext: canceled()}
		if code := Main([]string{"page"}, env); code != 2 { // erreur d'usage : refusée avant toute écoute
			t.Errorf("%s : code %d, attendu 2 (%s)", a, code, out.String())
		}
	}
	for _, p := range []string{"0", "65536", "-1", "abc", ""} {
		var out, errOut lockedBuf
		env := &Env{Stdout: &out, Stderr: &errOut, Getenv: func(string) string { return "" }, PageContext: canceled()}
		if code := Main([]string{"page", "--port", p}, env); code != 2 {
			t.Errorf("--port %q : code %d, attendu 2", p, code)
		}
	}
	// un nom en trop est une erreur d'usage
	var out, errOut lockedBuf
	if code := Main([]string{"page", "blog"}, &Env{Stdout: &out, Stderr: &errOut, PageContext: canceled()}); code != 2 {
		t.Errorf("argument en trop : code %d", code)
	}
}

func canceled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestPage_IsListedInTheHelp(t *testing.T) {
	var out lockedBuf
	Main([]string{"help", "page"}, &Env{Stdout: &out})
	if !strings.Contains(out.String(), "--port PORT") {
		t.Error("l'aide ne cite pas la commande page")
	}
}
