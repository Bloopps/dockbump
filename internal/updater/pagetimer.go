package updater

import (
	"strconv"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/page"
)

// timerArgv : lecture (seule) du minuteur de l'outil. Les heures sortent en secondes epoch (« @1797880023 »).
var timerArgv = []string{"systemctl", "--timestamp=unix", "show", "dockbump.timer", "--property=ActiveState,NextElapseUSecRealtime"}

const timerTimeout = 5 * time.Second

// pageTimer lit le minuteur pour l'instantané. nil si systemd ne répond pas (lancement hors systemd, commande absente,
// délai dépassé) ou répond autre chose qu'un mot d'état et une heure : la page ne montre pas ce qu'elle ne sait pas.
func (u *Updater) pageTimer() *page.Timer {
	r := u.run.Run(timerArgv, false, timerTimeout)
	if r.RC != 0 {
		return nil
	}
	t := &page.Timer{}
	for _, line := range strings.Split(r.Out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "ActiveState":
			if v = strings.TrimSpace(v); stateWord(v) {
				t.Active = v
			}
		case "NextElapseUSecRealtime":
			if n, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(v), "@"), 10, 64); err == nil && n > 0 && strings.HasPrefix(strings.TrimSpace(v), "@") {
				t.Next = n
			}
		}
	}
	if t.Active == "" && t.Next == 0 {
		return nil
	}
	return t
}

// stateWord : un mot d'état systemd (« active », « inactive »…), rien d'autre.
func stateWord(v string) bool {
	if v == "" || len(v) > 32 {
		return false
	}
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c == '-') {
			return false
		}
	}
	return true
}
