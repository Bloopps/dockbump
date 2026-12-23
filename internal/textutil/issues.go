package textutil

import (
	"regexp"
	"strings"
)

// Issue est une issue GitHub réduite aux champs utiles (veille des plugins Traefik). Les pull requests ne sont pas
// gardées. Les champs sont dans l'ordre alphabétique de leurs clés JSON.
type Issue struct {
	Closed  int64    `json:"closed,omitempty"` // fermeture (0 : ouverte)
	Created int64    `json:"created"`
	Labels  []string `json:"labels,omitempty"`
	N       int      `json:"n"`
	Reason  string   `json:"reason,omitempty"` // state_reason : completed, not_planned, duplicate, reopened
	State   string   `json:"state"`            // open ou closed
	Title   string   `json:"title"`
}

var reasonRE = regexp.MustCompile(`^[a-z_]{1,20}$`)

// MaxIssueLabels borne les étiquettes gardées par issue.
const MaxIssueLabels = 10

// CompactIssue réduit une issue GitHub (JSON décodé) aux champs utiles ; false si inutilisable ou si c'est une pull
// request (la liste des issues de l'API contient aussi les pull requests).
func CompactIssue(v any) (Issue, bool) {
	m, ok := asMap(v)
	if !ok {
		return Issue{}, false
	}
	if pr, has := m["pull_request"]; has && pr != nil {
		return Issue{}, false
	}
	num, ok := m["number"].(float64)
	if !ok || num < 1 || num > 1e9 || num != float64(int(num)) {
		return Issue{}, false
	}
	st, _ := m["state"].(string)
	if st != "open" && st != "closed" {
		return Issue{}, false
	}
	created, ok := ParseISO(strings.ReplaceAll(pubString(m["created_at"]), "Z", "+00:00"))
	if !ok {
		return Issue{}, false
	}
	is := Issue{N: int(num), State: st, Created: created, Title: CleanValue(m["title"], 120)}
	if st == "closed" {
		if closed, ok := ParseISO(strings.ReplaceAll(pubString(m["closed_at"]), "Z", "+00:00")); ok {
			is.Closed = closed
		}
	}
	if r, ok := m["state_reason"].(string); ok && reasonRE.MatchString(r) {
		is.Reason = r
	}
	if labels, ok := m["labels"].([]any); ok {
		for _, l := range labels {
			lm, ok := asMap(l)
			if !ok {
				continue
			}
			if name := CleanValue(lm["name"], 40); name != "" && len(is.Labels) < MaxIssueLabels {
				is.Labels = append(is.Labels, name)
			}
		}
	}
	return is, true
}

var (
	// Étiquettes et débuts de titre qui marquent une demande, une question ou de la documentation :
	// elles ne bloquent pas une mise à jour de plugin.
	notBugLabels = []string{"enhancement", "feature", "question", "documentation", "docs"}
	notBugTitle  = regexp.MustCompile(`(?i)^\s*(?:\[\s*(?:feature|feat|question|docs?|documentation)\s*\]|feature request\b)`)
	bugTitle     = regexp.MustCompile(`(?i)\bbug\b`)
)

// NotABug : l'issue est marquée demande, question ou documentation (étiquette qui contient un de ces mots, ou début de
// titre) et n'a pas d'étiquette bug : une étiquette bug l'emporte toujours.
func (is Issue) NotABug() bool {
	marked := notBugTitle.MatchString(is.Title)
	for _, l := range is.Labels {
		low := strings.ToLower(l)
		if strings.Contains(low, "bug") {
			return false
		}
		for _, w := range notBugLabels {
			if strings.Contains(low, w) {
				marked = true
			}
		}
	}
	return marked
}

// MarkedBug : l'issue est marquée bug (étiquette qui contient « bug », ou « bug » dans le titre).
func (is Issue) MarkedBug() bool {
	for _, l := range is.Labels {
		if strings.Contains(strings.ToLower(l), "bug") {
			return true
		}
	}
	return bugTitle.MatchString(is.Title)
}
