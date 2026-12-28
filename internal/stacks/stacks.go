// Package stacks détecte les piles Docker Compose de l'hôte et leurs services, sans aucun chemin donné : tout vient des
// étiquettes que Compose pose sur les conteneurs (projet, service, dossier, fichiers, fichier d'environnement) et de
// `docker compose config` (image cible, dépendances, construction locale).
//
// Lecture seule. Jamais l'environnement d'un conteneur ; jamais la sortie de `docker compose config` dans un message ou
// un journal : seuls des champs précis en sont extraits.
package stacks

import (
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Étiquettes posées par Compose sur chaque conteneur.
const (
	LabelProject   = "com.docker.compose.project"
	LabelService   = "com.docker.compose.service"
	LabelWorkDir   = "com.docker.compose.project.working_dir"
	LabelFiles     = "com.docker.compose.project.config_files"
	LabelEnvFiles  = "com.docker.compose.project.environment_file"
	LabelDependsOn = "com.docker.compose.depends_on"
	LabelOneOff    = "com.docker.compose.oneoff"
	LabelNumber    = "com.docker.compose.container-number"
)

// Container est un conteneur d'un service.
type Container struct {
	ID      string
	Name    string // sans « / »
	ImageID string
	Image   string // référence déclarée à la création (Config.Image)
	Status  string // running, exited…
	Number  string // numéro de réplique Compose
}

// Location est un emplacement de pile : ce que Compose a utilisé pour créer les conteneurs, donc ce qu'il faut lui
// redonner pour les retrouver et les recréer.
type Location struct {
	WorkDir  string
	Files    []string // fichiers `-f`, dans l'ordre de Compose
	EnvFiles []string // fichiers `--env-file`
}

func (l Location) key() string {
	return l.WorkDir + "\x00" + strings.Join(l.Files, "\x00") + "\x00\x00" + strings.Join(l.EnvFiles, "\x00")
}

// ComposeArgs : début de toute commande compose pour ce projet à cet emplacement.
func (l Location) ComposeArgs(project string) []string {
	argv := []string{"docker", "compose", "-p", project, "--project-directory", l.WorkDir}
	for _, f := range l.Files {
		argv = append(argv, "-f", f)
	}
	for _, f := range l.EnvFiles {
		argv = append(argv, "--env-file", f)
	}
	return argv
}

// Service est un service d'une pile.
type Service struct {
	Stack, Name string
	Location    Location    // emplacement principal (celui de la majorité des conteneurs)
	Others      []Location  // autres emplacements (worktrees) : le service n'est alors pas groupé, et c'est signalé
	Containers  []Container // conteneurs de l'emplacement principal, par numéro de réplique
	Image       string      // image cible selon le compose ("" si illisible)
	DependsOn   []string    // services dont il dépend (compose, à défaut étiquette du conteneur)
	Group       string      // identifiant du groupe (image + emplacement) partagé avec d'autres services : mis à jour ensemble ("" sinon)
	Database    bool        // base de données : « auto » ne lui vient que d'un réglage à son nom (plan.go)
	Excluded    string      // raison d'exclusion d'office ("" : suivi)
	Problem     string      // détection impossible pour ce service ("" : rien)
}

// FullName : `pile/service`.
func (s *Service) FullName() string { return s.Stack + "/" + s.Name }

// Stack est une pile Compose.
type Stack struct {
	Name     string
	Services []*Service // dans l'ordre de mise à jour (dépendances d'abord, puis alphabétique)
	Problem  string     // problème commun à la pile (ordre impossible…)
}

// Bornes.
const (
	maxContainers = 2000
	maxLabel      = 4096
)

type rawContainer struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	ImageID string            `json:"imageId"`
	Status  string            `json:"status"`
	Labels  map[string]string `json:"labels"`
}

// Une ligne JSON par conteneur ; aucun champ d'environnement.
const inspectFormat = `{"id":{{json .Id}},"name":{{json .Name}},"image":{{json .Config.Image}},"imageId":{{json .Image}},` +
	`"status":{{json .State.Status}},"labels":{{json .Config.Labels}}}`

// Detect relève les piles. only : noms de projets à détailler (nil : toutes). Une erreur n'est renvoyée que si Docker
// ne répond pas ; un problème propre à une pile ou un service est dans son champ Problem.
func Detect(run dockerx.Runner, only map[string]bool) ([]*Stack, error) {
	raws, err := containers(run)
	if err != nil {
		return nil, err
	}
	byStack := map[string][]rawContainer{}
	for _, c := range raws {
		p := c.Labels[LabelProject]
		if only != nil && !only[p] {
			continue
		}
		byStack[p] = append(byStack[p], c)
	}
	names := make([]string, 0, len(byStack))
	for n := range byStack {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []*Stack
	for _, n := range names {
		out = append(out, buildStack(run, n, byStack[n]))
	}
	return out, nil
}

// Projects : noms des projets Compose présents sur l'hôte (conteneurs arrêtés compris), triés.
func Projects(run dockerx.Runner) ([]string, error) {
	raws, err := containers(run)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range raws {
		if p := c.Labels[LabelProject]; !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

func containers(run dockerx.Runner) ([]rawContainer, error) {
	ps := run.Run([]string{"docker", "ps", "-a", "-q", "--no-trunc", "--filter", "label=" + LabelProject}, false, dockerx.DefaultRunTimeout)
	if ps.RC != 0 {
		return nil, fmt.Errorf("docker ps a échoué : %s", textutil.Truncate(textutil.Strip(ps.Err), 200))
	}
	ids := textutil.Fields(ps.Out)
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > maxContainers {
		ids = ids[:maxContainers]
	}
	in := run.Run(append([]string{"docker", "inspect", "--format", inspectFormat}, ids...), false, dockerx.DefaultRunTimeout)
	if in.RC != 0 {
		return nil, fmt.Errorf("docker inspect a échoué : %s", textutil.Truncate(textutil.Strip(in.Err), 200))
	}
	var out []rawContainer
	for _, line := range strings.Split(in.Out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var c rawContainer
		if json.Unmarshal([]byte(line), &c) != nil {
			continue
		}
		c.Name = strings.TrimPrefix(c.Name, "/")
		if c.Labels[LabelProject] == "" || c.Labels[LabelService] == "" || strings.EqualFold(c.Labels[LabelOneOff], "true") {
			continue // hors Compose, ou `docker compose run` (conteneur ponctuel)
		}
		out = append(out, c)
	}
	return out, nil
}

func splitList(v string) []string {
	var out []string
	if len(v) > maxLabel {
		return nil
	}
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func locationOf(c rawContainer) (Location, bool) {
	l := Location{WorkDir: c.Labels[LabelWorkDir], Files: splitList(c.Labels[LabelFiles]), EnvFiles: splitList(c.Labels[LabelEnvFiles])}
	if !path.IsAbs(l.WorkDir) {
		return Location{}, false
	}
	for _, f := range append(append([]string{}, l.Files...), l.EnvFiles...) {
		if !path.IsAbs(f) {
			return Location{}, false
		}
	}
	return l, true
}

// composeDoc : champs lus dans `docker compose config --format json`, rien d'autre.
type composeDoc struct {
	Name     string `json:"name"`
	Services map[string]struct {
		Image     string          `json:"image"`
		Build     json.RawMessage `json:"build"`
		DependsOn json.RawMessage `json:"depends_on"`
	} `json:"services"`
}

type locInfo struct {
	loc Location
	doc *composeDoc
	err string
}

func readCompose(run dockerx.Runner, project string, l Location) locInfo {
	r := run.Run(append(l.ComposeArgs(project), "config", "--format", "json"), false, dockerx.DefaultRunTimeout)
	if r.RC != 0 {
		// stderr de compose : messages d'erreur, sans le contenu du fichier ; nettoyé et borné.
		return locInfo{loc: l, err: "docker compose config a échoué : " + textutil.Truncate(textutil.Strip(lastLine(r.Err)), 200)}
	}
	var doc composeDoc
	if json.Unmarshal([]byte(r.Out), &doc) != nil {
		return locInfo{loc: l, err: "docker compose config : réponse illisible"}
	}
	if doc.Name != "" && doc.Name != project {
		return locInfo{loc: l, err: fmt.Sprintf("le fichier compose correspond au projet %s, et non %s", textutil.CleanText(doc.Name, 64), textutil.CleanText(project, 64))}
	}
	return locInfo{loc: l, doc: &doc}
}

// lastLine : la dernière ligne non vide (compose écrit ses avertissements avant l'erreur).
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

func dependsOn(raw json.RawMessage) []string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil {
		sort.Strings(l)
		return l
	}
	return nil
}

// dependsOnLabel : `svc:condition:restart,…` (étiquette posée par Compose à la création).
func dependsOnLabel(v string) []string {
	var out []string
	for _, item := range splitList(v) {
		if name, _, _ := strings.Cut(item, ":"); name != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func buildStack(run dockerx.Runner, name string, raws []rawContainer) *Stack {
	st := &Stack{Name: name}
	type group struct {
		loc  Location
		cons []rawContainer
	}
	bySvc := map[string]map[string]*group{}
	var noLoc = map[string]bool{}
	for _, c := range raws {
		svc := c.Labels[LabelService]
		l, ok := locationOf(c)
		if !ok {
			noLoc[svc] = true
			continue
		}
		if bySvc[svc] == nil {
			bySvc[svc] = map[string]*group{}
		}
		g := bySvc[svc][l.key()]
		if g == nil {
			g = &group{loc: l}
			bySvc[svc][l.key()] = g
		}
		g.cons = append(g.cons, c)
	}
	// Un `compose config` par emplacement.
	infos := map[string]locInfo{}
	info := func(l Location) locInfo {
		k := l.key()
		if _, ok := infos[k]; !ok {
			infos[k] = readCompose(run, name, l)
		}
		return infos[k]
	}
	svcs := map[string]*Service{}
	for svcName, groups := range bySvc {
		var gs []*group
		for _, g := range groups {
			gs = append(gs, g)
		}
		sort.Slice(gs, func(i, j int) bool {
			if len(gs[i].cons) != len(gs[j].cons) {
				return len(gs[i].cons) > len(gs[j].cons)
			}
			return gs[i].loc.key() < gs[j].loc.key()
		})
		s := &Service{Stack: name, Name: svcName, Location: gs[0].loc}
		for _, g := range gs[1:] {
			s.Others = append(s.Others, g.loc)
		}
		for _, c := range gs[0].cons {
			s.Containers = append(s.Containers, Container{ID: c.ID, Name: c.Name, ImageID: c.ImageID, Image: c.Image,
				Status: c.Status, Number: c.Labels[LabelNumber]})
		}
		sort.SliceStable(s.Containers, func(i, j int) bool { return s.Containers[i].Number < s.Containers[j].Number })
		li := info(s.Location)
		label := dependsOnLabel(gs[0].cons[0].Labels[LabelDependsOn])
		switch {
		case li.doc == nil:
			s.Problem = li.err
			s.DependsOn = label
		default:
			d, ok := li.doc.Services[svcName]
			switch {
			case !ok:
				s.Problem = "service absent du fichier compose : renommé ou retiré ? Son conteneur vient d'une ancienne version du fichier"
				s.DependsOn = label
			default:
				s.Image = d.Image
				s.DependsOn = dependsOn(d.DependsOn)
				s.Excluded = exclusion(d.Image, len(d.Build) > 0 && string(d.Build) != "null")
				s.asDatabase(nil)
				if s.Image == "" && s.Excluded == "" {
					s.Problem = "aucune image indiquée dans le fichier compose"
				}
			}
		}
		svcs[svcName] = s
	}
	for svcName := range noLoc {
		if svcs[svcName] == nil {
			svcs[svcName] = &Service{Stack: name, Name: svcName,
				Problem: "dossier ou fichiers compose inconnus : conteneur créé sans docker compose ?"}
		}
	}
	// Services déclarés dans le compose mais sans aucun conteneur (pile partiellement arrêtée, `down` d'un service).
	for _, k := range sortedKeys(infos) {
		li := infos[k]
		if li.doc == nil {
			continue
		}
		for _, svcName := range sortedKeys(li.doc.Services) {
			d := li.doc.Services[svcName]
			if svcs[svcName] != nil {
				continue
			}
			s := &Service{Stack: name, Name: svcName, Image: d.Image, DependsOn: dependsOn(d.DependsOn),
				Excluded: exclusion(d.Image, len(d.Build) > 0 && string(d.Build) != "null")}
			s.asDatabase(nil)
			if s.Excluded == "" {
				s.Problem = "présent dans le fichier compose, mais aucun conteneur n'existe"
			}
			svcs[svcName] = s
		}
	}
	// Emplacement du service sans conteneur : celui de la pile (premier emplacement lisible qui le déclare).
	for _, s := range svcs {
		if s.Location.WorkDir == "" {
			s.Location = stackLocation(infos, s.Name)
		}
	}
	st.Services, st.Problem = order(svcs)
	inspectImages(run, st.Services)
	groupByImage(st.Services)
	return st
}

// imageFormat : l'identifiant, le nombre d'empreintes de registre et les ports déclarés. « index » : une image sans port n'a pas le champ,
// et l'écrire .Config.ExposedPorts serait alors une erreur (Docker 29).
const imageFormat = `{{.Id}} {{len .RepoDigests}} {{json (index .Config "ExposedPorts")}}`

// inspectImages lit les images de la pile : celles qui ne viennent d'aucun registre sont écartées, celles d'une base de données que son
// nom n'a pas trahie sont reconnues à leurs ports.
//
// Une image qui n'a jamais été tirée d'un registre (aucun RepoDigests : construite ou étiquetée
// sur l'hôte) n'a rien à surveiller. Signal incomplet : avec le stockage d'images containerd, une image construite sur
// l'hôte porte aussi une empreinte ; c'est alors le registre (image introuvable) qui tranche, à l'évaluation. Jamais
// d'exclusion à tort : une image tirée d'un registre a toujours au moins une empreinte. Image du conteneur d'abord (une commande pour toute la pile, sortie lue même si
// une image manque) ; si elle n'existe plus, l'image que désigne le compose. Introuvable ou illisible : pas d'exclusion
// (l'évaluation dira l'erreur).
func inspectImages(run dockerx.Runner, svcs []*Service) {
	candidate := func(s *Service) bool {
		return s.Excluded == "" && s.Problem == "" && len(s.Containers) > 0 && s.Containers[0].ImageID != ""
	}
	var ids []string
	seen := map[string]bool{}
	for _, s := range svcs {
		if candidate(s) && !seen[s.Containers[0].ImageID] {
			seen[s.Containers[0].ImageID] = true
			ids = append(ids, s.Containers[0].ImageID)
		}
	}
	if len(ids) == 0 {
		return
	}
	type image struct{ digests, ports string }
	images := map[string]image{}
	read := func(out string) (last image) {
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Fields(line); len(f) == 3 {
				last = image{f[1], f[2]}
				images[f[0]] = last
			}
		}
		return last
	}
	read(run.Run(append([]string{"docker", "image", "inspect", "--format", imageFormat}, ids...), false, dockerx.DefaultRunTimeout).Out)
	for _, s := range svcs {
		if !candidate(s) {
			continue
		}
		img, ok := images[s.Containers[0].ImageID]
		if !ok && s.Image != "" {
			if r := run.Run([]string{"docker", "image", "inspect", "--format", imageFormat, s.Image}, false, dockerx.DefaultRunTimeout); r.RC == 0 {
				img = read(r.Out)
			}
		}
		s.asDatabase(declaredPorts(img.ports))
		if s.Excluded == "" && img.digests == "0" {
			s.Excluded = "image locale, absente des registres : aucune nouvelle version à rechercher"
		}
	}
}

// stackLocation : premier emplacement lisible (ordre fixe) dont le compose déclare ce service.
func stackLocation(infos map[string]locInfo, svc string) Location {
	for _, k := range sortedKeys(infos) {
		if li := infos[k]; li.doc != nil {
			if _, ok := li.doc.Services[svc]; ok {
				return li.loc
			}
		}
	}
	return Location{}
}

// exclusion : services jamais suivis automatiquement, avec la raison. Règle de prudence sur le rôle du service ou la
// nature de l'image ; aucune connaissance de dépôts.
func exclusion(image string, built bool) string {
	if built {
		return "image construite sur ce serveur : aucune nouvelle version à rechercher"
	}
	if strings.Contains(image, "@sha256:") {
		return "image épinglée : sa version est figée dans le fichier compose"
	}
	if image == "" {
		return ""
	}
	return roleExclusion(image)
}

// shortImage : le nom de l'image seul, sans registre, étiquette ni empreinte.
func shortImage(image string) string {
	ref := image
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return strings.ToLower(ref[strings.LastIndex(ref, "/")+1:])
}

// Watchtowers : noms des conteneurs Watchtower en marche, triés, même lancés sans Compose. Vide si Docker ne répond pas.
func Watchtowers(run dockerx.Runner) []string {
	ps := run.Run([]string{"docker", "ps", "-q", "--no-trunc"}, false, dockerx.DefaultRunTimeout)
	ids := textutil.Fields(ps.Out)
	if ps.RC != 0 || len(ids) == 0 {
		return nil
	}
	in := run.Run(append([]string{"docker", "inspect", "--format", "{{.Name}} {{.Config.Image}}"}, ids[:min(len(ids), maxContainers)]...), false, dockerx.DefaultRunTimeout)
	var out []string
	for _, l := range strings.Split(in.Out, "\n") {
		if f := strings.Fields(l); len(f) == 2 && shortImage(f[1]) == "watchtower" {
			out = append(out, textutil.CleanText(strings.TrimPrefix(f[0], "/"), 128))
		}
	}
	sort.Strings(out)
	return out
}

// roleExclusion : Watchtower, proxy du socket Docker (nom de l'image, dernier segment).
func roleExclusion(image string) string {
	last := shortImage(image)
	switch {
	case last == "watchtower":
		return "Watchtower : cet outil met déjà à jour des conteneurs"
	case strings.Contains(last, "socket-proxy"):
		return "proxy du socket Docker : à mettre à jour à la main"
	}
	return ""
}

// order : tri topologique sur depends_on (dépendances d'abord) ; à égalité, alphabétique. Une dépendance vers un
// service inconnu est ignorée ; un cycle est signalé et ses services sont placés à la fin, par ordre alphabétique.
func order(svcs map[string]*Service) ([]*Service, string) {
	names := make([]string, 0, len(svcs))
	for n := range svcs {
		names = append(names, n)
	}
	sort.Strings(names)
	indeg := map[string]int{}
	users := map[string][]string{}
	for _, n := range names {
		for _, d := range svcs[n].DependsOn {
			if svcs[d] == nil || d == n {
				continue
			}
			indeg[n]++
			users[d] = append(users[d], n)
		}
	}
	var out []*Service
	done := map[string]bool{}
	for len(out) < len(names) {
		next := ""
		for _, n := range names {
			if !done[n] && indeg[n] == 0 {
				next = n
				break
			}
		}
		if next == "" {
			var rest []string
			for _, n := range names {
				if !done[n] {
					rest = append(rest, n)
					out = append(out, svcs[n])
				}
			}
			return out, "dépendances circulaires entre " + strings.Join(rest, ", ") + " : ordre alphabétique"
		}
		done[next] = true
		out = append(out, svcs[next])
		for _, u := range users[next] {
			indeg[u]--
		}
	}
	return out, ""
}

// groupByImage : les services suivis d'une pile qui ont la même image cible au même emplacement sont mis à jour
// ensemble (une image, un téléchargement, recréés dans l'ordre de la pile). Un service à plusieurs emplacements n'est
// jamais groupé.
func groupByImage(svcs []*Service) {
	count := map[string]int{}
	key := func(s *Service) string { return s.Image + "\x00" + s.Location.key() }
	eligible := func(s *Service) bool {
		return s.Excluded == "" && s.Problem == "" && s.Image != "" && len(s.Others) == 0
	}
	for _, s := range svcs {
		if eligible(s) {
			count[key(s)]++
		}
	}
	for _, s := range svcs {
		if eligible(s) && count[key(s)] > 1 {
			s.Group = strings.ReplaceAll(key(s), "\x00", "|")
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
