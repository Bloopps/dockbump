// Package fakeworld est un hôte Docker minimal (registre, images, conteneurs, compose) qui implémente
// dockerx.Runner : de quoi rejouer les scénarios de mise à jour dans les tests, sans jamais lancer docker.
//
// C'est le portage de la classe World des tests Python. Une commande inattendue fait paniquer le test : c'est voulu,
// l'outil ne doit lancer que les commandes prévues.
package fakeworld

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Manifest : faux manifeste d'index ; son hachage est le digest que le « registre » annonce.
func Manifest(n int) []byte { return []byte(fmt.Sprintf("{\"schemaVersion\":2,\"n\":%d}\n", n)) }

// DG : digest du faux manifeste n.
func DG(n int) string {
	sum := sha256.Sum256(Manifest(n))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Container : un conteneur compose. Name vide : « /<service> ».
type Container struct {
	ID, ImageID, Status, Health, Name string
	// Réseau : ports exposés (« 80/tcp »), adresse sur le réseau « net » (vide : aucune), mode réseau (« host »…).
	Ports   []string
	IP      string
	NetMode string
	// Seq : états successifs « status/health » rendus par les inspect suivants (le dernier reste) : démarrage lent.
	Seq []string
	// Mounts : montages rendus par `docker inspect --format '{{json .Mounts}}'`.
	Mounts []Mount
}

// Mount : un montage de conteneur (champs lus par l'outil).
type Mount struct {
	Type        string `json:"Type"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

// inspect rend le gabarit `docker inspect --format` champ par champ (séparés par « | »).
func (c *Container) inspect(format, service string) string {
	name := c.Name
	if name == "" {
		name = "/" + service
	}
	if format == "{{json .Mounts}}" {
		b, _ := json.Marshal(c.Mounts)
		return string(b) + "\n"
	}
	if strings.Contains(format, "ExposedPorts") { // gabarit réseau de la vérification
		health := ""
		if c.Health != "" {
			health = "health"
		}
		nets := ""
		if c.IP != "" {
			nets = "net=" + c.IP + " "
		}
		ports := ""
		for _, p := range c.Ports {
			ports += p + " "
		}
		return health + "|" + ports + "|" + nets + "|" + c.NetMode + "\n"
	}
	if len(c.Seq) > 0 && strings.Contains(format, "State.Status") {
		status, health, _ := strings.Cut(c.Seq[0], "/")
		c.Status, c.Health = status, health
		if len(c.Seq) > 1 {
			c.Seq = c.Seq[1:]
		}
	}
	parts := strings.Split(format, "|")
	for i, p := range parts {
		switch {
		case strings.Contains(p, "Health"):
			parts[i] = c.Health
		case strings.Contains(p, "State.Status"):
			parts[i] = c.Status
		case strings.Contains(p, ".Name"):
			parts[i] = name
		case strings.Contains(p, ".Image"):
			parts[i] = c.ImageID
		default:
			panic("champ d'inspect inattendu : " + p)
		}
	}
	return strings.Join(parts, "|") + "\n"
}

// Up : un appel `compose up` (service, id de l'image).
type Up struct{ Service, Image string }

// Key désigne un service d'une pile compose.
type Key struct{ Dir, Service string }

// World est l'hôte simulé.
type World struct {
	Registry       map[string][]byte
	Images         map[string][]string // id -> ["repo@digest"]
	ByRefDigest    map[string]string   // "repo@digest" -> id
	Tags           map[string]string   // référence -> id
	Containers     map[Key]*Container
	Compose        map[string]map[string]string // dossier -> service -> référence
	Calls          [][]string
	Ups            []Up
	FailUp         map[string]bool
	RenameOnUp     map[string]string   // service -> nom que prend le conteneur recréé (pile relancée autrement)
	SeqOnUp        map[string][]string // service -> états successifs du conteneur recréé (Container.Seq)
	Restarting     map[string]bool
	FailPull       map[string]bool
	Removed        []string
	KeepImages     map[string]bool // images que docker refuse de supprimer (encore utilisées)
	FailRegistry   map[string]bool
	Built          map[string]bool // références que docker dit construites sur le serveur
	Dry            bool
	SecretInConfig string
	// Systemctl : ce que `systemctl show dockbump.timer` répond (vide : sortie vide) ; SystemctlRC : son code de sortie ;
	// SystemctlCalls : les commandes systemctl reçues (elles ne sont pas dans Calls : elles ne touchent ni Docker ni les piles).
	Systemctl      string
	SystemctlRC    int
	SystemctlCalls [][]string
	// TraefikAPI : réponses de l'API de Traefik lue par `docker exec <conteneur> wget … <url>`, par chemin après
	// « /api/ » sans paramètres (« http/routers ») ; absent : wget échoue.
	TraefikAPI map[string]string
	// TraefikAPISeq : réponses successives pour un chemin, avant TraefikAPI (la dernière reste) ; "" : wget échoue.
	TraefikAPISeq map[string][]string
	// Restarts : services redémarrés par `docker compose restart` ; FailRestart : services dont le redémarrage échoue ;
	// OnRestart : appelé à chaque redémarrage réussi (un test y change ce que l'API répond ensuite).
	Restarts       []string
	FailRestart    map[string]bool
	OnRestart      func(service string)
	Labels         map[string]map[string]any // id d'image -> étiquettes
	DigestVersions map[string]string         // digest -> version annoncée par l'image candidate
}

// New crée un hôte vide.
func New() *World {
	return &World{
		Registry: map[string][]byte{}, Images: map[string][]string{}, ByRefDigest: map[string]string{}, Tags: map[string]string{},
		Containers: map[Key]*Container{}, Compose: map[string]map[string]string{}, FailUp: map[string]bool{}, RenameOnUp: map[string]string{}, SeqOnUp: map[string][]string{},
		Restarting: map[string]bool{}, FailPull: map[string]bool{}, KeepImages: map[string]bool{}, FailRegistry: map[string]bool{},
		SecretInConfig: "hunter2", Labels: map[string]map[string]any{}, DigestVersions: map[string]string{},
	}
}

type addOpts struct {
	absent, noDigests bool
	version           string
}

// AddOpt : option de Add.
type AddOpt func(*addOpts)

// Absent : le service existe dans le compose mais n'a pas de conteneur.
func Absent() AddOpt { return func(o *addOpts) { o.absent = true } }

// NoDigests : l'image locale n'a aucun digest (construite sur place).
func NoDigests() AddOpt { return func(o *addOpts) { o.noDigests = true } }

// WithVersion : étiquette de version de l'image en cours.
func WithVersion(v string) AddOpt { return func(o *addOpts) { o.version = v } }

// Add déclare un service : image locale, compose, registre, conteneur. Renvoie l'id de l'image locale.
func (w *World) Add(name, dir, service, ref string, local int, opts ...AddOpt) string {
	var o addOpts
	for _, f := range opts {
		f(&o)
	}
	repo, tag, _ := textutil.SplitRef(ref)
	iid := "id-" + name + "-old"
	if o.noDigests {
		w.Images[iid] = []string{}
	} else {
		w.Images[iid] = []string{repo + "@" + DG(local)}
	}
	w.Tags[ref] = iid
	if w.Compose[dir] == nil {
		w.Compose[dir] = map[string]string{}
	}
	w.Compose[dir][service] = ref
	w.Registry[repo+":"+tag] = Manifest(local)
	if o.version != "" {
		w.Labels[iid] = map[string]any{"org.opencontainers.image.version": o.version}
	}
	if !o.absent {
		w.Containers[Key{dir, service}] = &Container{ID: "cid-" + service, ImageID: iid, Status: "running"}
	}
	return iid
}

// DryRun : simulation.
func (w *World) DryRun() bool { return w.Dry }

// RunBytes : lecture du manifeste brut (buildx).
func (w *World) RunBytes(argv []string, timeout time.Duration) (int, []byte, string) {
	w.Calls = append(w.Calls, append([]string{}, argv...))
	if len(argv) < 6 || strings.Join(argv[:4], " ") != "docker buildx imagetools inspect" || argv[len(argv)-1] != "--raw" {
		panic(fmt.Sprintf("commande inattendue : %v", argv))
	}
	full := argv[4]
	if w.FailRegistry[full] {
		return 1, nil, "unauthorized"
	}
	raw, ok := w.Registry[full]
	if !ok {
		panic("référence absente du registre simulé : " + full)
	}
	return 0, raw, ""
}

func res(rc int, out, err string) dockerx.Result { return dockerx.Result{RC: rc, Out: out, Err: err} }

// Run : les commandes docker, compose et regctl.
func (w *World) Run(argv []string, mutating bool, timeout time.Duration) dockerx.Result {
	if mutating && w.Dry {
		return res(0, "", "")
	}
	if len(argv) > 0 && argv[0] == "systemctl" {
		w.SystemctlCalls = append(w.SystemctlCalls, append([]string{}, argv...))
		if mutating {
			panic(fmt.Sprintf("systemctl show est une lecture, pas une commande qui modifie : %v", argv))
		}
		if len(argv) < 4 || argv[2] != "show" || argv[3] != "dockbump.timer" {
			panic(fmt.Sprintf("commande systemctl inattendue : %v", argv))
		}
		return res(w.SystemctlRC, w.Systemctl, "")
	}
	w.Calls = append(w.Calls, append([]string{}, argv...))
	at := func(i int) string {
		if i < len(argv) {
			return argv[i]
		}
		return ""
	}
	switch {
	case at(0) == "docker" && at(1) == "compose":
		dir := ""
		for i, a := range argv {
			if a == "--project-directory" {
				dir = argv[i+1]
			}
		}
		sub := ""
		for _, a := range argv[2:] {
			if a == "ps" || a == "config" || a == "up" || a == "restart" {
				sub = a
				break
			}
		}
		switch sub {
		case "ps":
			if c, ok := w.Containers[Key{dir, argv[len(argv)-1]}]; ok {
				return res(0, c.ID+"\n", "")
			}
			return res(0, "", "")
		case "restart":
			if !mutating {
				panic(fmt.Sprintf("compose restart doit être marqué comme modifiant : %v", argv))
			}
			service := argv[len(argv)-1]
			if _, ok := w.Containers[Key{dir, service}]; !ok {
				return res(1, "", "no container to restart")
			}
			w.Restarts = append(w.Restarts, service)
			if w.FailRestart[service] {
				return res(1, "", "restart failed")
			}
			if w.OnRestart != nil {
				w.OnRestart(service)
			}
			return res(0, "", "")
		case "config":
			svcs := map[string]any{}
			for s, r := range w.Compose[dir] {
				svcs[s] = map[string]any{"image": r, "environment": map[string]any{"TOKEN": w.SecretInConfig}}
			}
			b, _ := json.Marshal(map[string]any{"services": svcs})
			return res(0, string(b), "")
		}
		service := argv[len(argv)-1]
		iid := w.Tags[w.Compose[dir][service]]
		w.Ups = append(w.Ups, Up{service, iid})
		if w.FailUp[iid] {
			return res(1, "", "service unhealthy")
		}
		status := "running"
		if w.Restarting[iid] {
			status = "restarting"
		}
		c := &Container{ID: "cid-" + service, ImageID: iid, Status: status}
		if old := w.Containers[Key{dir, service}]; old != nil {
			c.Name, c.Health, c.Ports, c.IP, c.NetMode, c.Mounts = old.Name, old.Health, old.Ports, old.IP, old.NetMode, old.Mounts
		}
		if n := w.RenameOnUp[service]; n != "" {
			c.Name = "/" + n
		}
		c.Seq = append([]string{}, w.SeqOnUp[service]...)
		w.Containers[Key{dir, service}] = c
		return res(0, "", "")
	case at(0) == "docker" && at(1) == "inspect":
		cid := argv[len(argv)-1]
		for k, c := range w.Containers {
			if c.ID == cid {
				return res(0, c.inspect(argv[3], k.Service), "")
			}
		}
		panic("conteneur inconnu : " + cid)
	case at(0) == "docker" && at(1) == "image" && at(2) == "rm":
		if w.KeepImages[argv[3]] {
			return res(1, "", "conflict: unable to delete: image is being used by stopped container")
		}
		w.Removed = append(w.Removed, argv[3])
		delete(w.Images, argv[3]) // l'image n'existe plus : un `image inspect` suivant échoue
		return res(0, "Deleted: "+argv[3], "")
	case at(0) == "docker" && at(1) == "image" && at(2) == "inspect":
		if strings.Contains(argv[4], "Config.Labels") {
			target := argv[len(argv)-1]
			iid := target
			if v, ok := w.ByRefDigest[target]; ok {
				iid = v
			}
			labels := w.Labels[iid]
			if labels == nil {
				labels = map[string]any{}
			}
			b, _ := json.Marshal(labels)
			return res(0, string(b), "")
		}
		if strings.Contains(argv[4], ".Identity") {
			return res(0, map[bool]string{true: `{"Build":[{"Ref":"x"}]}`, false: "null"}[w.Built[argv[len(argv)-1]]], "")
		}
		imgs, known := w.Images[argv[len(argv)-1]]
		if !known {
			return res(1, "", "Error: No such image: "+argv[len(argv)-1])
		}
		if strings.Contains(argv[4], ".Id") { // gabarit « l'image existe-t-elle ? » (retour arrière)
			return res(0, argv[len(argv)-1]+"\n", "")
		}
		if imgs == nil {
			imgs = []string{}
		}
		b, _ := json.Marshal(imgs)
		return res(0, string(b), "")
	case at(0) == "regctl" && at(1) == "image":
		full := argv[3]
		if w.FailRegistry[full] {
			return res(1, "", "unauthorized")
		}
		raw, ok := w.Registry[full]
		if !ok {
			panic("référence absente du registre simulé : " + full)
		}
		if len(raw) > 0 {
			sum := sha256.Sum256(raw)
			return res(0, "sha256:"+hex.EncodeToString(sum[:])+"\n", "")
		}
		return res(0, "\n", "")
	case at(0) == "docker" && at(1) == "pull":
		target := argv[2]
		digest := strings.SplitN(target, "@", 2)[1]
		if w.FailPull[digest] {
			return res(1, "", "pull failed")
		}
		iid := "id-" + textutil.Slice(digest, 7, 19)
		w.Images[iid] = []string{target}
		w.ByRefDigest[target] = iid
		if v := w.DigestVersions[digest]; v != "" {
			w.Labels[iid] = map[string]any{"org.opencontainers.image.version": v}
		}
		return res(0, "", "")
	case at(0) == "docker" && at(1) == "exec":
		if mutating {
			panic(fmt.Sprintf("docker exec de lecture marqué comme modifiant : %v", argv))
		}
		if at(3) != "wget" {
			panic(fmt.Sprintf("docker exec inattendu : %v", argv))
		}
		path := strings.SplitN(strings.SplitN(argv[len(argv)-1], "/api/", 2)[1], "?", 2)[0]
		if seq := w.TraefikAPISeq[path]; len(seq) > 0 {
			body := seq[0]
			if len(seq) > 1 {
				w.TraefikAPISeq[path] = seq[1:]
			}
			if body == "" {
				return res(1, "", "wget: can't connect to remote host (127.0.0.1): Connection refused")
			}
			return res(0, body, "")
		}
		if body, ok := w.TraefikAPI[path]; ok {
			return res(0, body, "")
		}
		return res(1, "", "wget: can't connect to remote host (127.0.0.1): Connection refused")
	case at(0) == "docker" && at(1) == "tag":
		src := argv[2]
		iid := src
		if v, ok := w.ByRefDigest[src]; ok {
			iid = v
		}
		w.Tags[argv[3]] = iid
		return res(0, "", "")
	}
	panic(fmt.Sprintf("commande inattendue : %v", argv))
}

// Cmds : les commandes enregistrées qui commencent par prefix.
func (w *World) Cmds(prefix ...string) [][]string {
	var out [][]string
	for _, c := range w.Calls {
		if len(c) >= len(prefix) && strings.Join(c[:len(prefix)], "\x00") == strings.Join(prefix, "\x00") {
			out = append(out, c)
		}
	}
	return out
}
