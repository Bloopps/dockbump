package updater

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/page"
)

// timerArgv : lecture (seule) du minuteur de l'outil. Les heures sortent en secondes epoch (« @1797880023 »).
var timerArgv = []string{"systemctl", "--timestamp=unix", "show", "dockbump.timer",
	"--property=ActiveState,NextElapseUSecRealtime,LastTriggerUSec,TimersCalendar"}

const timerTimeout = 5 * time.Second

// hourly : un minuteur qui part toutes les heures, à la même minute, comme celui que l'outil installe.
var hourly = regexp.MustCompile(`^\{ OnCalendar=\*-\*-\* \*:\d\d:\d\d ;`)

// pace : quand part la vérification automatique. next : la prochaine ; every : l'intervalle entre deux. 0 : inconnu.
type pace struct{ next, every int64 }

// pageTimer lit le minuteur pour l'instantané. nil si systemd ne répond pas (lancement hors systemd, commande absente,
// délai dépassé) ou répond autre chose qu'un mot d'état et une heure : la page ne montre pas ce qu'elle ne sait pas.
func (u *Updater) pageTimer() (*page.Timer, pace) {
	r := u.run.Run(timerArgv, false, timerTimeout)
	if r.RC != 0 {
		return nil, pace{}
	}
	t, p, last, calendars := &page.Timer{}, pace{}, int64(0), 0
	for _, line := range strings.Split(r.Out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "ActiveState":
			if stateWord(v) {
				t.Active = v
			}
		case "NextElapseUSecRealtime":
			t.Next = epoch(v)
		case "LastTriggerUSec":
			last = epoch(v)
		case "TimersCalendar":
			if calendars++; calendars == 1 && hourly.MatchString(v) {
				p.every = 3600
			} else {
				p.every = 0
			}
		}
	}
	if t.Active == "" && t.Next == 0 {
		return nil, pace{}
	}
	p.next = t.Next
	if p.next == 0 && t.Active == "active" && last > 0 { // pendant la vérification qu'il a lancée, systemd ne dit pas l'heure de la suivante
		p.next = last + p.every
	}
	now := u.now()
	if p.next > 0 && p.next <= now && p.every > 0 { // une vérification de plus d'une heure
		p.next += ((now-p.next)/p.every + 1) * p.every
	}
	if p.next <= now { // rien de sûr : heure passée, ou rythme inconnu
		return t, pace{}
	}
	return t, p
}

// epoch : « @1797880023 » ; 0 pour tout le reste.
func epoch(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimPrefix(v, "@"), 10, 64)
	if err != nil || n < 0 || !strings.HasPrefix(v, "@") {
		return 0
	}
	return n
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
