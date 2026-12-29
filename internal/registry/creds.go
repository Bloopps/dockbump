package registry

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// DockerConfigCreds lit les identifiants enregistrés par `docker login` dans config.json (section `auths`) du dossier
// de configuration Docker de l'outil (`DOCKER_CONFIG`, sinon <dossier d'état>/docker : voir paths). Le fichier n'est lu qu'au premier besoin.
// Un « credential helper » (credsStore, credHelpers) n'est pas appelé : ces registres sont lus en anonyme.
// Les identifiants ne sortent jamais de ce paquet, sauf vers le registre concerné.
func DockerConfigCreds(dir string) func(host string) (string, string) {
	var once sync.Once
	auths := map[string][2]string{}
	return func(host string) (string, string) {
		once.Do(func() { auths = readAuths(dir) })
		for _, k := range hostKeys(host) {
			if a, ok := auths[k]; ok {
				return a[0], a[1]
			}
		}
		return "", ""
	}
}

func hostKeys(host string) []string {
	if host == "docker.io" {
		return []string{"index.docker.io", "docker.io", "registry-1.docker.io"}
	}
	return []string{host}
}

func readAuths(dir string) map[string][2]string {
	out := map[string][2]string{}
	if dir == "" {
		return out
	}
	f, err := os.Open(filepath.Join(dir, "config.json"))
	if err != nil {
		return out
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return out
	}
	var cfg struct {
		Auths map[string]struct {
			Auth     string `json:"auth"`
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"auths"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return out
	}
	for key, a := range cfg.Auths {
		user, pass := a.Username, a.Password
		if a.Auth != "" {
			dec, err := base64.StdEncoding.DecodeString(a.Auth)
			if err != nil {
				continue
			}
			u, p, ok := strings.Cut(string(dec), ":")
			if !ok {
				continue
			}
			user, pass = u, p
		}
		if user == "" && pass == "" {
			continue
		}
		out[normalizeHost(key)] = [2]string{user, pass}
	}
	return out
}

// normalizeHost : « https://index.docker.io/v1/ » → « index.docker.io ».
func normalizeHost(key string) string {
	key = strings.TrimSpace(key)
	if i := strings.Index(key, "://"); i >= 0 {
		key = key[i+3:]
	}
	if i := strings.Index(key, "/"); i >= 0 {
		key = key[:i]
	}
	return strings.ToLower(key)
}

// HostOf : un nom de registre donné par l'utilisateur (« ghcr.io », « https://ghcr.io/ »), sous la forme de Ref.Host.
func HostOf(name string) (string, bool) {
	h := normalizeHost(name)
	switch h {
	case "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com", "hub.docker.com":
		h = "docker.io"
	}
	return h, hostRE.MatchString(h) && (strings.ContainsAny(h, ".:") || h == "localhost")
}

// ErrHelper : les identifiants de ce registre sont confiés à un programme externe, que dockbump n'appelle pas.
var ErrHelper = errors.New("un gestionnaire d'identifiants (credsStore, credHelpers) y est réglé")

// WithLogin renvoie le config.json raw de Docker avec la connexion à host ajoutée ou remplacée, comme l'écrit `docker login`. Le
// reste du fichier est gardé tel quel. Une erreur ne cite jamais le contenu.
func WithLogin(raw []byte, host, user, pass string) ([]byte, error) {
	cfg := map[string]json.RawMessage{}
	var helpers struct {
		Store string            `json:"credsStore"`
		Hosts map[string]string `json:"credHelpers"`
	}
	auths := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if json.Unmarshal(raw, &cfg) != nil || cfg == nil || json.Unmarshal(raw, &helpers) != nil {
			return nil, errors.New("contenu illisible")
		}
		if a := cfg["auths"]; a != nil {
			if json.Unmarshal(a, &auths) != nil {
				return nil, errors.New("contenu illisible")
			}
			if auths == nil { // « null »
				auths = map[string]json.RawMessage{}
			}
		}
	}
	same := func(key string) bool { return slices.Contains(hostKeys(host), normalizeHost(key)) }
	for h := range helpers.Hosts {
		if same(h) {
			return nil, ErrHelper
		}
	}
	if helpers.Store != "" {
		return nil, ErrHelper
	}
	for k := range auths {
		if same(k) { // une autre écriture du même registre garderait l'ancienne connexion
			delete(auths, k)
		}
	}
	key := host
	if host == "docker.io" {
		key = "https://index.docker.io/v1/"
	}
	var err error
	if auths[key], err = json.Marshal(map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))}); err != nil {
		return nil, err
	}
	if cfg["auths"], err = json.Marshal(auths); err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(cfg, "", "\t")
	return append(out, '\n'), err
}
