// Faux `docker` pour les tests de bout en bout : l'état du monde est dans le fichier $SHIM_STATE (JSON).
// Il refuse toute commande ou tout argument que le vrai programme n'est pas censé envoyer.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type container struct {
	ID      string `json:"id"`
	ImageID string `json:"image_id"`
	Status  string `json:"status"`
	Name    string `json:"name,omitempty"` // vide : « /<service> »
}

type world struct {
	Registry       map[string]string            `json:"registry"`
	Images         map[string][]string          `json:"images"`
	Tags           map[string]string            `json:"tags"`
	By             map[string]string            `json:"by"`
	Containers     map[string]*container        `json:"containers"`
	Compose        map[string]map[string]string `json:"compose"`
	Files          map[string][]string          `json:"files,omitempty"`       // dossier -> fichiers `-f` du lancement de la pile
	LabelFiles     map[string][]string          `json:"label_files,omitempty"` // dossier -> fichiers annoncés par l'étiquette (défaut : Files)
	FailUp         []string                     `json:"fail_up"`
	Labels         map[string]map[string]string `json:"labels"`
	DigestVersions map[string]string            `json:"digest_versions"`
	Log            [][]string                   `json:"log"`
	Removed        []string                     `json:"removed,omitempty"`
}

var (
	path = os.Getenv("SHIM_STATE")
	w    world
	args = os.Args[1:]
)

func save() {
	b, err := json.Marshal(&w)
	if err == nil {
		err = os.WriteFile(path, b, 0o600)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "faux docker : état non écrit :", err)
		os.Exit(3)
	}
}

func die(rc int, format string, a ...any) {
	save()
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(rc)
}

func index(x string) int { return slices.Index(args, x) }

func after(flag string) string {
	i := index(flag)
	if i < 0 || i+1 >= len(args) {
		die(2, "option attendue : %s", flag)
	}
	return args[i+1]
}

// fakeSystemctl : le faux `systemctl` des tests (le même programme, lancé sous ce nom) ne répond qu'à la lecture du minuteur
// que l'outil envoie, avec une heure fixe ; tout le reste est refusé. Jamais le vrai systemd.
func fakeSystemctl() {
	want := []string{"--timestamp=unix", "show", "dockbump.timer", "--property=ActiveState,NextElapseUSecRealtime,LastTriggerUSec,TimersCalendar"}
	if !slices.Equal(args, want) {
		fmt.Fprintf(os.Stderr, "faux systemctl : commande inattendue : %v\n", args)
		os.Exit(3)
	}
	fmt.Println("ActiveState=active")
	fmt.Println("NextElapseUSecRealtime=@1893456000")
}

func main() {
	if filepath.Base(os.Args[0]) == "systemctl" {
		fakeSystemctl()
		return
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &w) != nil {
		fmt.Fprintln(os.Stderr, "faux docker : SHIM_STATE illisible")
		os.Exit(3)
	}
	w.Log = append(w.Log, append([]string{}, args...))
	last := ""
	if len(args) > 0 {
		last = args[len(args)-1]
	}
	switch {
	case strings.Join(args, " ") == "compose version --short":
		fmt.Println("2.29.0")
	case strings.Join(args, " ") == "buildx version":
		fmt.Println("github.com/docker/buildx v0.16.0")
	case len(args) > 0 && args[0] == "compose":
		compose(last)
	case len(args) > 4 && args[0] == "ps" && strings.Join(args, " ") == "ps -a -q --no-trunc --filter label=com.docker.compose.project":
		for _, k := range sortedKeys(w.Containers) {
			fmt.Println(w.Containers[k].ID)
		}
	case len(args) > 3 && args[0] == "inspect" && strings.HasPrefix(args[2], `{"id":`):
		detectInspect(args[3:])
	case len(args) > 3 && args[0] == "inspect" && strings.HasPrefix(args[2], `{"args":`):
		fmt.Println(`{"args":["traefik"],"wd":"/","mounts":[]}`)
	case len(args) > 0 && args[0] == "inspect":
		var c *container
		svc := ""
		for k, v := range w.Containers {
			if v.ID == last {
				c = v
				_, svc, _ = strings.Cut(k, "|")
			}
		}
		if c == nil {
			die(1, "Error: No such object: %s", last)
		}
		name := c.Name
		if name == "" {
			name = svc
		}
		if strings.Contains(args[2], "ExposedPorts") { // gabarit réseau de la vérification : aucun port exposé
			fmt.Print("|||bridge\n")
			return
		}
		parts := strings.Split(args[2], "|")
		for i, p := range parts {
			switch {
			case strings.Contains(p, "Health"):
				parts[i] = ""
			case strings.Contains(p, "State.Status"):
				parts[i] = c.Status
			case strings.Contains(p, ".Name"):
				parts[i] = "/" + name
			case strings.Contains(p, ".Image"):
				parts[i] = c.ImageID
			default:
				die(2, "champ d'inspect inattendu : %s", p)
			}
		}
		fmt.Print(strings.Join(parts, "|") + "\n")
	case len(args) > 4 && args[0] == "image" && args[1] == "inspect" && args[3] == "{{.Id}} {{len .RepoDigests}}":
		for _, id := range args[4:] {
			if refs, ok := w.Images[id]; ok {
				fmt.Printf("%s %d\n", id, len(refs))
			}
		}
	case len(args) > 4 && args[0] == "image" && args[1] == "inspect" && args[3] == "{{len .RepoDigests}}":
		id := w.Tags[last]
		refs, ok := w.Images[id]
		if !ok {
			die(1, "Error: No such image: %s", last)
		}
		fmt.Println(len(refs))
	case len(args) > 1 && args[0] == "image" && args[1] == "inspect":
		if strings.Contains(args[3], "Config.Labels") {
			id := last
			if v, ok := w.By[last]; ok {
				id = v
			}
			labels := w.Labels[id]
			if labels == nil {
				labels = map[string]string{}
			}
			out, _ := json.Marshal(labels)
			fmt.Print(string(out))
		} else {
			refs := w.Images[last]
			if refs == nil {
				refs = []string{}
			}
			out, _ := json.Marshal(refs)
			fmt.Print(string(out))
		}
	case len(args) > 2 && args[0] == "buildx" && args[1] == "imagetools" && args[2] == "inspect":
		if last != "--raw" {
			die(2, "--raw attendu")
		}
		m, ok := w.Registry[args[3]]
		if !ok {
			die(1, "not found: %s", args[3])
		}
		fmt.Print(m)
	case len(args) > 0 && args[0] == "pull":
		repo, digest, ok := strings.Cut(args[1], "@")
		if !ok || repo == "" || len(digest) < 19 {
			die(2, "pull attendu par digest : %s", args[1])
		}
		id := "id-" + digest[7:19]
		w.Images[id] = []string{args[1]}
		w.By[args[1]] = id
		if v := w.DigestVersions[digest]; v != "" {
			if w.Labels == nil {
				w.Labels = map[string]map[string]string{}
			}
			w.Labels[id] = map[string]string{"org.opencontainers.image.version": v}
		}
	case len(args) > 1 && args[0] == "image" && args[1] == "rm":
		if slices.Contains(args, "-f") || slices.Contains(args, "--force") {
			die(2, "le nettoyage ne force jamais")
		}
		for _, c := range w.Containers {
			if c.ImageID == args[2] {
				die(1, "Error: conflict: unable to delete %s: image is being used by running container", args[2])
			}
		}
		w.Removed = append(w.Removed, args[2])
	case len(args) > 0 && args[0] == "tag":
		src := args[1]
		if v, ok := w.By[src]; ok {
			src = v
		}
		w.Tags[args[2]] = src
	default:
		die(2, "commande inattendue : %q", args)
	}
	save()
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// detectInspect : une ligne JSON par conteneur, comme `docker inspect --format` de la détection des piles. Clé du
// conteneur « dossier|service » : le projet est le nom du dossier, comme le nom par défaut de Compose.
func detectInspect(ids []string) {
	for _, id := range ids {
		for _, k := range sortedKeys(w.Containers) {
			c := w.Containers[k]
			if c.ID != id {
				continue
			}
			dir, svc, _ := strings.Cut(k, "|")
			name := c.Name
			if name == "" {
				name = svc
			}
			files, ok := w.LabelFiles[dir]
			if !ok {
				files = w.Files[dir]
			}
			out, _ := json.Marshal(map[string]any{"id": c.ID, "name": "/" + name, "image": w.Compose[dir][svc], "imageId": c.ImageID,
				"status": c.Status, "labels": map[string]string{
					"com.docker.compose.project": filepath.Base(dir), "com.docker.compose.service": svc,
					"com.docker.compose.project.working_dir": dir, "com.docker.compose.project.config_files": strings.Join(files, ","),
				}})
			fmt.Println(string(out))
		}
	}
}

// files : les fichiers passés par `-f`, dans l'ordre.
func files() []string {
	var out []string
	for i, a := range args {
		if a == "-f" && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

func compose(svc string) {
	dir := after("--project-directory")
	if after("-p") != filepath.Base(dir) { // le nom du projet est toujours donné (piles lancées avec -p ou un autre dossier)
		die(2, "-p %s attendu", filepath.Base(dir))
	}
	sub := ""
	for _, a := range args[1:] {
		if a == "ps" || a == "config" || a == "up" {
			sub = a
			break
		}
	}
	key := dir + "|" + svc
	switch sub {
	case "ps":
		if c, ok := w.Containers[key]; ok {
			fmt.Print(c.ID + "\n")
		}
	case "config":
		services := map[string]any{}
		for s, ref := range w.Compose[dir] {
			services[s] = map[string]any{"image": ref, "environment": map[string]string{"T": "hunter2"}}
		}
		out, _ := json.Marshal(map[string]any{"name": filepath.Base(dir), "services": services})
		fmt.Print(string(out))
	case "up":
		for _, f := range []string{"-d", "--no-deps", "--wait"} {
			if index(f) < 0 {
				die(2, "option attendue : %s", f)
			}
		}
		if after("--pull") != "never" {
			die(2, "--pull never attendu")
		}
		id := w.Tags[w.Compose[dir][svc]]
		if slices.Contains(w.FailUp, id) {
			die(1, "service unhealthy")
		}
		c := w.Containers[key]
		if c == nil {
			die(1, "no such service: %s", svc)
		}
		c.ImageID, c.Status = id, "running"
		// Comme le vrai compose : sans les fichiers du lancement (un `-f` oublié), le conteneur est recréé avec une
		// autre configuration, ici sous le nom par défaut (le `container_name` de l'override est perdu).
		if want, ok := w.Files[dir]; ok && !slices.Equal(files(), want) {
			c.Name = filepath.Base(dir) + "-" + svc + "-1"
		}
	default:
		die(2, "sous-commande compose inattendue : %q", args)
	}
}
