package cli

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Gravité d'un contrôle d'installation.
const (
	blocking = "bloquant"
	advisory = "avertissement"
)

// check est le résultat d'un contrôle d'installation (en lecture seule).
type check struct {
	label  string
	level  string // blocking ou advisory : ce que vaut un échec
	ok     bool
	detail string
	fix    string // commande qui corrige, si elle existe
}

// id : nature du contrôle (checkIDs), d'après son libellé ; init regroupe et trie l'affichage avec.
func (k check) id() string {
	if strings.HasPrefix(k.label, "Réseau ") {
		return "net"
	}
	return checkIDs[k.label]
}

// checkIDs : nature de chaque contrôle, d'après son libellé (les réseaux : « net »).
var checkIDs = map[string]string{
	"Docker": "docker", "Docker Compose (plugin)": "compose", "Lecture des registres": "registry",
	"Dossier des réglages": "cfgdir", "systemd": "systemd", "Compte": "account", "Binaire": "bin", "Fichier des réglages": "cfgfile",
	"Dossier de l'historique": "statedir", "Identifiants du registre": "creds",
	"Adresse de notification": "webhook", "Jeton GitHub": "token", "Unités systemd": "units", "Minuteur": "timer",
}

// checker regroupe ce que les contrôles lisent : tout peut être remplacé dans les tests.
type checker struct {
	run     dockerx.Runner
	euid    int
	cfgPath string
	paths   paths.Paths
	tool    string
	unitDir string
	binary  string
	getenv  func(string) string
	dial    func(addr string) error
	trusted func(path string) error
	// oldUnits : unités installées d'une version plus ancienne que celle fournie (outdatedUnits).
	oldUnits []string
	// pass : ce que lance le passage automatique (schedule).
	pass string
	// noUnits : rien n'est installé dans systemd (--no-install), qui n'est donc pas nécessaire.
	noUnits bool
}

func exists(path string) (os.FileInfo, bool) {
	fi, err := os.Stat(path)
	return fi, err == nil
}

// writableDir dit si on peut créer des fichiers dans dir, ou dans son plus proche ancêtre existant si dir n'existe pas.
func writableDir(dir string) (writable, present bool) {
	for d := dir; ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil {
			return fi.IsDir() && syscall.Access(d, 2) == nil, d == dir
		}
		if filepath.Dir(d) == d {
			return false, false
		}
	}
}

// shortErr : la première ligne d'une erreur ; l'aide entière de docker, qu'il imprime pour une commande qu'il n'a pas, se lit
// « absent ».
func shortErr(r dockerx.Result) string {
	s, _, _ := strings.Cut(strings.TrimSpace(textutil.Strip(r.Err)), "\n")
	s = textutil.CleanText(s, 120)
	if strings.Contains(s, "unknown shorthand flag") || strings.Contains(s, "unknown command") || strings.Contains(s, "is not a docker command") {
		return "absent"
	}
	return cmp.Or(s, "aucun détail")
}

var execLine = regexp.MustCompile(`(?m)^\s*ExecStart=\S*dockbump\b[^\n]*$`)

func (c *checker) all(onlyBlocking bool) []check {
	var out []check
	add := func(k check) { out = append(out, k) }
	rt := func(argv ...string) dockerx.Result { return c.run.Run(argv, false, 30*time.Second) }

	// Bloquants : sans eux, rien ne peut tourner.
	if r := rt("docker", "version", "--format", "{{.Server.Version}}"); r.RC == 0 {
		add(check{"Docker", blocking, true, "version " + textutil.CleanText(strings.TrimSpace(r.Out), 30), ""})
	} else {
		add(check{"Docker", blocking, false, "absent ou arrêté (" + shortErr(r) + ")",
			"installer Docker ou le démarrer avec sudo systemctl start docker"})
	}
	if r := rt("docker", "compose", "version", "--short"); r.RC == 0 {
		add(check{"Docker Compose (plugin)", blocking, true, "version " + textutil.CleanText(strings.TrimSpace(r.Out), 30), ""})
	} else {
		add(check{"Docker Compose (plugin)", blocking, false, "« docker compose » indisponible (" + shortErr(r) + ")",
			"sudo apt install docker-compose-plugin (dépôt de Docker) ou docker-compose-v2 (Ubuntu)"})
	}
	if c.tool == "regctl" {
		add(check{"Lecture des registres", blocking, true, "regctl", ""})
	} else if r := rt("docker", "buildx", "version"); r.RC == 0 {
		add(check{"Lecture des registres", blocking, true, "docker buildx", ""})
	} else {
		add(check{"Lecture des registres", blocking, false, "ni « docker buildx » ni regctl (" + shortErr(r) + ")", "sudo apt install docker-buildx-plugin (dépôt de Docker) ou docker-buildx (Ubuntu)"})
	}
	cfgDir := filepath.Dir(c.cfgPath)
	if ok, there := writableDir(cfgDir); ok {
		d := cfgDir
		if !there {
			d += " (sera créé)"
		}
		add(check{"Dossier des réglages", blocking, true, d, ""})
	} else {
		add(check{"Dossier des réglages", blocking, false, cfgDir + " n'est pas accessible en écriture", "sudo install -d -m 755 -o root -g root " + cfgDir})
	}
	if !c.noUnits { // en lecture seule ; échoue aussi quand systemd est installé sans être en marche (conteneur, WSL)
		if r := rt("systemctl", "show", "--property=Version"); r.RC == 0 {
			add(check{"systemd", blocking, true, "en marche", ""})
		} else {
			add(check{"systemd", blocking, false, "absent ou arrêté (" + shortErr(r) + "). Il lance la vérification de chaque heure",
				"relancer avec --no-install, pour enregistrer seulement les réglages"})
		}
	}
	if onlyBlocking {
		return out
	}

	// Les deux accès à Internet sont essayés ensemble, pendant le reste : sans réseau, chacun prend plusieurs secondes.
	hosts := []string{"api.github.com:443", "registry-1.docker.io:443"}
	reached := make([]chan error, len(hosts))
	for i, h := range hosts {
		reached[i] = make(chan error, 1)
		go func() { reached[i] <- c.dial(h) }()
	}

	// Avertissements : l'outil peut être utilisé, mais l'installation n'est pas terminée ou pas sûre.
	if c.euid == 0 {
		add(check{"Compte", advisory, true, "root", ""})
	} else {
		add(check{"Compte", advisory, false, "droits d'administrateur nécessaires", "relancer la commande avec sudo"})
	}
	if fi, ok := exists(c.binary); !ok || !fi.Mode().IsRegular() {
		add(check{"Binaire", advisory, false, "introuvable : " + c.binary, "sudo install -m 755 -o root -g root dockbump /usr/local/sbin/dockbump"})
	} else {
		bad := fi.Mode().Perm()&0o022 != 0 || fi.Mode().Perm()&0o111 == 0
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid != 0 && os.Geteuid() == 0 {
			bad = true
		}
		if bad {
			add(check{"Binaire", advisory, false, c.binary + " : propriétaire ou droits incorrects", "sudo chown root:root " + c.binary + " && sudo chmod 755 " + c.binary})
		} else {
			add(check{"Binaire", advisory, true, c.binary, ""})
		}
	}
	if _, ok := exists(c.cfgPath); ok && c.trusted != nil {
		if err := c.trusted(c.cfgPath); err != nil {
			add(check{"Fichier des réglages", advisory, false, err.Error(), "sudo chown root:root " + c.cfgPath + " && sudo chmod 644 " + c.cfgPath})
		} else {
			add(check{"Fichier des réglages", advisory, true, c.cfgPath, ""})
		}
	}
	{
		dir := c.paths.StateDir
		if ok, there := writableDir(dir); ok {
			d := dir
			if !there {
				d += " (sera créé)"
			}
			add(check{"Dossier de l'historique", advisory, true, d, ""})
		} else {
			add(check{"Dossier de l'historique", advisory, false, dir + " n'est pas accessible en écriture", "sudo install -d -m 700 -o root -g root " + dir})
		}
	}
	out = append(out, c.secrets()...)

	svc, tim := filepath.Join(c.unitDir, "dockbump.service"), filepath.Join(c.unitDir, "dockbump.timer")
	_, hasSvc := exists(svc)
	_, hasTim := exists(tim)
	if !hasSvc || !hasTim {
		add(check{"Unités systemd", advisory, false, "dockbump.service ou .timer absent de " + c.unitDir,
			"sudo install -m 644 -o root -g root deploy/dockbump.service deploy/dockbump.timer " + c.unitDir + "/ && sudo systemctl daemon-reload"})
	} else if len(c.oldUnits) > 0 {
		add(check{"Unités systemd", advisory, false, strings.Join(c.oldUnits, ", ") + " à mettre à jour",
			"sudo dockbump migrate"})
	} else {
		detail := "installées, "
		switch c.pass {
		case passRun:
			detail += "run : prévenir et installer selon vos réglages"
		case passCheck:
			detail += "check : observer sans installer. Pour appliquer vos réglages : " + runModeCmd
		default:
			detail += "non reconnu"
		}
		add(check{"Unités systemd", advisory, true, detail, ""})
	}
	if hasSvc && hasTim {
		en := rt("systemctl", "is-enabled", "dockbump.timer")
		ac := rt("systemctl", "is-active", "dockbump.timer")
		if en.RC == 0 && ac.RC == 0 {
			add(check{"Minuteur", advisory, true, "actif", ""})
		} else {
			add(check{"Minuteur", advisory, false, "dockbump.timer n'est pas activé ou pas démarré", "sudo systemctl enable --now dockbump.timer"})
		}
	}
	for i, host := range hosts {
		if err := <-reached[i]; err != nil {
			add(check{"Réseau " + host, advisory, false, "injoignable : " + textutil.CleanText(err.Error(), 100), ""})
		} else {
			add(check{"Réseau " + host, advisory, true, "joignable", ""})
		}
	}
	return out
}

// secrets : les fichiers que seul root doit pouvoir lire.
func (c *checker) secrets() []check {
	var out []check
	add := func(k check) { out = append(out, k) }
	if dc := c.paths.DockerConfig; dc != "" {
		f := filepath.Join(dc, "config.json")
		switch fi, ok := exists(f); {
		case !ok:
			add(check{"Identifiants du registre", advisory, false, f + " absent, utile seulement pour un registre privé", paths.LoginCmd(dc, "REGISTRE")})
		case fi.Mode().Perm()&0o077 != 0:
			add(check{"Identifiants du registre", advisory, false, f + " lisible par d'autres comptes", "sudo chmod 600 " + f})
		default:
			add(check{"Identifiants du registre", advisory, true, f + " (droits 600)", ""})
		}
	}
	secret := func(label, path, fix string) {
		if path == "" {
			return
		}
		fi, ok := exists(path)
		switch {
		case !ok:
			add(check{label, advisory, false, path + " absent", fix})
		case fi.Mode().Perm()&0o077 != 0:
			add(check{label, advisory, false, path + " lisible par d'autres comptes", "sudo chmod 600 " + path})
		default:
			add(check{label, advisory, true, path + " (droits 600)", ""})
		}
	}
	secret("Adresse de notification", c.paths.Webhook, "sudo dockbump set-webhook")
	if _, ok := exists(c.paths.GithubToken); ok {
		secret("Jeton GitHub", c.paths.GithubToken, "")
	} else {
		add(check{"Jeton GitHub", advisory, true, "aucun (facultatif, il relève la limite de 60 requêtes par heure)", ""})
	}
	return out
}

// printChecks écrit les résultats ; renvoie (bloquants en échec, avertissements en échec).
func printChecks(checks []check, log func(string)) (int, int) {
	var blocked, warned int
	for _, k := range checks {
		mark := "✓"
		if !k.ok {
			if k.level == blocking {
				mark = "✗"
				blocked++
			} else {
				mark = "⚠"
				warned++
			}
		}
		line := fmt.Sprintf("%s %s : %s", mark, k.label, k.detail)
		if !k.ok && k.fix != "" {
			line += "\n    Correction : " + k.fix
		}
		log(line)
	}
	return blocked, warned
}
