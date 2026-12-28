package textutil

import (
	"strings"
	"testing"
)

func TestClosest(t *testing.T) {
	names := []string{"check", "hold", "unhold", "list", "now", "boutique", "boutique/web"}
	for typed, want := range map[string]string{
		"chek": "check", "CHECK": "check", "hlod": "hold", "lsit": "list", "boutiqe": "boutique", "boutique/wbe": "boutique/web",
		"no": "now", "explose": "", "x": "", "": "", "status": "", strings.Repeat("a", 500): "",
	} {
		if got := Closest(typed, names); got != want {
			t.Errorf("%.20q : %q, attendu %q", typed, got, want)
		}
	}
}
