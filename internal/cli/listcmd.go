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
func listCmd(env *Env, g globals, run dockerx.Runner, asJSON, all, details bool, log func(string)) (int, error) {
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
	renderList(newPalette(env), out, details, all, log)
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
		row.Reason = "choisi dans les réglages"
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
	pal := newPalette(env)
	problems := 0
	errorf := func(msg string) {
		log(pal.failure(msg))
		problems++
	}
	if r := run.Run([]string{"docker", "compose", "version", "--short"}, false, 30*time.Second); r.RC != 0 {
		errorf("Docker Compose ne répond pas : " + shortErr(r))
	}
	if l.cfg.Settings.RegistryTool == "buildx" {
		if r := run.Run([]string{"docker", "buildx", "version"}, false, 30*time.Second); r.RC != 0 {
			errorf("Docker Buildx n'est pas installé : les nouvelles versions ne peuvent pas être recherchées.\nPour l'installer :\n  sudo apt install docker-buildx-plugin")
		}
	}
	followed := 0
	for _, s := range l.cfg.Services {
		if s.Problem != "" {
			errorf(s.Name + " : " + s.Problem)
			continue
		}
		followed++
		if s.TraefikConfig == "" {
			continue
		}
		if _, err := traefik.ReadPlugins(s.TraefikConfig); err != nil {
			errorf(fmt.Sprintf("%s : le fichier de configuration de Traefik est illisible.\n%s : %v", s.Name, s.TraefikConfig, err))
		}
		if s.PluginsMode == "auto" {
			if why := updater.TraefikAPIProblem(run, s); why != "" {
				errorf(fmt.Sprintf("%s : les plugins ne peuvent pas être installés automatiquement, car l'API de Traefik ne répond pas dans son conteneur (%s).\n"+
					"Pour l'activer sur 127.0.0.1:8080, voir docs/DEPLOIEMENT.md, « Plugins Traefik ».", s.Name, why))
			}
		}
	}
	if old := outdatedUnits(env, l.paths.Config); len(old) > 0 {
		log(pal.caution("Les services systemd de dockbump datent d'une version précédente.\nPour les mettre à jour :\n  sudo dockbump migrate"))
	}
	if fi, err := os.Stat(l.paths.Webhook); err != nil || !fi.Mode().IsRegular() {
		log(pal.caution("Les notifications ne sont pas configurées : aucun message ne sera envoyé.\nPour les configurer :\n  sudo dockbump set-webhook"))
	} else if fi.Mode().Perm()&0o077 != 0 {
		log(pal.caution("L'adresse de notification est lisible par d'autres comptes de ce serveur.\nPour la protéger :\n  sudo chmod 600 " + l.paths.Webhook))
	}
	if online {
		problems += checkRepos(env, pal, l, log)
	}
	if n := len(l.skipped); n > 0 {
		log(pal.message(pal.dim("·"), fmt.Sprintf("%d %s. Pour savoir pourquoi :\n  sudo dockbump list --details", n, plural(n, "service n'est pas suivi", "services ne sont pas suivis"))))
	}
	if problems > 0 {
		log(pal.failure(fmt.Sprintf("%d %s à corriger.", problems, plural(problems, "problème", "problèmes"))))
		return 1, nil
	}
	apps := len(l.choices.Stacks)
	log(pal.success(fmt.Sprintf("Réglages valides : %d %s, %d %s.", apps, plural(apps, "application suivie", "applications suivies"), followed, plural(followed, "service", "services"))))
	return 0, nil
}

// checkRepos vérifie que chaque dépôt écrit dans `depot` existe (`validate --online`). Dépôt absent (404) : erreur.
// Réseau coupé, limite de débit, accès refusé : avertissement (on ne conclut rien). Le jeton n'est jamais affiché.
func checkRepos(env *Env, pal palette, l *loaded, log func(string)) int {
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
		log(pal.message(pal.dim("·"), "Aucun dépôt GitHub n'est indiqué dans les réglages : les dépôts trouvés sont contrôlés à chaque vérification."))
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
			log(pal.success(fmt.Sprintf("Dépôt GitHub %s trouvé (%s)", r, who)))
		case code == 404:
			log(pal.failure(fmt.Sprintf("Dépôt GitHub %s introuvable (%s).\nVérifiez son nom. Un dépôt privé demande un jeton GitHub.", r, who)))
			problems++
		case code == 0:
			log(pal.caution(fmt.Sprintf("Dépôt GitHub %s non vérifié : GitHub ne répond pas.", r)))
		default:
			log(pal.caution(fmt.Sprintf("Dépôt GitHub %s non vérifié : GitHub a répondu HTTP %d. La limite de requêtes est peut-être atteinte.", r, code)))
		}
	}
	return problems
}
