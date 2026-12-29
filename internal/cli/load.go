package cli

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/plan"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/updater"
)

// loaded : tout ce qu'un passage ou une commande de lecture a besoin de savoir, détecté à chaque lancement.
type loaded struct {
	paths    paths.Paths
	choices  *config.Choices
	detected []*stacks.Stack // piles détectées (toutes si demandé, sinon celles du fichier)
	plan     plan.Result
	cfg      *config.Config
	stacks   map[string]*state.Stack // pour le cœur : services suivis et emplacement de chaque pile
	skipped  []updater.Skipped
}

// toolPaths : fichiers de l'outil (systemd, sinon emplacements standard ; --config remplace le fichier de choix).
func toolPaths(env *Env, g globals) paths.Paths { return paths.Detect(env.Getenv, g.config) }

// settings : réglages internes (plus rien n'est écrit dans le fichier : chemins trouvés, outil et format détectés).
func settings(env *Env, p paths.Paths, run dockerx.Runner) config.Settings {
	s := config.DefaultSettings()
	s.StateFile, s.LockFile, s.NotifyURLFile = p.State, p.Lock, p.Webhook
	s.SettleSeconds = 20
	s.NotifyFormat = webhookFormat(p)
	if _, err := os.Stat(p.GithubToken); err == nil {
		s.GithubTokenFile = p.GithubToken
	}
	s.RegistryTool = env.RegistryTool(run)
	// réservés aux tests : API GitHub locale (127.0.0.1 seulement), pause après démarrage et intervalle de vérification
	// raccourcis (jamais allongés)
	if v := testEndpoint(env.Getenv("DOCKBUMP_GITHUB_API")); v != "" {
		s.GithubAPI = v
	}
	if n, err := strconv.Atoi(env.Getenv("DOCKBUMP_SETTLE_SECONDS")); err == nil && n >= 0 && n < s.SettleSeconds {
		s.SettleSeconds = n
	}
	if n, err := strconv.Atoi(env.Getenv("DOCKBUMP_VERIFY_SECONDS")); err == nil && n >= 0 && n < s.VerifySeconds {
		s.VerifySeconds = n
	}
	return s
}

// webhookFormat : le format noté par set-webhook ; discord par défaut.
func webhookFormat(p paths.Paths) string {
	if b, err := os.ReadFile(p.WebhookFmt); err == nil {
		if f := strings.TrimSpace(string(b)); f == notify.FormatNtfy || f == notify.FormatJSON {
			return f
		}
	}
	return notify.FormatDiscord
}

// registryTool : `docker buildx` s'il répond, sinon `regctl` s'il est installé, sinon buildx (l'erreur sera dite).
func registryTool(run dockerx.Runner) string {
	if r := run.Run([]string{"docker", "buildx", "version"}, false, 30*time.Second); r.RC == 0 {
		return "buildx"
	}
	if _, err := exec.LookPath("regctl"); err == nil {
		return "regctl"
	}
	return "buildx"
}

// load lit les choix, détecte les piles (celles du fichier ; toutes si all) et construit les services suivis.
func load(env *Env, g globals, run dockerx.Runner, all bool) (*loaded, error) {
	p := toolPaths(env, g)
	if !g.allowUntrusted {
		if err := env.CheckTrusted(p.Config); err != nil {
			return nil, err
		}
	}
	ch, err := env.LoadChoices(p.Config)
	if err != nil {
		return nil, err
	}
	var only map[string]bool
	if !all {
		only = map[string]bool{}
		for _, s := range ch.Stacks {
			only[s.Name] = true
		}
	}
	det := []*stacks.Stack{}
	if all || len(only) > 0 {
		if det, err = env.Detect(run, only); err != nil {
			return nil, err
		}
	}
	l := &loaded{paths: p, choices: ch, detected: det}
	l.plan = plan.Build(ch, det, func(id string) stacks.TraefikInfo { return env.Traefik(run, id) })
	st, _ := state.Load(p.State) // illisible : dit par la commande qui l'ouvre vraiment
	l.cfg = &config.Config{Settings: settings(env, p, run), Services: l.plan.Services}
	l.cfg.Settings.AdvisoryPoll = ch.Github
	for _, pr := range l.plan.Problems {
		reason := pr.Reason
		stack, _, _ := strings.Cut(pr.Name, "/")
		if st != nil && !strings.Contains(pr.Name, "/") {
			if rec := st.Stacks[stack]; rec != nil && rec.WorkDir != "" {
				hint := stacks.Location{WorkDir: rec.WorkDir, Files: rec.Files, EnvFiles: rec.EnvFiles}
				reason += fmt.Sprintf(". Son dernier dossier connu : %s. Pour la relancer : %s up -d", rec.WorkDir,
					strings.Join(hint.ComposeArgs(stack), " "))
			}
		}
		l.cfg.Services = append(l.cfg.Services, &config.Service{Name: pr.Name, Service: pr.Name, Stack: stack, Mode: "notify", Problem: reason})
	}
	l.stacks = map[string]*state.Stack{}
	for _, sc := range ch.Stacks {
		seen := l.plan.Stacks[sc.Name]
		l.stacks[sc.Name] = &state.Stack{Services: seen.Services, WorkDir: seen.Location.WorkDir, Files: seen.Location.Files,
			EnvFiles: seen.Location.EnvFiles}
	}
	for _, sk := range l.plan.Skipped {
		l.skipped = append(l.skipped, updater.Skipped{Name: sk.Name, Reason: sk.Reason})
	}
	return l, nil
}
