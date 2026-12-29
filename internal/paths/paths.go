// Package paths trouve les fichiers de l'outil sans qu'on les lui donne : dossiers fournis par systemd
// (ConfigurationDirectory, StateDirectory → $CONFIGURATION_DIRECTORY, $STATE_DIRECTORY), sinon les emplacements standard
// équivalents (lancement à la main).
package paths

import (
	"path/filepath"
	"strings"
)

// Emplacements standard (sans systemd).
const (
	DefaultConfigDir = "/etc/dockbump"
	DefaultStateDir  = "/var/lib/dockbump"
)

// Paths : fichiers de l'outil.
type Paths struct {
	ConfigDir, StateDir string

	Config       string // config.toml : les choix
	State        string // state.json
	Lock         string // verrou d'un passage : dans le dossier d'état, que rien ne supprime entre deux passages
	Webhook      string // URL du webhook (600, jamais affichée)
	OldWebhook   string // URL du webhook telle que la version 0.1 la rangeait (reprise par init)
	WebhookFmt   string // format détecté par set-webhook (discord, ntfy, json)
	GithubToken  string // jeton GitHub facultatif (600) : relève la limite de débit
	DockerConfig string // identifiants de registre de l'outil (DOCKER_CONFIG de l'unité)
}

// first : systemd peut donner plusieurs dossiers séparés par « : » ; le premier est celui de l'outil.
func first(v string) string {
	v, _, _ = strings.Cut(v, ":")
	if !filepath.IsAbs(v) {
		return ""
	}
	return filepath.Clean(v)
}

// Detect : configFlag (option --config, développement) remplace le fichier de configuration seulement.
func Detect(getenv func(string) string, configFlag string) Paths {
	p := Paths{ConfigDir: first(getenv("CONFIGURATION_DIRECTORY")), StateDir: first(getenv("STATE_DIRECTORY"))}
	if p.ConfigDir == "" {
		p.ConfigDir = DefaultConfigDir
	}
	if p.StateDir == "" {
		p.StateDir = DefaultStateDir
	}
	p.Config = filepath.Join(p.ConfigDir, "config.toml")
	if configFlag != "" {
		p.Config = configFlag
	}
	p.State = filepath.Join(p.StateDir, "state.json")
	p.Lock = filepath.Join(p.StateDir, "lock")
	p.Webhook = filepath.Join(p.ConfigDir, "webhook")
	p.OldWebhook = filepath.Join(p.ConfigDir, "discord_webhook")
	p.WebhookFmt = filepath.Join(p.ConfigDir, "webhook.format")
	p.GithubToken = filepath.Join(p.ConfigDir, "github_token")
	p.DockerConfig = first(getenv("DOCKER_CONFIG"))
	if p.DockerConfig == "" {
		p.DockerConfig = filepath.Join(p.StateDir, "docker")
	}
	return p
}

// LoginCmd : la commande qui connecte dockbump à un registre. Un dossier d'identifiants choisi par l'utilisateur y est écrit : sudo ne
// garde pas DOCKER_CONFIG.
func LoginCmd(dockerConfig, host string) string {
	if dockerConfig == "" || dockerConfig == filepath.Join(DefaultStateDir, "docker") {
		return "sudo dockbump login " + host
	}
	return "sudo env DOCKER_CONFIG=" + dockerConfig + " dockbump login " + host
}
