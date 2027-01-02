// Package updater est le cœur : évaluation des images, délais de sécurité, application, nettoyage, passage.
//
// Toutes les dépendances (commandes, horloge, sommeil, HTTP, GitHub) sont injectées : les tests rejouent des scénarios complets sans jamais toucher à un vrai Docker, à GitHub ou à Discord.
package updater

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/github"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/smoke"
	"github.com/Bloopps/dockbump/internal/sources"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Error est une erreur d'exécution (code de sortie 1), comme UpdateError en Python.
type Error = state.Error

// kindGone : le service n'a plus de conteneur (Error.Kind, Eval.Kind).
const kindGone = "sans-conteneur"

func errf(format string, args ...any) error { return &Error{Msg: fmt.Sprintf(format, args...)} }

const (
	maxManifest    = 4 << 20
	releasesFirst  = 30
	releasesNext   = 10
	releaseLabel   = "Notes de version"
	releasesResync = 7 * 86400
)

var digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// États de conteneur qu'on accepte de toucher ; les autres (exited, created, paused, dead…) sont laissés tels quels.
var runningStates = []string{"running", "restarting"}

func contains[T comparable](list []T, v T) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Deps regroupe les dépendances injectées. Les valeurs nulles prennent le comportement réel.
type Deps struct {
	Cfg      *config.Config
	Run      dockerx.Runner
	Notifier *notify.Notifier
	State    *state.State
	Now      func() int64                       // secondes depuis l'epoch
	Sleep    func(time.Duration)                // attente
	Log      func(string)                       // journal
	HTTP     func(url string) int               // verifier_url : code HTTP (0 : injoignable)
	Port     func(addr string) smoke.PortResult // port d'un conteneur après mise à jour (« ip:port »)
	Minutes  func() int                         // heure locale, en minutes depuis minuit
	NoSave   bool                               // vrai : l'état n'est jamais écrit
	GHGet    github.GetFunc                     // lecture de l'API GitHub
	Head     func(url string) int               // catalogue des plugins Traefik : code HTTP d'un HEAD (0 : injoignable)
	Registry RegistryInfo                       // registres : version par empreinte, description Docker Hub ; nil : aucun
	// Stacks : piles suivies détectées pendant cette vérification (services suivis, emplacement principal) ; nil : pas de détection
	// de piles (configuration construite autrement, tests du cœur).
	Stacks map[string]*state.Stack
	// Skipped : services des piles suivies écartés d'office, avec la raison (journalisés par check).
	Skipped []Skipped
	// PageDir : dossier de l'instantané de la page, écrit à la fin de chaque passage complet ("" : pas d'instantané).
	PageDir string
	// Passage : ce que lance le passage automatique (« run », « check », "" : inconnu), pour l'instantané de la page.
	Passage string
	// Patient : lancé par le minuteur, il peut attendre quelques minutes la fin de l'heure de GitHub. À la main, personne ne doit attendre.
	Patient bool
	// DockerConfig : dossier des identifiants de registre de l'outil, pour la commande `dockbump login` de la page.
	DockerConfig string
	// Tool : l'outil lui-même, pour annoncer ou installer sa nouvelle version (nil : rien n'est vérifié).
	Tool *Tool
}

// Skipped : service écarté d'office.
type Skipped struct{ Name, Reason string }

// Eval est le verdict d'évaluation d'un service.
type Eval struct {
	Svc          *config.Service
	Status       string // uptodate | pending | skipped | error
	Kind         string // pour skipped : hold | stopped | pinned | absent | local ; pour error : kindGone ou ""
	Detail       string
	Ref          string
	Remote       string
	OldImageID   string
	OldDigest    string    // digest de l'image en cours (le premier connu), pour dire d'où l'on part
	OldName      string    // nom du conteneur avant la mise à jour ("" : inconnu)
	Baseline     *baseline // ports de l'ancien conteneur, relevés juste avant la mise à jour
	FirstSeen    int64
	Eligible     bool
	FailedBefore bool
	Fast         bool // raccourci par un avis de sécurité confirmé
	Urgent       bool // avis critique : ignore aussi la fenêtre horaire
	SecIDs       []string
	SecVersion   string
	AdvPub       int64 // publication (epoch) de l'avis le plus récent qui justifie l'accélération
	// Dépôt GitHub détecté (avis et notes de release) quand la configuration n'en donne pas.
	Repo       string
	RepoLevel  sources.Level
	RepoSource string
	RepoOthers []string
	// Rempli par la vérification après mise à jour : image et nom du conteneur recréé, ce qui a été vérifié (ou la
	// raison de l'échec). Lus pour le journal.
	NewImageID, Container, VerifyText string
	// TagWatch : ce que l'étiquette du compose ne prendra jamais (version à changer à la main, majeure plus récente).
	TagWatch TagWatch
	// Applied : une mise à jour a été tentée pendant cette vérification (réussie ou non : dite dans « Faites »). OutOfWindow : prête
	// en auto, mais hors de la fenêtre horaire.
	Applied, OutOfWindow bool
}

// advisoryRepos : dépôts dont on lit les avis : ceux de la configuration, sinon le dépôt détecté (certain ou probable).
func (e *Eval) advisoryRepos() []string {
	if len(e.Svc.Advisories) > 0 {
		return e.Svc.Advisories
	}
	if e.Repo != "" {
		return []string{e.Repo}
	}
	return nil
}

// notesRepos : dépôts dont on lit les notes de release : release_notes_repos, sinon les dépôts des avis.
func (e *Eval) notesRepos() []string {
	if len(e.Svc.ReleaseNotesRepos) > 0 {
		return e.Svc.ReleaseNotesRepos
	}
	return e.advisoryRepos()
}

// fastAllowed : le raccourci du délai de sécurité n'est permis que sur un dépôt sûr : écrit dans la configuration,
// ou détecté au niveau « certain ». Un dépôt « probable » ne donne que des alertes.
func (e *Eval) fastAllowed() bool {
	return len(e.Svc.Advisories) > 0 || e.RepoLevel == sources.Certain
}

// hurried : le délai réduit s'applique à ce correctif de sécurité ; sinon, il attend le délai normal comme toute nouvelle version.
func (e *Eval) hurried() bool {
	return e.Fast && e.Svc.SecurityPolicy == "fast" && e.fastAllowed()
}

// Updater fait un passage.
type Updater struct {
	cfg      *config.Config
	run      dockerx.Runner
	notifier *notify.Notifier
	state    *state.State
	now      func() int64
	sleep    func(time.Duration)
	log      func(string)
	http     func(string) int
	port     func(string) smoke.PortResult
	minutes  func() int
	persist  bool
	ghGet    github.GetFunc
	head     func(string) int
	registry RegistryInfo
	stacks   map[string]*state.Stack
	skipped  []Skipped
	pageDir  string
	passage  string
	patient  bool
	// startOfPass : début du passage en cours (pour reconnaître les événements du journal écrits par ce passage).
	startOfPass int64
	// dockerConfig : voir Deps.DockerConfig.
	dockerConfig string
	tool         *Tool
	toolError    string // pourquoi ce passage n'a pas pu installer la nouvelle version de l'outil ("" : pas d'échec)

	alertsOn bool
	// Alertes et « prêt » du rapport en cours : inscrits dans l'état seulement si l'envoi réussit.
	pendingKeys  []string
	pendingReady []string
	report       *notify.Report
	// notes : service -> {avis cité (en minuscules) -> (release, lien)}
	notes map[string]map[string][2]string
	// lastEvals : les évaluations du dernier passage (pour la page).
	lastEvals []*Eval
	// plugins : service Traefik -> plugins déclarés, tels que la veille les a vus pendant cette vérification (pour la page).
	plugins map[string][]PluginInfo
	// catalog : réponses du catalogue des plugins Traefik pendant cette vérification (lien -> code HTTP).
	catalog map[string]int
	// pluginJobs : plugins prêts à installer pendant cette vérification (plugins en auto, contrôles passés), dans l'ordre.
	pluginJobs []pluginJob
	// issuesFrom : dépôt de plugin -> début de la période d'issues d'une surveillance en cours pendant cette vérification.
	issuesFrom map[string]int64
	// view : la vue du passage en cours (check, run) ; doing : ce que la mise à jour en cours a fait (vérification,
	// nettoyage), pour sa ligne dans « Faites ».
	view  *View
	doing []string
	// github : les requêtes faites à GitHub pendant cette vérification.
	github *githubPass
}

func localMinutes() int {
	t := time.Now()
	return t.Hour()*60 + t.Minute()
}

// New crée un Updater.
func New(d Deps) *Updater {
	u := &Updater{cfg: d.Cfg, run: d.Run, notifier: d.Notifier, state: d.State, now: d.Now, sleep: d.Sleep, log: d.Log,
		http: d.HTTP, port: d.Port, minutes: d.Minutes, persist: !d.NoSave, ghGet: d.GHGet, head: d.Head, registry: d.Registry, report: notify.NewReport(),
		stacks: d.Stacks, skipped: d.Skipped, pageDir: d.PageDir, passage: d.Passage, patient: d.Patient, dockerConfig: d.DockerConfig, tool: d.Tool}
	if u.now == nil {
		u.now = func() int64 { return time.Now().Unix() }
	}
	if u.sleep == nil {
		u.sleep = time.Sleep
	}
	if u.log == nil {
		u.log = func(m string) { fmt.Println(m) }
	}
	if u.http == nil {
		u.http = smoke.Default
	}
	if u.port == nil {
		u.port = smoke.DefaultPort
	}
	if u.minutes == nil {
		u.minutes = localMinutes
	}
	if u.ghGet == nil {
		u.ghGet = github.Get
	}
	if u.head == nil {
		u.head = headStatus
	}
	if u.registry == nil {
		u.registry = noFinder{}
	}
	return u
}

func (u *Updater) held(svc *config.Service) bool {
	return u.state.HasHold(svc.Name) || (svc.Group != "" && u.state.HasHold(svc.Group)) || (svc.Stack != "" && u.state.HasHold(svc.Stack))
}

func (u *Updater) saveState() error {
	if u.persist {
		return u.state.Save()
	}
	return nil
}

// ── commandes docker ────────────────────────────────────────────────────────

func (u *Updater) sh(argv ...string) dockerx.Result {
	return u.run.Run(argv, false, dockerx.DefaultRunTimeout)
}

func (u *Updater) mutate(timeout time.Duration, argv ...string) dockerx.Result {
	return u.run.Run(argv, true, timeout)
}

// base : début de toute commande compose du service, avec ce que Compose a utilisé pour créer ses conteneurs (projet,
// dossier, fichiers, fichiers d'environnement : étiquettes du conteneur).
func base(svc *config.Service) []string {
	argv := []string{"docker", "compose"}
	if svc.Project != "" {
		argv = append(argv, "-p", svc.Project)
	}
	argv = append(argv, "--project-directory", svc.ComposeDir)
	for _, f := range svc.ComposeFiles {
		argv = append(argv, "-f", f)
	}
	for _, f := range svc.EnvFiles {
		argv = append(argv, "--env-file", f)
	}
	return argv
}

func with(prefix []string, more ...string) []string {
	return append(append([]string{}, prefix...), more...)
}

func (u *Updater) containerID(svc *config.Service) (string, error) {
	r := u.sh(with(base(svc), "ps", "-q", "--all", svc.Service)...)
	if r.RC != 0 {
		return "", errf("Docker Compose ne répond pas : %s", textutil.Truncate(textutil.Strip(r.Err), 200))
	}
	if f := textutil.Fields(r.Out); len(f) > 0 {
		return f[0], nil
	}
	return "", nil
}

// containerStatus : état du conteneur et son nom (sans le « / » de tête de docker).
func (u *Updater) containerStatus(cid string) (string, string, error) {
	r := u.sh("docker", "inspect", "--format", "{{.State.Status}}|{{.Name}}", cid)
	first, name, _ := strings.Cut(r.Out, "|")
	status := textutil.CleanText(first, 30)
	if r.RC != 0 || status == "" {
		return "", "", errf("docker inspect du conteneur a échoué")
	}
	return status, containerName(name), nil
}

func containerName(raw string) string {
	return textutil.CleanText(strings.TrimPrefix(textutil.Strip(raw), "/"), 128)
}

func (u *Updater) imageRef(svc *config.Service) (string, error) {
	r := u.sh(with(base(svc), "config", "--format", "json")...)
	if r.RC != 0 {
		return "", errf("fichier compose non valide : %s", textutil.Truncate(textutil.Strip(r.Err), 200))
	}
	// Jamais la sortie de `compose config` dans un message : elle contient l'environnement du service.
	notFound := errf("le service %s n'existe pas dans le fichier compose, ou n'indique pas d'image", svc.Service)
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.Out), &doc); err != nil {
		return "", notFound
	}
	services, ok := doc["services"].(map[string]any)
	if !ok {
		return "", notFound
	}
	entry, ok := services[svc.Service].(map[string]any)
	if !ok {
		return "", notFound
	}
	image, ok := entry["image"]
	if !ok {
		return "", notFound
	}
	if s, ok := image.(string); ok {
		return s, nil
	}
	return fmt.Sprint(image), nil
}

// remoteDigest : digest de niveau supérieur de l'étiquette (celui qu'enregistre `docker pull`).
//
// buildx : on lit le manifeste brut (`--raw`, sans télécharger les attestations) et on le hache ; c'est exactement le
// digest que le registre annonce. regctl : `regctl image digest` (requête HEAD).
func (u *Updater) remoteDigest(ref string) (string, error) {
	repo, tag, _ := textutil.SplitRef(ref)
	full := repo + ":" + tag
	if u.cfg.Settings.RegistryTool == "buildx" {
		rc, raw, errText := u.run.RunBytes([]string{"docker", "buildx", "imagetools", "inspect", full, "--raw"}, dockerx.DefaultBytesTimeout)
		if rc != 0 || !bytes.HasPrefix(bytes.TrimLeft(raw, " \t\n\r\v\f"), []byte("{")) || len(raw) > maxManifest {
			why := textutil.Truncate(textutil.Strip(errText), 150)
			if why == "" {
				why = "sortie inattendue"
			}
			return "", errf("le registre ne répond pas pour %s (%s)", full, why)
		}
		sum := sha256.Sum256(raw)
		return "sha256:" + hex.EncodeToString(sum[:]), nil
	}
	r := u.run.Run([]string{"regctl", "image", "digest", full}, false, dockerx.DefaultBytesTimeout)
	out := textutil.Strip(r.Out)
	if r.RC != 0 || !digestRE.MatchString(out) {
		why := textutil.Truncate(textutil.Strip(r.Err), 150)
		if why == "" {
			why = "sortie inattendue"
		}
		return "", errf("le registre ne répond pas pour %s (%s)", full, why)
	}
	return out, nil
}

func (u *Updater) localState(cid string) (string, []string, error) {
	r := u.sh("docker", "inspect", "--format", "{{.Image}}", cid)
	imageID := textutil.Strip(r.Out)
	if r.RC != 0 || imageID == "" {
		return "", nil, errf("docker inspect du conteneur a échoué")
	}
	r = u.sh("docker", "image", "inspect", "--format", "{{json .RepoDigests}}", imageID)
	var digests []string
	var raw any
	if json.Unmarshal([]byte(r.Out), &raw) == nil {
		if list, ok := raw.([]any); ok {
			for _, d := range list {
				if s, ok := d.(string); ok {
					if _, after, found := strings.Cut(s, "@"); found {
						digests = append(digests, after)
					}
				}
			}
		}
	}
	return imageID, digests, nil
}

// ── évaluation ──────────────────────────────────────────────────────────────

func (u *Updater) evaluate(svc *config.Service) *Eval {
	e, err := u.evaluateErr(svc)
	if err != nil {
		var ue *Error
		if errors.As(err, &ue) {
			return &Eval{Svc: svc, Status: "error", Kind: ue.Kind, Detail: ue.Msg}
		}
		return &Eval{Svc: svc, Status: "error", Detail: err.Error()}
	}
	return e
}

func (u *Updater) evaluateErr(svc *config.Service) (*Eval, error) {
	if u.held(svc) {
		return &Eval{Svc: svc, Status: "skipped", Kind: "hold", Detail: "en pause"}, nil
	}
	if svc.Problem != "" {
		return nil, errf("%s", svc.Problem)
	}
	cid, err := u.containerID(svc)
	if err != nil {
		return nil, err
	}
	if cid == "" {
		// Erreur et non simple « ignoré » : un `down` partiel ou une pile mal désignée ne doit pas passer inaperçu.
		// Signalé une fois (comme toute erreur) ; `hold` le fait taire si le service est retiré exprès. La commande
		// conseillée reprend tous les `-f` : un simple `docker compose up -d` recréerait une pile à plusieurs fichiers de travers.
		return nil, &Error{Kind: kindGone, Msg: fmt.Sprintf("aucun conteneur n'existe pour ce service. "+
			"Pour le recréer : %s. Si c'est voulu : sudo dockbump hold %s", strings.Join(with(base(svc), "up", "-d", svc.Service), " "), svc.Name)}
	}
	status, name, err := u.containerStatus(cid)
	if err != nil {
		return nil, err
	}
	if !contains(runningStates, status) {
		// un service arrêté (volontairement) n'est touché en rien : ni registre, ni mise à jour, ni veille, ni nettoyage
		return &Eval{Svc: svc, Status: "skipped", Kind: "stopped", Detail: fmt.Sprintf("conteneur arrêté (%s), non vérifié", status)}, nil
	}
	ref, err := u.imageRef(svc)
	if err != nil {
		return nil, err
	}
	_, tag, pinned := textutil.SplitRef(ref)
	if pinned != "" {
		return &Eval{Svc: svc, Status: "skipped", Kind: "pinned", Detail: "image épinglée : sa version est figée dans le fichier compose", Ref: ref}, nil
	}
	if textutil.IsFloating(tag) && svc.Mode == "auto" {
		u.log(fmt.Sprintf("  avertissement : %s suit le tag flottant « %s » ; préférez un tag de version mineure", svc.Name, tag))
		u.add(secCheck, Fact{Mark: MarkWarn, Who: svc.Name, Text: "installation automatique avec le tag « " + textutil.CleanText(tag, 40) + " », qui peut changer de version majeure. Préférez un tag comme « 1.2 »"})
	}
	remote, err := u.remoteDigest(ref)
	if err != nil {
		if ok, aerr := u.registry.Available(ref); aerr == nil && !ok {
			if built, _ := dockerx.Origin(u.run, ref); built {
				return localImage(svc, ref), nil
			}
			// Ni une panne ni une erreur à répéter : le registre ne connaît pas l'image (construite sur l'hôte, ou privée
			// sans identifiants lisibles par l'outil). Rien à surveiller ; dit une fois et dans l'état des services.
			why := "image introuvable sur son registre : elle est privée, ou construite sur ce serveur"
			u.alert(quiet(svc), []string{"absent:" + svc.Name + ":" + ref}, "Service non vérifié : "+svc.Name, why, "info", "Information", "info")
			return &Eval{Svc: svc, Status: "skipped", Kind: "absent", Detail: why, Ref: ref}, nil
		}
		return nil, err
	}
	imageID, local, err := u.localState(cid)
	if err != nil {
		return nil, err
	}
	if len(local) == 0 {
		return localImage(svc, ref), nil
	}
	if contains(local, remote) {
		return &Eval{Svc: svc, Status: "uptodate", Ref: ref, Remote: remote, OldImageID: imageID, OldDigest: local[0], OldName: name}, nil
	}
	now := u.now()
	rec := u.state.Get(ref)
	if rec == nil || rec.Digest != remote {
		rec = &state.Image{Digest: remote, FirstSeen: now}
		u.state.Put(ref, rec)
	}
	first := rec.FirstSeen
	return &Eval{Svc: svc, Status: "pending", Ref: ref, Remote: remote, OldImageID: imageID, OldDigest: local[0], OldName: name,
		FirstSeen: first, Eligible: !scheduled(svc) || now-first >= svc.Cooldown-early(svc.Cooldown), FailedBefore: rec.Failed}, nil
}

// early : de combien une vérification peut devancer la fin d'un délai. Une heure pile les sépare, mais elles n'examinent pas toujours une
// application à la même seconde : sans cette marge, une version vue à 2 h 12 avec un délai de 5 h attendrait parfois 8 h 12.
func early(delay int64) int64 { return min(5*60, delay/12) }

// localImage : l'image vient de ce serveur, il n'y a aucune nouvelle version à y chercher.
func localImage(svc *config.Service, ref string) *Eval {
	return &Eval{Svc: svc, Status: "skipped", Kind: "local", Detail: "image locale, absente des registres", Ref: ref}
}

// scheduled : l'outil installera lui-même la nouvelle version, une fois le délai passé (auto). Dans les autres modes rien
// n'est programmé : elle est disponible dès qu'elle est vue, le délai ne joue pas.
func scheduled(svc *config.Service) bool { return svc.Mode == "auto" }

func short(digest string) string { return textutil.Slice(digest, 7, 19) }

func (u *Updater) describe(e *Eval) string {
	n := e.Svc.Name
	switch e.Status {
	case "uptodate":
		return n + ": à jour"
	case "skipped", "error":
		word := "ignoré"
		if e.Status == "error" {
			word = "ERREUR"
		}
		return fmt.Sprintf("%s: %s — %s", n, word, e.Detail)
	}
	age := u.now() - e.FirstSeen
	if e.FailedBefore {
		return fmt.Sprintf("%s: nouvelle image %s déjà tentée sans succès — attend une autre version ou `now`", n, short(e.Remote))
	}
	sec := ""
	if e.Fast {
		sec = fmt.Sprintf(" [CORRECTIF DE SÉCURITÉ %s → %s]", strings.Join(e.SecIDs, ", "), e.SecVersion)
	}
	if !scheduled(e.Svc) {
		return fmt.Sprintf("%s: nouvelle image %s disponible (vue depuis %s), mode %s%s", n, short(e.Remote), textutil.FmtDuration(age), e.Svc.Mode, sec)
	}
	if e.Eligible {
		return fmt.Sprintf("%s: nouvelle image %s prête (vue depuis %s), mode %s%s", n, short(e.Remote), textutil.FmtDuration(age), e.Svc.Mode, sec)
	}
	if e.hurried() {
		left := max(0, u.readyAt(e)-u.now())
		return fmt.Sprintf("%s: nouvelle image %s différée%s — encore %s (délai de sécurité)", n, short(e.Remote), sec, textutil.FmtDuration(left))
	}
	left := e.Svc.Cooldown - age
	return fmt.Sprintf("%s: nouvelle image %s différée%s — encore %s sur %s", n, short(e.Remote), sec, textutil.FmtDuration(left), textutil.FmtDuration(e.Svc.Cooldown))
}

func (u *Updater) cleanupState(evals []*Eval) {
	keep := map[string]bool{}
	for _, e := range evals {
		if e.Status == "pending" || ((e.Status == "error" || e.Status == "skipped") && e.Ref != "") {
			keep[e.Ref] = true
		}
	}
	for ref := range u.state.Images {
		if !keep[ref] {
			u.state.Drop(ref)
		}
	}
}

// readyAt : un correctif de sécurité attend `security_cooldown` après la plus tardive de deux dates : première
// observation de l'image et publication de l'avis. Un avis tout neuf ne déclenche donc rien d'instantané.
func (u *Updater) readyAt(e *Eval) int64 {
	return max(e.FirstSeen, e.AdvPub) + e.Svc.SecurityCooldown
}

func itoa(n int) string { return strconv.Itoa(n) }

func readTokenFile(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return textutil.Strip(string(b))
}

const dockerxDefault = dockerx.DefaultRunTimeout

func sortStrings(s []string) { sort.Strings(s) }
