package pagesrv

import (
	"regexp"
	"strings"
	"testing"
)

func asset(t *testing.T, name string) string {
	t.Helper()
	b, err := assets.ReadFile("web/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// La page se bâtit sans innerHTML : rien de ce que l'instantané contient n'est jamais interprété comme du HTML.
func TestWeb_NoHTMLInjectionSinks(t *testing.T) {
	js := asset(t, "app.js")
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "setTimeout(\"", "setInterval(\"", "createContextualFragment", "srcdoc", "DOMParser"} {
		if strings.Contains(js, bad) {
			t.Errorf("app.js contient %q", bad)
		}
	}
	// pas de gestionnaire d'événement ni de style en ligne dans ce que le script pose
	if m := regexp.MustCompile(`setAttribute\(\s*["']on`).FindString(js); m != "" {
		t.Errorf("app.js pose un gestionnaire en ligne : %s", m)
	}
	if m := regexp.MustCompile(`setAttribute\(\s*["']style`).FindString(js); m != "" {
		t.Errorf("app.js pose un attribut style (refusé par la CSP) : %s", m)
	}
}

func TestWeb_IndexHasNothingInline(t *testing.T) {
	html := asset(t, "index.html")
	if regexp.MustCompile(`(?i)<script[^>]*>[^<]`).MatchString(html) {
		t.Error("script en ligne dans index.html")
	}
	for _, re := range []string{`(?i)\sstyle\s*=`, `(?i)\son[a-z]+\s*=`, `(?i)<style`, `(?i)javascript:`} {
		if regexp.MustCompile(re).MatchString(html) {
			t.Errorf("index.html contient %s", re)
		}
	}
	if !strings.Contains(html, `src="/app.js"`) || !strings.Contains(html, `href="/app.css"`) {
		t.Error("index.html ne charge pas /app.js et /app.css")
	}
}

func TestWeb_NothingLoadedFromOutside(t *testing.T) {
	ext := regexp.MustCompile(`(?i)(https?:)?//[a-z0-9.-]+\.[a-z]{2,}`)
	for _, f := range []string{"index.html", "app.css"} {
		if m := ext.FindString(asset(t, f)); m != "" {
			t.Errorf("%s référence une adresse extérieure : %s", f, m)
		}
	}
	css := asset(t, "app.css")
	if strings.Contains(css, "@import") || strings.Contains(css, "url(http") || strings.Contains(css, "@font-face") {
		t.Error("app.css charge quelque chose de l'extérieur")
	}
	js := asset(t, "app.js")
	for _, bad := range []string{"XMLHttpRequest", "WebSocket", "EventSource", "sendBeacon", "importScripts", "import("} {
		if strings.Contains(js, bad) {
			t.Errorf("app.js utilise %s", bad)
		}
	}
	// le seul appel réseau est /etat.json, sans cache
	if got := regexp.MustCompile(`fetch\(([^)]*)\)`).FindAllStringSubmatch(js, -1); len(got) != 1 || !strings.Contains(got[0][1], `"/etat.json"`) || !strings.Contains(got[0][1], `no-store`) {
		t.Errorf("appels fetch : %v", got)
	}
}

func TestWeb_LinksAreHTTPSOnlyWithNoOpener(t *testing.T) {
	js := asset(t, "app.js")
	if !strings.Contains(js, `startsWith("https://")`) || !strings.Contains(js, `noopener noreferrer`) {
		t.Error("liens : https obligatoire et noopener noreferrer")
	}
	if regexp.MustCompile(`\.href\s*=`).FindAllString(js, -1); len(regexp.MustCompile(`\.href\s*=`).FindAllString(js, -1)) != 1 {
		t.Error("une seule affectation d'adresse (dans link, après contrôle) est attendue")
	}
}

func TestWeb_NoThirdPartyOrDemoLeftovers(t *testing.T) {
	for _, f := range []string{"index.html", "app.js", "app.css"} {
		s := asset(t, f)
		for _, bad := range []string{"MOCK_STATIC", "DEMO", ".sim", "192.168.", "Math.random", "console.log", "debugger"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contient %q", f, bad)
			}
		}
	}
}
