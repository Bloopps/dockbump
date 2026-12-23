package stacks

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/traefik"
)

// TraefikInfo : ce que l'outil retrouve d'un conteneur Traefik pour la veille des plugins.
type TraefikInfo struct {
	ConfigFile string           // chemin sur l'hôte de la configuration statique ("" : introuvable)
	Source     string           // d'où vient ce chemin (argument, emplacement par défaut)
	Problem    string           // pourquoi il est introuvable
	ArgPlugins []traefik.Plugin // plugins déclarés en arguments (`--experimental.plugins.NOM.modulename=…`)
}

// IsTraefik : l'image est celle de Traefik (dernier segment du nom, sans étiquette).
func IsTraefik(image string) bool {
	ref := image
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return strings.EqualFold(ref[strings.LastIndex(ref, "/")+1:], "traefik")
}

type mount struct {
	Type        string `json:"Type"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

// Arguments, dossier de travail et montages ; jamais l'environnement. Les arguments ne sont jamais journalisés (ils
// peuvent contenir des secrets) : seuls --configFile et les plugins en sont tirés.
const traefikFormat = `{"args":{{json .Args}},"wd":{{json .Config.WorkingDir}},"mounts":{{json .Mounts}}}`

// Emplacements par défaut de Traefik (sans les variables d'environnement, jamais lues) : /etc/traefik puis le dossier
// de travail ; extensions dans l'ordre de Traefik.
var traefikDirs = []string{"/etc/traefik"}
var traefikExts = []string{".toml", ".yaml", ".yml"}

// Traefik lit la configuration d'un conteneur Traefik. root préfixe les chemins de l'hôte (tests ; "" en réel).
func Traefik(run dockerx.Runner, containerID, root string) TraefikInfo {
	r := run.Run([]string{"docker", "inspect", "--format", traefikFormat, containerID}, false, dockerx.DefaultRunTimeout)
	if r.RC != 0 {
		return TraefikInfo{Problem: "docker inspect a échoué"}
	}
	var doc struct {
		Args   []string `json:"args"`
		WD     string   `json:"wd"`
		Mounts []mount  `json:"mounts"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(r.Out)), &doc) != nil {
		return TraefikInfo{Problem: "docker inspect : réponse illisible"}
	}
	wd := doc.WD
	if !path.IsAbs(wd) {
		wd = "/"
	}
	info := TraefikInfo{ArgPlugins: argPlugins(doc.Args)}
	if f, ok := configFileArg(doc.Args); ok {
		if !path.IsAbs(f) {
			f = path.Join(wd, f)
		}
		host, ok := hostPath(doc.Mounts, path.Clean(f))
		if !ok {
			info.Problem = fmt.Sprintf("configuration %s dans l'image, hors de tout montage : illisible depuis l'hôte", path.Clean(f))
			return info
		}
		info.ConfigFile, info.Source = host, "argument --configFile du conteneur ("+path.Clean(f)+")"
		return info
	}
	for _, dir := range append(append([]string{}, traefikDirs...), wd) {
		for _, ext := range traefikExts {
			f := path.Join(dir, "traefik"+ext)
			host, ok := hostPath(doc.Mounts, f)
			if !ok {
				continue
			}
			if st, err := os.Stat(filepath.Join(root, host)); err == nil && st.Mode().IsRegular() {
				info.ConfigFile, info.Source = host, "emplacement par défaut de Traefik ("+f+")"
				return info
			}
		}
	}
	if len(info.ArgPlugins) == 0 {
		info.Problem = "configuration Traefik introuvable (ni --configFile, ni fichier traefik.toml/.yaml/.yml monté aux emplacements par défaut)"
	}
	return info
}

// configFileArg : `--configFile=X`, `--configFile X` (un ou deux tirets, casse ignorée, comme Traefik).
func configFileArg(args []string) (string, bool) {
	for i, a := range args {
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || !strings.EqualFold(name, "configfile") {
			continue
		}
		if hasVal {
			return val, val != ""
		}
		if i+1 < len(args) && args[i+1] != "" {
			return args[i+1], true
		}
	}
	return "", false
}

// argPlugins : `--experimental.plugins.NOM.modulename=…` et `.version=…` (casse des clés ignorée).
func argPlugins(args []string) []traefik.Plugin {
	byName := map[string]*traefik.Plugin{}
	for _, a := range args {
		if !strings.HasPrefix(a, "--") {
			continue
		}
		key, val, ok := strings.Cut(a[2:], "=")
		if !ok {
			continue
		}
		parts := strings.Split(key, ".")
		if len(parts) != 4 || !strings.EqualFold(parts[0], "experimental") || !strings.EqualFold(parts[1], "plugins") || parts[2] == "" {
			continue
		}
		p := byName[strings.ToLower(parts[2])]
		if p == nil {
			p = &traefik.Plugin{Name: parts[2]}
			byName[strings.ToLower(parts[2])] = p
		}
		switch strings.ToLower(parts[3]) {
		case "modulename":
			p.ModuleName = val
		case "version":
			p.Version = val
		}
	}
	var out []traefik.Plugin
	for _, p := range byName {
		if p.ModuleName != "" && p.Version != "" {
			out = append(out, *p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// hostPath traduit un chemin du conteneur en chemin de l'hôte par le montage le plus précis (bind ou volume).
func hostPath(mounts []mount, p string) (string, bool) {
	best := -1
	for i, m := range mounts {
		if (m.Type != "bind" && m.Type != "volume") || !path.IsAbs(m.Source) || !path.IsAbs(m.Destination) {
			continue
		}
		d := path.Clean(m.Destination)
		if p != d && !strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
			continue
		}
		if best < 0 || len(d) > len(path.Clean(mounts[best].Destination)) {
			best = i
		}
	}
	if best < 0 {
		return "", false
	}
	d := path.Clean(mounts[best].Destination)
	return path.Join(mounts[best].Source, strings.TrimPrefix(p, d)), true
}
