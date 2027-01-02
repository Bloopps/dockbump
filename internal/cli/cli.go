// Package cli : sous-commandes, verrou, contrôle de la configuration et codes de sortie.
//
// Codes de sortie : 0 réussi, 1 échec (mise à jour, erreur d'exécution), 2 erreur de configuration ou de ligne de commande.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/github"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/page"
	"github.com/Bloopps/dockbump/internal/pagesrv"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/selfupdate"
	"github.com/Bloopps/dockbump/internal/smoke"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/updater"
)

// Engine est ce que la ligne de commande demande au cœur (l'Updater, ou un double dans les tests).
type Engine interface {
	Cycle(apply bool, names []string, notify bool) (int, error)
	NowCmd(names []string, yes bool) (int, error)
	// RevertCmd remet la version d'avant la dernière mise à jour ; ask pose la question de confirmation (nil : --yes).
	RevertCmd(names []string, ask func(question string) bool) (int, error)
	// RevertPluginCmd remet la version d'avant la dernière installation automatique d'un plugin Traefik.
	RevertPluginCmd(service, plugin string, ask func(question string) bool) (int, error)
	Hold(names []string, on bool) (int, error)
	// IgnoreIssue écarte (on) ou remet une issue d'un dépôt de plugin Traefik (« propriétaire/dépôt#N »).
	IgnoreIssue(ref string, on bool) (int, error)
	// View : ce que le dernier passage (Cycle) a trouvé, pour l'affichage ; nil s'il n'y en a pas.
	View() *updater.View
}

// Env regroupe ce qui touche au monde extérieur : les tests le remplacent.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Version est la version affichée par `version`.
	Version string
	// LoadChoices lit le fichier de choix (défaut : config.LoadChoices).
	LoadChoices func(path string) (*config.Choices, error)
	// CheckTrusted vérifie le fichier de configuration (défaut : config.CheckTrustedFile).
	CheckTrusted func(path string) error
	// IsTerminal dit si l'entrée standard est un terminal (défaut : ioctl TCGETS).
	IsTerminal func(io.Reader) bool
	// PickStacks fait choisir les piles dans une liste à cocher (défaut : au terminal si l'entrée et la sortie en sont
	// un ; nil hors terminal : choix par numéros). Renvoie errQuit si l'utilisateur quitte, errBack s'il revient en arrière, errAside s'il
	// demande à régler le délai de la ligne.
	PickStacks func(p palette, l *pickList) error
	// Choose pose une question à réponse unique (défaut : au terminal, comme PickStacks ; nil : par numéro).
	Choose func(p palette, c *choice) error
	// AskSecret fait saisir un texte sans jamais le montrer (défaut : au terminal, comme PickStacks ; nil : ReadHidden).
	AskSecret func(p palette, in *secretInput) error
	// EditMenu fait vivre le menu de `edit` jusqu'à l'enregistrement (nil) ou l'abandon (errQuit). Défaut : au terminal,
	// comme PickStacks ; nil hors terminal : edit ouvre le fichier dans l'éditeur.
	EditMenu func(p palette, m *menu) error
	// DropTypeAhead oublie ce qui a été tapé au terminal avant une question ; vrai s'il l'a fait (défaut : tcflush si
	// l'entrée standard est un terminal, rien sinon).
	DropTypeAhead func() bool
	// ReadHidden lit une ligne sans l'afficher (défaut : terminal sans écho).
	ReadHidden func(prompt string) (string, error)
	// NewRunner construit l'exécuteur de commandes (défaut : dockerx.Exec).
	NewRunner func(dry bool, log func(string)) dockerx.Runner
	// Detect relève les piles Compose (défaut : stacks.Detect) ; Traefik lit un conteneur Traefik (défaut : stacks.Traefik).
	Detect  func(run dockerx.Runner, only map[string]bool) ([]*stacks.Stack, error)
	Traefik func(run dockerx.Runner, containerID string) stacks.TraefikInfo
	// RegistryTool choisit l'outil de lecture des manifestes distants (défaut : buildx s'il répond, sinon regctl).
	RegistryTool func(run dockerx.Runner) string
	// Registry dit quelles images un registre donne avec ces identifiants (défaut : registry.New) ; HomeDir : le dossier d'un compte du
	// serveur, où chercher une connexion déjà faite par `docker login` ("" : compte inconnu).
	Registry func(creds func(host string) (user, pass string)) imageFinder
	HomeDir  func(account string) string
	// Probe : code HTTP d'une adresse (détection du format du webhook ; défaut : smoke.Default).
	Probe func(url string) int
	// Euid, UnitDir, Binary, Getenv, Dial : ce que les contrôles d'installation lisent (remplacés dans les tests).
	Euid    func() int
	UnitDir string
	// CacheDir : là où systemd range le certificat de la page (défaut : /var/cache).
	CacheDir string
	// Binary est l'exécutable en cours ; InstallBin l'endroit où `init` le pose (celui que lance l'unité systemd).
	Binary     string
	InstallBin string
	Getenv     func(string) string
	Dial       func(addr string) error
	// PageIP : l'adresse où la page de suivi écoute (défaut : pagesrv.HostIP). Pause : attente entre deux essais (défaut : time.Sleep).
	PageIP func() (net.IP, error)
	Pause  func(time.Duration)
	// Edit ouvre un fichier dans l'éditeur de l'utilisateur pour `edit` (défaut : $VISUAL, $EDITOR, nano).
	Edit func(path string) error
	// GHGet lit l'API GitHub pour `validate --online` (défaut : github.Get).
	GHGet github.GetFunc
	// Now donne l'heure (nom des sauvegardes) ; défaut : time.Now.
	Now func() time.Time
	// UpdateDeps donne ce que `update` utilise (défaut : releases GitHub réelles, binaire en cours).
	UpdateDeps func() selfupdate.Deps
	// PageContext arrête `page` à son annulation (défaut : SIGINT ou SIGTERM).
	PageContext context.Context
	// Tag est l'étiquette de release compilée dans le binaire (« v1.2.3 », ou « dev »).
	Tag string
	// NewEngine construit le cœur (défaut : updater.New, avec le client de registre).
	NewEngine func(d updater.Deps) Engine
	in        *bufio.Reader
	inSrc     io.Reader
	shown     int // lignes écrites au terminal : de quoi effacer la dernière réponse quand on revient à sa question
}

// reader renvoie le lecteur partagé de l'entrée standard : plusieurs invites se suivent sur le même tube sans rien perdre.
func (e *Env) reader() *bufio.Reader {
	if e.in == nil || e.inSrc != e.Stdin {
		e.in, e.inSrc = bufio.NewReader(e.Stdin), e.Stdin
	}
	return e.in
}

// DefaultEnv est l'environnement réel.
func DefaultEnv(version string) *Env {
	e := &Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Version: version}
	e.fill()
	return e
}

func (e *Env) fill() {
	if e.Stdin == nil {
		e.Stdin = strings.NewReader("")
	}
	if e.Stdout == nil {
		e.Stdout = io.Discard
	}
	if e.Stderr == nil {
		e.Stderr = io.Discard
	}
	if e.LoadChoices == nil {
		e.LoadChoices = config.LoadChoices
	}
	if e.CheckTrusted == nil {
		e.CheckTrusted = config.CheckTrustedFile
	}
	if e.IsTerminal == nil {
		e.IsTerminal = isTerminal
	}
	if e.PickStacks == nil {
		in, okIn := e.Stdin.(*os.File)
		out, okOut := e.Stdout.(*os.File)
		if okIn && okOut && e.IsTerminal(in) && e.IsTerminal(out) {
			screen := func(lines func(width int) []string, key func(string) int) error {
				flushInput(in)
				_, _ = e.reader().Discard(e.reader().Buffered())
				left := 0
				err := runScreen(in, out, func(w int) []string { ls := lines(w); left = len(ls); return ls }, key)
				if err == nil {
					e.shown += left
				}
				return err
			}
			e.PickStacks = func(p palette, l *pickList) error {
				return screen(func(w int) []string { l.height = termHeight(in); return l.lines(p, w) }, func(k string) int {
					r := l.key(k)
					if r == keyDone {
						l.cur = -1 // plus de pointeur sur l'écran final
					}
					return r
				})
			}
			if e.Choose == nil {
				e.Choose = func(p palette, c *choice) error {
					c.spill(p, termWidth(out), termHeight(out), func(s string) { fmt.Fprintln(out, s); e.shown++ })
					return screen(func(w int) []string { return p.linked(c.lines(p, w)) }, c.key)
				}
			}
			if e.AskSecret == nil {
				e.AskSecret = func(p palette, s *secretInput) error {
					s.low = termHeight(out) > 0 && termHeight(out) < lowScreen
					return screen(func(w int) []string { return p.linked(s.lines(p, w)) }, s.key)
				}
			}
		}
	}
	if e.EditMenu == nil {
		in, okIn := e.Stdin.(*os.File)
		out, okOut := e.Stdout.(*os.File)
		if okIn && okOut && e.IsTerminal(in) && e.IsTerminal(out) {
			e.EditMenu = func(p palette, m *menu) error {
				flushInput(in)
				_, _ = e.reader().Discard(e.reader().Buffered())
				return runScreen(in, out, func(w int) []string { m.height = termHeight(in); return m.lines(p, w) }, m.key)
			}
		}
	}
	if e.DropTypeAhead == nil {
		e.DropTypeAhead = func() bool {
			f, ok := e.Stdin.(*os.File)
			return ok && e.IsTerminal(e.Stdin) && flushInput(f)
		}
	}
	if e.ReadHidden == nil {
		e.ReadHidden = func(prompt string) (string, error) {
			f, ok := e.Stdin.(*os.File)
			if !ok {
				return "", errors.New("pas de terminal")
			}
			return readHidden(f, e.Stderr, prompt)
		}
	}
	if e.NewRunner == nil {
		e.NewRunner = func(dry bool, log func(string)) dockerx.Runner {
			// les commandes docker lisent les identifiants de registre de l'outil, comme le client de registre
			return &dockerx.Exec{Dry: dry, Log: log, Env: []string{"DOCKER_CONFIG=" + paths.Detect(e.Getenv, "").DockerConfig}}
		}
	}
	if e.Detect == nil {
		e.Detect = stacks.Detect
	}
	if e.Traefik == nil {
		e.Traefik = func(run dockerx.Runner, id string) stacks.TraefikInfo { return stacks.Traefik(run, id, "") }
	}
	if e.RegistryTool == nil {
		e.RegistryTool = registryTool
	}
	if e.Probe == nil {
		e.Probe = smoke.Default
	}
	if e.Euid == nil {
		e.Euid = os.Geteuid
	}
	if e.UnitDir == "" {
		e.UnitDir = "/etc/systemd/system"
	}
	if e.CacheDir == "" {
		e.CacheDir = "/var/cache"
	}
	if e.InstallBin == "" {
		e.InstallBin = "/usr/local/sbin/dockbump"
	}
	if e.Binary == "" {
		e.Binary, _ = os.Executable()
	}
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.Dial == nil {
		e.Dial = func(addr string) error {
			c, err := net.DialTimeout("tcp", addr, 5*time.Second)
			if err == nil {
				c.Close()
			}
			return err
		}
	}
	if e.PageIP == nil {
		e.PageIP = pagesrv.HostIP
	}
	if e.Pause == nil {
		e.Pause = time.Sleep
	}
	if e.Edit == nil {
		e.Edit = e.runEditor
	}
	if e.GHGet == nil {
		e.GHGet = github.Get
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.UpdateDeps == nil {
		e.UpdateDeps = func() selfupdate.Deps {
			return selfupdate.Deps{Fetch: selfupdate.HTTPFetch, Check: e.runsAs, Repo: selfupdate.Repo, APIBase: "https://api.github.com",
				DownloadBase: "https://github.com", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Current: e.Tag, Target: e.Binary}
		}
	}
	client := func(creds func(string) (string, string), wait time.Duration) *registry.Client {
		return registry.New(registry.Options{BaseURL: testEndpoint(e.Getenv("DOCKBUMP_REGISTRY_URL")), HubAPI: testEndpoint(e.Getenv("DOCKBUMP_HUB_API")),
			Creds: creds, Timeout: wait})
	}
	if e.Registry == nil {
		e.Registry = func(creds func(string) (string, string)) imageFinder { return client(creds, registryWait) }
	}
	if e.HomeDir == nil {
		e.HomeDir = func(account string) string {
			if u, err := user.Lookup(account); err == nil {
				return u.HomeDir
			}
			return ""
		}
	}
	if e.NewEngine == nil {
		e.NewEngine = func(d updater.Deps) Engine {
			d.Registry = client(registry.DockerConfigCreds(paths.Detect(e.Getenv, "").DockerConfig), 0)
			return updater.New(d)
		}
	}
}

// testEndpoint : adresse de remplacement d'un service extérieur, réservée aux tests : acceptée seulement vers
// 127.0.0.1 ou localhost (une variable d'environnement ne peut pas envoyer les requêtes ailleurs). "" sinon.
func testEndpoint(v string) string {
	u, err := url.Parse(v)
	if v == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return ""
	}
	return strings.TrimRight(v, "/")
}

// rewind efface au terminal ce qui a été écrit depuis que shown valait mark.
func (e *Env) rewind(mark int) {
	if n := e.shown - mark; n > 0 {
		fmt.Fprintf(e.Stdout, "\x1b[%dA\r\x1b[J", n)
	}
	e.shown = mark
}

// Main exécute une commande et renvoie le code de sortie.
func Main(args []string, env *Env) int {
	env.fill()
	pal := newPalette(env)
	log := pal.aligned(func(msg string) {
		fmt.Fprintln(env.Stdout, pal.clickable(msg))
		env.shown += 1 + strings.Count(msg, "\n")
	})

	g, cmd, rest, err := parseGlobals(args)
	if err == nil && (cmd == "help" || g.help || wantsHelp(rest)) {
		var text string
		if text, err = helpText(newPalette(env), cmd, rest); err == nil {
			fmt.Fprint(env.Stdout, text)
			return 0
		}
	}
	if err == nil && (g.version || cmd == "version" && len(rest) == 0) {
		fmt.Fprintf(env.Stdout, "dockbump %s\n", env.Version)
		return 0
	}
	if err == nil && cmd == "" { // aucune commande : l'aide, mais ce n'est pas une réussite
		fmt.Fprint(env.Stderr, helpOverview(errPalette(env), false))
		return 2
	}
	misused := func(err error) int {
		msg := err.Error()
		if _, known := subcommands[cmd]; known {
			msg += "\nAide : dockbump help " + cmd
		} else {
			msg += "\nAide : dockbump help"
		}
		fmt.Fprintln(env.Stderr, errPalette(env).failure(msg))
		return 2
	}
	if _, known := subcommands[cmd]; err == nil && !known {
		err = unknownCommand(cmd)
	}
	var sub subArgs
	if err == nil {
		sub, err = parseSub(cmd, rest)
	}
	if err != nil {
		return misused(err)
	}

	if again := needsRoot(env, g, cmd, sub); again != "" {
		fmt.Fprintln(env.Stderr, errPalette(env).failure("Cette commande nécessite les droits d'administrateur. Relancez-la avec :\n  "+again))
		return 1
	}
	code, err := execute(g, cmd, sub, env, log)
	var (
		ue *usageError
		ce *config.Error
		se *state.Error
	)
	switch {
	case err == nil:
		return code
	case errors.As(err, &ue):
		return misused(ue)
	case errors.As(err, &ce):
		log(newPalette(env).failure(ce.Msg))
		brokenConfig(env, g, cmd, ce, log)
		return 2
	case errors.As(err, &se):
		log(newPalette(env).failure(se.Msg))
		return 1
	default:
		log(newPalette(env).failure(err.Error()))
		return 1
	}
}

func execute(g globals, cmd string, sub subArgs, env *Env, log func(string)) (int, error) {
	switch cmd {
	case "update": // ne lit pas la configuration : elle peut être absente ou cassée
		return updateCmd(env, g, sub, log)
	case "page": // ne lit que page/page.json : ni configuration, ni état, ni verrou
		return pageCmd(env, g, sub, log)
	case "init": // la configuration n'existe pas encore : init la crée
		return initCmd(env, g, sub, log)
	case "migrate":
		return migrateCmd(env, g, sub, log)
	case "uninstall": // ne lit pas la configuration : elle peut être absente ou cassée
		return uninstallCmd(env, g, sub, log)
	case "set-webhook":
		return setWebhook(env, g, log)
	case "login":
		return loginCmd(env, g, sub, log)
	case "edit":
		return editCmd(env, g, sub, log)
	case "add":
		return addCmd(env, g, sub, log)
	case "delete":
		return deleteCmd(env, g, sub, log)
	}
	runner := env.NewRunner(g.dryRun, log)
	switch cmd {
	case "validate":
		return validate(env, g, runner, sub.flags["--online"], log)
	case "list":
		return listCmd(env, g, runner, sub.flags["--json"], sub.flags["--all"], sub.flags["--details"], log)
	}
	l, err := load(env, g, runner, false)
	if err != nil {
		return 0, err
	}
	configOK(env, l.paths, cmd)
	unlock, err := lock(l.paths.Lock)
	if errors.Is(err, errBusy) && cmd == "check" { // demandé à la main, souvent juste après init : le résultat est attendu
		log("Une vérification est déjà en cours. La vôtre commencera juste après, en général dans la minute.")
		for i := 0; i < busyTries && errors.Is(err, errBusy); i++ {
			env.Pause(time.Second)
			unlock, err = lock(l.paths.Lock)
		}
		if err == nil { // ce passage a pu changer des conteneurs
			if l, err = load(env, g, runner, false); err != nil {
				unlock()
			}
		}
	}
	if err != nil {
		if errors.Is(err, errBusy) {
			log(busyText)
			return 0, nil
		}
		return 0, err
	}
	defer unlock()
	notifier := notify.New(l.cfg.Settings.NotifyURLFile, l.cfg.Settings.NotifyFormat, log, g.dryRun)
	if cmd == "notify-test" {
		if notifier.URL() == "" {
			log(newPalette(env).failure("Les notifications ne sont pas configurées.\nPour les configurer :\n  sudo dockbump set-webhook"))
			return 1, nil
		}
		return testResult(env, g, sendTest(notifier), log), nil
	}
	st, err := state.Load(l.cfg.Settings.StateFile)
	if err != nil {
		return 0, err
	}
	engineLog := newPalette(env).styled(log)
	if cmd == "check" || cmd == "run" {
		engineLog = func(string) {} // le passage se lit dans sa vue (renderView), pas dans le journal détaillé du cœur
	}
	passage, _ := schedule(env)
	engine := env.NewEngine(updater.Deps{Cfg: l.cfg, Run: runner, Notifier: notifier, State: st, Log: engineLog, NoSave: g.dryRun,
		Stacks: l.stacks, Skipped: l.skipped, PageDir: filepath.Join(l.paths.StateDir, page.Dir), DockerConfig: l.paths.DockerConfig, Passage: passage,
		Patient: scheduled(env, cmd), Tool: toolOf(env, l.choices)})
	cycle := func(apply bool, notify bool) (int, error) {
		code, err := engine.Cycle(apply, sub.names, notify)
		if v := engine.View(); v != nil {
			pal := newPalette(env)
			renderView(pal, v, cmd, env.Now(), l.paths.DockerConfig, pal.width, log)
		}
		return code, err
	}
	switch cmd {
	case "check":
		return cycle(false, sub.flags["--notify"])
	case "run":
		return cycle(true, false)
	case "now":
		return engine.NowCmd(sub.names, sub.flags["--yes"])
	case "revert":
		var ask func(string) bool
		if !sub.flags["--yes"] {
			ask = newPrompter(env).yes
		}
		if plugins := sub.values["--plugin"]; len(plugins) > 0 {
			if len(plugins) != 1 || len(sub.names) != 1 {
				return 0, usagef("L'option --plugin attend un seul service Traefik et un seul plugin\nExemple : sudo dockbump revert traefik/traefik --plugin geoblock")
			}
			return engine.RevertPluginCmd(sub.names[0], plugins[0], ask)
		}
		return engine.RevertCmd(sub.names, ask)
	case "ignore-issue", "unignore-issue":
		return engine.IgnoreIssue(sub.names[0], cmd == "ignore-issue")
	}
	return engine.Hold(sub.names, cmd == "hold")
}

// busyTries : check attend la fin d'un autre passage, dix minutes au plus.
const busyTries = 600

var errBusy = errors.New("verrou pris")

// lock prend le verrou exclusif (non bloquant) : un seul passage à la fois. Le verrou est relâché à la fin du processus.
func lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("Le dossier de dockbump n'est pas accessible.\n%w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return nil, fmt.Errorf("Le dossier de dockbump n'est pas accessible.\n%w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errBusy
	}
	return func() { f.Close() }, nil
}

// saveWebhook enregistre l'adresse que read donne, puis envoie un message de test. sent : il est parti. log reçoit ce qui est
// enregistré, fail pourquoi le message n'est pas parti.
func saveWebhook(env *Env, p paths.Paths, dry bool, read func() (string, error), log, fail func(string)) (format string, sent bool, err error) {
	format, err = notify.SetWebhook(p.Webhook, p.WebhookFmt, dry, read, env.Probe, log)
	if err != nil || dry {
		return format, false, err
	}
	return format, sendTest(notify.New(p.Webhook, format, fail, false)), nil
}

// sendTest envoie le message de test ; vrai s'il est parti.
func sendTest(n *notify.Notifier) bool {
	return n.Send("dockbump : test", "Si vous lisez ceci, les notifications fonctionnent.", "info")
}

// setWebhook enregistre l'URL de notification (saisie masquée au clavier, ou première ligne de l'entrée standard),
// détecte son format, puis envoie un message de test.
func setWebhook(env *Env, g globals, log func(string)) (int, error) {
	p := toolPaths(env, g)
	read := func() (string, error) {
		if env.IsTerminal(env.Stdin) {
			return env.ReadHidden(newPalette(env).edge() + "Adresse du webhook (saisie masquée) : ")
		}
		line, err := env.reader().ReadString('\n')
		if err != nil && err != io.EOF {
			return "", err
		}
		return line, nil
	}
	_, sent, err := saveWebhook(env, p, g.dryRun, read, log, log)
	if err != nil {
		return 0, err
	}
	if g.dryRun {
		return 0, nil
	}
	return testResult(env, g, sent, log), nil
}

// testResult dit si le message de test est parti ; la raison d'un échec est déjà affichée.
func testResult(env *Env, g globals, sent bool, log func(string)) int {
	pal := newPalette(env)
	switch {
	case g.dryRun:
		log("Simulation : aucun message n'a été envoyé.")
	case !sent:
		log(pal.failure("Le message de test n'a pas pu être envoyé. L'adresse reste enregistrée.\nPour réessayer :\n  sudo dockbump notify-test"))
		return 1
	default:
		log(pal.success("Message de test envoyé."))
	}
	return 0
}
