package registry

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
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
