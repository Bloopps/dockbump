package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/traefik"
	"github.com/Bloopps/dockbump/internal/updater"
)

func windowText(w textutil.Window) string {
	if !w.Set {
		return "à toute heure"
	}
	return fmt.Sprintf("%02d:%02d-%02d:%02d", w.Start/60, w.Start%60, w.End/60, w.End%60)
}

// Lignes de `list --json` (stables : des scripts peuvent s'en servir).
type listService struct {
	Name          string   `json:"name"`
	Followed      bool     `json:"followed"`
	Reason        string   `json:"reason,omitempty"` // non suivi : pourquoi ; erreur : laquelle
	Error         bool     `json:"error,omitempty"`
	Image         string   `json:"image,omitempty"`
	Mode          string   `json:"mode,omitempty"`
	DelaySeconds  int64    `json:"delay_seconds,omitempty"`
	Window        string   `json:"window,omitempty"`
	Group         string   `json:"group,omitempty"`
	Repo          string   `json:"repo,omitempty"`
	RepoLevel     string   `json:"repo_level,omitempty"`
	RepoSource    string   `json:"repo_source,omitempty"`
	Notes         bool     `json:"notes,omitempty"`
	TraefikConfig string   `json:"traefik_config,omitempty"`
	Held          bool     `json:"held,omitempty"`
	OtherDirs     []string `json:"other_dirs,omitempty"`
	LastError     string   `json:"last_error,omitempty"`
}

type listStack struct {
	Name     string        `json:"name"`
	Followed bool          `json:"followed"`
	Dir      string        `json:"dir,omitempty"`
	Problem  string        `json:"problem,omitempty"`
	Services []listService `json:"services"`
}

// listCmd : piles suivies, leurs services avec les réglages effectifs et ce qui a été détecté (avec la source), les
// pauses et la dernière erreur connue. Lecture seule ; aucun réseau (les dépôts viennent de l'état).
func listCmd(env *Env, g globals, run dockerx.Runner, asJSON, all bool, log func(string)) (int, error) {
	l, err := load(env, g, run, all)
	if err != nil {
		return 0, err
	}
	st, err := state.Load(l.paths.State)
	if err != nil {
		return 0, err
	}
	out := buildList(l, st, all)
	if asJSON {
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return 0, err
		}
		fmt.Fprintln(env.Stdout, string(b))
		return 0, nil
	}
	followed := 0
	for _, s := range out {
		if !s.Followed {
			continue
		}
		followed++
		head := s.Name
		if s.Dir != "" {
			head += " — " + s.Dir
		}
		log(head)
		if s.Problem != "" {
			log("  ERREUR : " + s.Problem)
		}
		for _, v := range s.Services {
			name := strings.TrimPrefix(v.Name, s.Name+"/")
			switch {
			case v.Error:
				log(fmt.Sprintf("  %s : ERREUR — %s", name, v.Reason))
				continue
			case !v.Followed:
				log(fmt.Sprintf("  %s : non suivi — %s", name, v.Reason))
				continue
			}
			parts := []string{modeWord(v.Mode)}
			if v.Mode == "auto" { // délai et fenêtre ne jouent que sur les installations faites par l'outil
				parts = append(parts, "délai "+textutil.FmtDuration(v.DelaySeconds), v.Window)
			}
			if v.Group != "" {
				parts = append(parts, "groupe "+v.Group)
			}
			switch {
			case v.Repo != "" && v.RepoSource == "":
				parts = append(parts, "dépôt "+v.Repo+" (écrit)")
			case v.Repo != "":
				parts = append(parts, fmt.Sprintf("dépôt %s (%s, %s)", v.Repo, v.RepoLevel, v.RepoSource))
			case v.RepoLevel != "":
				parts = append(parts, "aucun dépôt GitHub détecté")
			default:
				parts = append(parts, "dépôt pas encore détecté (au prochain passage)")
			}
			if !v.Notes {
				parts = append(parts, "notes de release désactivées")
			}
			if v.TraefikConfig != "" {
				parts = append(parts, "configuration Traefik "+v.TraefikConfig)
			}
			if v.Held {
				parts = append(parts, "EN PAUSE")
			}
			log(fmt.Sprintf("  %s : %s", name, strings.Join(parts, ", ")))
			if v.Image != "" {
				log("      image " + v.Image)
			}
			if len(v.OtherDirs) > 0 {
				log("      autres conteneurs du service créés depuis : " + strings.Join(v.OtherDirs, ", ") + " (non pilotés)")
			}
			if v.LastError != "" {
				log("      dernière erreur : " + v.LastError)
			}
		}
	}
	if followed == 0 {
		log("aucune pile suivie (dockbump add PILE, ou init)")
	}
	var others []string
	for _, s := range out {
		if !s.Followed {
			others = append(others, fmt.Sprintf("%s (%d service(s))", s.Name, len(s.Services)))
		}
	}
	switch {
	case all && len(others) > 0:
		log("piles non suivies : " + strings.Join(others, ", ") + " — dockbump add PILE pour en suivre une")
	case !all:
		log("(list --all montre aussi les piles non suivies)")
	}
	return 0, nil
}

func buildList(l *loaded, st *state.State, all bool) []listStack {
	byName := map[string]*stacks.Stack{}
	for _, s := range l.detected {
		byName[s.Name] = s
	}
	svcByName := map[string]*config.Service{}
	for _, s := range l.cfg.Services {
		svcByName[s.Name] = s
	}
	var out []listStack
	for _, sc := range l.choices.Stacks {
		ls := listStack{Name: sc.Name, Followed: true, Services: []listService{}}
		det := byName[sc.Name]
		if p, ok := svcByName[sc.Name]; ok && p.Problem != "" { // problème de pile (pile introuvable)
			ls.Problem = p.Problem
		}
		if rec := l.stacks[sc.Name]; rec != nil {
			ls.Dir = rec.WorkDir
		}
		if det != nil {
			for _, d := range det.Services {
				ls.Services = append(ls.Services, serviceRow(sc, d, svcByName[config.FullName(sc.Name, d.Name)], st))
			}
		}
		for _, name := range sc.SvcOrder { // table d'un service absent
			full := config.FullName(sc.Name, name)
			if p, ok := svcByName[full]; ok && p.Problem != "" && (det == nil || !hasService(det, name)) {
				ls.Services = append(ls.Services, listService{Name: full, Error: true, Reason: p.Problem})
			}
		}
		out = append(out, ls)
	}
	if all {
		names := make([]string, 0, len(byName))
		for n := range byName {
			if l.choices.Stack(n) == nil {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		for _, n := range names {
			ls := listStack{Name: n, Services: []listService{}}
			for _, d := range byName[n].Services {
				ls.Services = append(ls.Services, listService{Name: config.FullName(n, d.Name), Image: d.Image, Reason: d.Excluded})
			}
			if len(byName[n].Services) > 0 {
				ls.Dir = byName[n].Services[0].Location.WorkDir
			}
			out = append(out, ls)
		}
	}
	return out
}

func hasService(st *stacks.Stack, name string) bool {
	for _, s := range st.Services {
		if s.Name == name {
			return true
		}
	}
	return false
}

func serviceRow(sc *config.StackChoice, d *stacks.Service, svc *config.Service, st *state.State) listService {
	full := config.FullName(sc.Name, d.Name)
	row := listService{Name: full, Image: d.Image}
	switch {
	case slices.Contains(sc.Ignorer, d.Name):
		row.Reason = "listé dans « ignorer »"
		return row
	case d.Excluded != "":
		row.Reason = d.Excluded
		return row
	case svc == nil:
		return row
	case svc.Problem != "":
		row.Error, row.Reason = true, svc.Problem
		return row
	}
	row.Followed = true
	row.Mode, row.DelaySeconds, row.Window, row.Group = svc.Mode, svc.Cooldown, windowText(svc.Window), svc.Group
	row.Notes, row.TraefikConfig = svc.ReleaseNotes, svc.TraefikConfig
	if len(svc.Advisories) > 0 {
		row.Repo = strings.Join(svc.Advisories, ", ")
	} else if r := st.Repos[full]; r != nil {
		row.Repo, row.RepoLevel, row.RepoSource = r.Repo, r.Level, r.Source
	}
	row.Held = st.HasHold(full) || (svc.Group != "" && st.HasHold(svc.Group)) || st.HasHold(sc.Name)
	for _, o := range d.Others {
		row.OtherDirs = append(row.OtherDirs, o.WorkDir)
	}
	row.LastError = st.Errors[full]
	return row
}

// ── validate ──

// validate refait toutes les détections et dit ce qui ne peut pas l'être, sans rien toucher. --online : vérifie
// aussi que les dépôts écrits dans `depot` existent sur GitHub.
func validate(env *Env, g globals, run dockerx.Runner, online bool, log func(string)) (int, error) {
	l, err := load(env, g, run, false)
	if err != nil {
		return 0, err
	}
	problems := 0
	errorf := func(format string, a ...any) {
		log("ERREUR : " + fmt.Sprintf(format, a...))
		problems++
	}
	if r := run.Run([]string{"docker", "compose", "version", "--short"}, false, 30*time.Second); r.RC != 0 {
		errorf("« docker compose » indisponible : %s", shortErr(r))
	}
	tool := l.cfg.Settings.RegistryTool
	if tool == "buildx" {
		if r := run.Run([]string{"docker", "buildx", "version"}, false, 30*time.Second); r.RC != 0 {
			errorf("ni « docker buildx » ni regctl : impossible de lire les manifestes distants")
		}
	}
	log(fmt.Sprintf("outils : docker compose, lecture des registres par %s", tool))
	if old := outdatedUnits(env, l.paths.Config); len(old) > 0 {
		log("AVERTISSEMENT : unité(s) systemd d'une version plus ancienne que celle de cet outil ; `sudo dockbump migrate` les met à jour")
	}
	followed := 0
	for _, s := range l.cfg.Services {
		if s.Problem != "" {
			errorf("%s : %s", s.Name, s.Problem)
			continue
		}
		followed++
		if s.TraefikConfig != "" {
			if _, err := traefik.ReadPlugins(s.TraefikConfig); err != nil {
				errorf("%s : configuration Traefik illisible : %s (%v)", s.Name, s.TraefikConfig, err)
			} else {
				log(fmt.Sprintf("%s : configuration Traefik %s (plugins surveillés)", s.Name, s.TraefikConfig))
			}
			if s.PluginsMode == "auto" {
				if why := updater.TraefikAPIProblem(run, s); why != "" {
					errorf("%s : plugins = \"auto\" sans API de Traefik lisible dans le conteneur (%s) : ajouter l'entrée locale 127.0.0.1:8080 (docs/DEPLOIEMENT.md, « Plugins Traefik »)", s.Name, why)
				} else {
					log(fmt.Sprintf("%s : plugins en auto, API de Traefik lisible", s.Name))
				}
			}
		}
	}
	for _, sk := range l.skipped {
		log(fmt.Sprintf("%s : non suivi (%s)", sk.Name, sk.Reason))
	}
	if fi, err := os.Stat(l.paths.Webhook); err != nil || !fi.Mode().IsRegular() {
		log("AVERTISSEMENT : aucune URL de notification (sudo dockbump set-webhook) : rien ne sera notifié")
	} else if fi.Mode().Perm()&0o077 != 0 {
		log(fmt.Sprintf("AVERTISSEMENT : %s est lisible par d'autres comptes (chmod 600)", l.paths.Webhook))
	}
	if online {
		problems += checkRepos(env, l, log)
	}
	verdict := "OK"
	if problems > 0 {
		verdict = fmt.Sprintf("%d problème(s)", problems)
	}
	log(fmt.Sprintf("%d pile(s) suivie(s), %d service(s) suivi(s), %d écarté(s) : %s", len(l.choices.Stacks), followed, len(l.skipped), verdict))
	if problems > 0 {
		return 1, nil
	}
	return 0, nil
}

// checkRepos vérifie que chaque dépôt écrit dans `depot` existe (`validate --online`). Dépôt absent (404) : erreur.
// Réseau coupé, limite de débit, accès refusé : avertissement (on ne conclut rien). Le jeton n'est jamais affiché.
func checkRepos(env *Env, l *loaded, log func(string)) int {
	users := map[string][]string{}
	for _, s := range l.cfg.Services {
		for _, r := range s.Advisories {
			if !slices.Contains(users[r], s.Name) {
				users[r] = append(users[r], s.Name)
			}
		}
	}
	repos := make([]string, 0, len(users))
	for r := range users {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	if len(repos) == 0 {
		log("aucun dépôt écrit dans « depot » : les dépôts détectés sont vérifiés à chaque passage")
	}
	token := ""
	if p := l.cfg.Settings.GithubTokenFile; p != "" {
		if b, err := os.ReadFile(p); err == nil {
			token = textutil.Strip(string(b))
		}
	}
	problems := 0
	for _, r := range repos {
		who := strings.Join(users[r], ", ")
		code, _, _ := env.GHGet(fmt.Sprintf("%s/repos/%s", l.cfg.Settings.GithubAPI, r), token, "")
		switch {
		case code >= 200 && code < 300:
			log(fmt.Sprintf("dépôt %s : trouvé (%s)", r, who))
		case code == 404:
			log(fmt.Sprintf("ERREUR : dépôt GitHub introuvable : %s (depot de %s) ; faute de frappe, dépôt renommé ou privé sans jeton", r, who))
			problems++
		case code == 0:
			log(fmt.Sprintf("AVERTISSEMENT : dépôt %s non vérifié (GitHub injoignable)", r))
		default:
			log(fmt.Sprintf("AVERTISSEMENT : dépôt %s non vérifié (réponse HTTP %d : limite de débit ou accès refusé ?)", r, code))
		}
	}
	return problems
}
