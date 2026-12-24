// Package config : le fichier de choix (choices.go : piles suivies et leurs réglages, lu et validé) et les structures
// que le cœur reçoit (Settings, Service, Config), construites à chaque passage par le paquet plan à partir des choix
// et de ce qui est détecté.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"syscall"

	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/tomlmini"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// Valeurs autorisées (les tuples sont repris dans les messages d'erreur, comme en Python).
var (
	Modes         = []string{"auto", "notify", "manual"}
	RegistryTools = []string{"buildx", "regctl"}
	NotifyFormats = []string{"discord", "ntfy", "json"}
	Policies      = []string{"fast", "alert"}
)

var (
	repoRE     = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	smokeURLRE = regexp.MustCompile(`^https?://`)
)

// Error est une erreur de configuration (code de sortie 2).
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func errf(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }

// Settings : réglages généraux ([settings]).
type Settings struct {
	StateFile        string
	LockFile         string
	RegistryTool     string
	NotifyURLFile    string
	NotifyFormat     string
	DefaultCooldown  int64
	SettleSeconds    int
	VerifySeconds    int // intervalle entre deux essais de la vérification après mise à jour
	HealthTimeout    int
	Window           string
	GithubAPI        string
	GithubTokenFile  string
	AdvisoryPoll     int64
	AdvisoryLookback int64
	VersionLabel     string
	Cleanup          bool
}

// Service : un service suivi, construit à chaque passage par internal/plan (choix + faits détectés).
type Service struct {
	Name               string
	ComposeDir         string
	Service            string
	ComposeFiles       []string
	Mode               string
	Cooldown           int64
	Group              string
	HealthTimeout      int
	Window             textutil.Window
	SmokeURL           string
	SmokeExpect        []int
	Advisories         []string
	MinSeverity        string
	SecurityCooldown   int64
	SecurityPolicy     string
	Cleanup            bool
	ReleaseNotes       bool
	ReleaseNotesRepos  []string
	ReleaseNotesIgnore []string
	// IgnoreRE : les expressions de ReleaseNotesIgnore, compilées (insensibles à la casse).
	IgnoreRE []*regexp.Regexp
	// TraefikConfig : fichier de configuration statique de Traefik (YAML ou TOML) dont on lit les plugins.
	TraefikConfig string
	// TraefikPlugins : plugins déclarés dans les arguments du conteneur Traefik (`--experimental.plugins.*`).
	TraefikPlugins []traefik.Plugin
	// PluginsMode : mode des plugins Traefik (réglage « plugins », à défaut DefaultPluginsMode du mode du service).
	PluginsMode string
	// Database : base de données ; la plupart n'ont pas de releases sur GitHub, et ce n'est pas à corriger.
	Database bool

	// Champs détectés (nouveau format) : pile, projet Compose, fichiers d'environnement.
	Stack    string
	Project  string
	EnvFiles []string
	// Problem : détection impossible pour ce service ; le passage le signale comme une erreur (une fois).
	Problem string
}

// Unit est l'unité de mise à jour : le groupe, ou à défaut le nom du service.
func (s *Service) Unit() string {
	if s.Group != "" {
		return s.Group
	}
	return s.Name
}

// Config est une configuration validée.
type Config struct {
	Settings Settings
	Services []*Service
}

// DefaultSettings : valeurs par défaut de [settings].
func DefaultSettings() Settings {
	return Settings{
		StateFile: "/var/lib/dockbump/state.json", LockFile: "/var/lib/dockbump/lock", RegistryTool: "buildx",
		NotifyFormat: "discord", DefaultCooldown: 3 * 86400, SettleSeconds: 15, VerifySeconds: 5, HealthTimeout: 180,
		GithubAPI: "https://api.github.com", AdvisoryPoll: 3600, AdvisoryLookback: 30 * 86400,
		VersionLabel: "org.opencontainers.image.version", Cleanup: true,
	}
}

func pyList(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = textutil.Repr(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func isInt(v tomlmini.Value) bool { return v.Kind == tomlmini.Int }

func isBool(v tomlmini.Value) bool { return v.Kind == tomlmini.Bool }

// strList lit une liste de chaînes ; ok est faux si la valeur n'est pas une liste ou contient autre chose.
func strList(v tomlmini.Value) ([]string, bool) {
	if v.Kind != tomlmini.Array {
		return nil, false
	}
	out := make([]string, 0, len(v.Items))
	for _, it := range v.Items {
		if it.Kind != tomlmini.String {
			return nil, false
		}
		out = append(out, it.Str)
	}
	return out, true
}

func repoList(v tomlmini.Value) ([]string, bool) {
	l, ok := strList(v)
	if !ok {
		return nil, false
	}
	for _, r := range l {
		if !repoRE.MatchString(r) {
			return nil, false
		}
	}
	return l, true
}

func duration(v tomlmini.Value) (int64, error) {
	n, err := textutil.ParseDurationRepr(v.PyStr(), v.Repr())
	if err != nil {
		return 0, &Error{Msg: err.Error()}
	}
	return n, nil
}

func window(v tomlmini.Value) (textutil.Window, error) {
	w, err := textutil.ParseWindowRepr(v.PyStr(), v.Repr())
	if err != nil {
		return w, &Error{Msg: err.Error()}
	}
	return w, nil
}

// CompileIgnore compile une expression de notes_ignorer (insensible à la casse).
func CompileIgnore(pat string) (*regexp.Regexp, error) { return compileIgnore(pat) }

// compileIgnore compile une expression de release_notes_ignore (insensible à la casse). Go utilise RE2 : ni
// lookahead ni référence arrière (écart documenté avec le module re de Python).
func compileIgnore(pat string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("(?i)" + pat)
	if err == nil {
		return re, nil
	}
	var se *syntax.Error
	if errors.As(err, &se) {
		return nil, fmt.Errorf("%s ; syntaxe RE2 : ni lookahead ni référence arrière", se.Code)
	}
	return nil, err
}

// CheckTrusted : quand l'outil tourne en root (euid 0), la configuration (qui désigne les piles compose pilotées en
// root) doit appartenir à root et ne pas être modifiable par un autre compte.
func CheckTrusted(path string, euid int, ownerUID uint32, perm fs.FileMode) error {
	if euid != 0 {
		return nil
	}
	if ownerUID != 0 || perm&0o022 != 0 {
		return errf("%s doit appartenir à root et ne pas être modifiable par le groupe ou les autres (chown root:root, chmod 644 ou 600)", path)
	}
	return nil
}

// OldFile : le fichier de configuration de la version 0.1, à côté du nouveau (il n'est plus lu ; init en reprend les choix).
func OldFile(path string) string { return filepath.Join(filepath.Dir(path), "updates.toml") }

// Absent : l'erreur d'un fichier de configuration absent, avec la commande qui le crée.
func Absent(path string) error {
	if _, err := os.Stat(OldFile(path)); err == nil {
		return errf("%s, le fichier de la version 0.1, n'est plus lu : lancez « sudo dockbump init », qui reprend vos choix dans %s", OldFile(path), path)
	}
	return errf("fichier de configuration absent : %s ; lancez « sudo dockbump init », qui le crée", path)
}

// CheckTrustedFile applique CheckTrusted au fichier réel.
func CheckTrustedFile(path string) error {
	euid := os.Geteuid()
	if euid != 0 {
		return nil
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return Absent(path)
	}
	if err != nil {
		return errf("configuration illisible : %v", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errf("%s : propriétaire illisible", path)
	}
	return CheckTrusted(path, euid, st.Uid, info.Mode().Perm())
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// DefaultPluginsMode : mode des plugins Traefik quand « plugins » n'est pas écrit. Jamais « auto » : l'installation
// automatique modifie la configuration statique de Traefik et le redémarre, elle doit être demandée. Un
// service en « manual » garde ses plugins en « manual » ; sinon « notify ».
func DefaultPluginsMode(mode string) string {
	if mode == "manual" {
		return "manual"
	}
	return "notify"
}
