package updater

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/smoke"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Vérification après mise à jour. Toujours : conteneur recréé sous le même nom, en marche. Puis, selon ce qui existe :
// sonde de santé Docker de l'image (« healthy ») ; sinon ports TCP exposés : chaque port qui répondait AVANT la mise à
// jour doit répondre après, et un port qui répondait en HTTP sans erreur serveur ne doit pas répondre 5xx ; enfin
// verifier_url s'il est écrit. Les essais sont répétés jusqu'à attente_sante : un démarrage lent ou une erreur
// passagère (Traefik pendant que CrowdSec démarre) ne fait pas conclure à l'échec ; seul l'état à la fin compte. Les
// journaux des conteneurs ne sont jamais lus.

// maxPorts : au plus autant de ports vérifiés par conteneur (entrée bornée).
const maxPorts = 16

// baseline : ce que l'ancien conteneur répondait juste avant la mise à jour.
type baseline struct {
	health bool                     // l'image a une sonde de santé : elle fait foi, les ports ne sont pas testés
	ports  map[int]smoke.PortResult // ports TCP qui répondaient, avec leur réponse
	note   string                   // pourquoi aucun port n'est vérifiable (journal)
}

// netInfo : sonde de santé présente, ports TCP exposés, adresse où les joindre depuis l'hôte (vide : aucune, avec la
// raison). Lit uniquement ces champs : jamais l'environnement ni les arguments du conteneur.
func (u *Updater) netInfo(cid string) (health bool, ports []int, host, why string) {
	r := u.sh("docker", "inspect", "--format",
		"{{if .State.Health}}health{{end}}|{{range $p, $_ := .Config.ExposedPorts}}{{$p}} {{end}}|"+
			"{{range $k, $v := .NetworkSettings.Networks}}{{$k}}={{$v.IPAddress}} {{end}}|{{.HostConfig.NetworkMode}}", cid)
	if r.RC != 0 {
		return false, nil, "", "docker inspect a échoué"
	}
	f := strings.SplitN(textutil.Strip(r.Out), "|", 4)
	for len(f) < 4 {
		f = append(f, "")
	}
	health = strings.TrimSpace(f[0]) != ""
	seen := map[int]bool{}
	for _, p := range strings.Fields(f[1]) {
		num, proto, _ := strings.Cut(p, "/")
		n, err := strconv.Atoi(num)
		if err != nil || n < 1 || n > 65535 || (proto != "" && proto != "tcp") || seen[n] {
			continue
		}
		seen[n] = true
		ports = append(ports, n)
	}
	sort.Ints(ports)
	if len(ports) > maxPorts {
		ports = ports[:maxPorts]
	}
	mode := strings.TrimSpace(f[3])
	if mode == "host" {
		return health, ports, "127.0.0.1", ""
	}
	var nets []string
	ips := map[string]string{}
	for _, kv := range strings.Fields(f[2]) {
		k, v, _ := strings.Cut(kv, "=")
		if ip := net.ParseIP(v); ip != nil && !ip.IsUnspecified() {
			nets = append(nets, k)
			ips[k] = ip.String()
		}
	}
	sort.Strings(nets)
	for _, n := range nets { // IPv4 d'abord, réseaux par ordre alphabétique
		if net.ParseIP(ips[n]).To4() != nil {
			return health, ports, ips[n], ""
		}
	}
	if len(nets) > 0 {
		return health, ports, ips[nets[0]], ""
	}
	if strings.HasPrefix(mode, "container:") || strings.HasPrefix(mode, "service:") {
		return health, ports, "", "réseau partagé avec un autre conteneur"
	}
	return health, ports, "", "aucune adresse IP"
}

func portList(ports map[int]smoke.PortResult) string {
	keys := make([]int, 0, len(ports))
	for p := range ports {
		keys = append(keys, p)
	}
	sort.Ints(keys)
	s := make([]string, len(keys))
	for i, p := range keys {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, ", ")
}

// measure relève les ports de l'ancien conteneur (en marche, juste avant la mise à jour).
func (u *Updater) measure(e *Eval) *baseline {
	b := &baseline{ports: map[int]smoke.PortResult{}}
	cid, err := u.containerID(e.Svc)
	if err != nil || cid == "" {
		b.note = "ancien conteneur introuvable"
		return b
	}
	health, ports, host, why := u.netInfo(cid)
	b.health = health
	switch {
	case health:
	case len(ports) == 0:
		b.note = "l'image n'expose aucun port TCP"
	case host == "":
		b.note = why
	default:
		for _, p := range ports {
			if res := u.port(net.JoinHostPort(host, strconv.Itoa(p))); res.Open {
				b.ports[p] = res
			}
		}
		if len(b.ports) == 0 {
			b.note = "aucun port exposé ne répondait avant la mise à jour"
		}
	}
	return b
}

// checkOnce : un essai de vérification. fatal : inutile de réessayer (le conteneur a changé de nom).
func (u *Updater) checkOnce(e *Eval) (ok, fatal bool, reason, what string) {
	svc := e.Svc
	cid, err := u.containerID(svc)
	if err != nil || cid == "" {
		return false, false, "aucun conteneur n'a été créé", ""
	}
	r := u.sh("docker", "inspect", "--format", "{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|{{.Name}}|{{.Image}}", cid)
	status, rest, _ := strings.Cut(textutil.Strip(r.Out), "|")
	health, rest, _ := strings.Cut(rest, "|")
	name, image, _ := strings.Cut(rest, "|")
	e.NewImageID = textutil.CleanText(image, 100) // l'image du conteneur recréé, pour le journal et pour reconnaître un changement hors outil
	// Un nom qui change trahit une pile relancée autrement qu'au départ (fichier `-f` oublié, autre nom de projet) :
	// le conteneur peut tourner et rester injoignable pour le proxy. Ce n'est pas un succès.
	if now := containerName(name); e.OldName != "" && now != e.OldName {
		return false, true, fmt.Sprintf("le conteneur s'appelle maintenant %s au lieu de %s : le fichier compose ou le nom du projet a changé",
			now, e.OldName), ""
	}
	status, health = textutil.CleanText(status, 30), textutil.CleanText(health, 30)
	if !(status == "running" && (health == "" || health == "healthy")) {
		return false, false, notReady(status, health), ""
	}
	var done []string
	b := e.Baseline
	switch {
	case health == "healthy":
		done = append(done, "santé Docker")
	case b != nil && len(b.ports) > 0:
		_, _, host, why := u.netInfo(cid)
		if host == "" {
			return false, false, "ports non joignables : " + why, ""
		}
		for _, p := range sortedPorts(b.ports) {
			res := u.port(net.JoinHostPort(host, strconv.Itoa(p)))
			if !res.Open {
				return false, false, fmt.Sprintf("le port %d ne répond plus (il répondait avant la mise à jour)", p), ""
			}
			if before := b.ports[p].Code; res.Code >= 500 && (before == 0 || before < 500) {
				return false, false, fmt.Sprintf("le port %d répond HTTP %d (avant : %s)", p, res.Code, httpCode(before)), ""
			}
		}
		done = append(done, "ports "+portList(b.ports))
	default:
		note := "rien d'autre à vérifier"
		if b != nil && b.note != "" {
			note = b.note
		}
		done = append(done, "en marche ("+note+")")
	}
	if svc.SmokeURL != "" {
		if code := u.http(svc.SmokeURL); !contains(svc.SmokeExpect, code) {
			return false, false, fmt.Sprintf("l'adresse à tester %s répond HTTP %d au lieu de %s", svc.SmokeURL, code, codesText(svc.SmokeExpect)), ""
		}
		done = append(done, "adresse testée")
	}
	e.Container = containerName(name)
	return true, false, "", strings.Join(done, ", ")
}

func sortedPorts(m map[int]smoke.PortResult) []int {
	keys := make([]int, 0, len(m))
	for p := range m {
		keys = append(keys, p)
	}
	sort.Ints(keys)
	return keys
}

func httpCode(c int) string {
	if c == 0 {
		return "pas du HTTP"
	}
	return "HTTP " + strconv.Itoa(c)
}

// notReady : l'état d'un conteneur qui n'est pas prêt, avec les mots de Docker.
func notReady(status, health string) string {
	text := "conteneur en état « " + orDefault(textutil.CleanText(status, 30), "inconnu") + " »"
	if health != "" {
		text += ", santé « " + textutil.CleanText(health, 30) + " »"
	}
	return text
}

// verify répète checkOnce toutes les VerifySeconds jusqu'à attente_sante ; seul l'état à la fin compte.
func (u *Updater) verify(e *Eval) bool {
	svc := e.Svc
	every := u.cfg.Settings.VerifySeconds
	tries := 3
	if every > 0 {
		tries = svc.HealthTimeout/every + 1
	}
	if tries < 1 {
		tries = 1
	}
	for i := 0; ; i++ {
		ok, fatal, reason, what := u.checkOnce(e)
		if ok {
			after := ""
			if i > 0 {
				after = fmt.Sprintf(", après %d s", i*every)
			}
			u.log(fmt.Sprintf("  %s: vérifié (%s%s)", svc.Name, what, after))
			u.doing = append(u.doing, fmt.Sprintf("%s : vérifié (%s%s)", svc.Name, what, after))
			e.VerifyText = fmt.Sprintf("vérifié (%s%s)", what, after)
			return true
		}
		if fatal || i >= tries-1 {
			if i > 0 {
				reason += fmt.Sprintf(", après %d s d'attente", i*every)
			}
			u.log(fmt.Sprintf("  %s: %s", svc.Name, reason))
			u.doing = append(u.doing, fmt.Sprintf("%s : %s", svc.Name, reason))
			e.VerifyText = reason
			return false
		}
		if i == 0 {
			u.log(fmt.Sprintf("  %s : démarrage en cours (%s), attente de %d s au plus", svc.Name, reason, svc.HealthTimeout))
		}
		u.sleep(time.Duration(every) * time.Second)
	}
}
