package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/fakeworld"
	"github.com/Bloopps/dockbump/internal/github"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/smoke"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

const day = 86400

// M : un dictionnaire de configuration (service ou réglages).
type M = map[string]any

func manifest(n int) []byte { return fakeworld.Manifest(n) }
func dg(n int) string       { return fakeworld.DG(n) }

// id : identifiant de l'image que le faux « docker pull » donne au digest n.
func id(n int) string { return "id-" + dg(n)[7:19] }

type clock struct{ t int64 }

func (c *clock) now() int64 { return c.t }
func (c *clock) days(n float64) {
	c.t += int64(math.Round(n * day))
}

type post struct {
	url     string
	body    []byte
	headers map[string]string
}

// content : champ « content » d'un message Discord.
func (p post) content() string {
	var m map[string]any
	if err := json.Unmarshal(p.body, &m); err != nil {
		return string(p.body)
	}
	s, _ := m["content"].(string)
	return s
}

type ghReply struct {
	code int
	body any
	etag string
}

type ghCall struct{ url, token, etag string }

// env : l'équivalent de la classe Base des tests Python.
type env struct {
	t         *testing.T
	tmp       string
	logs      []string
	posts     []post
	clock     *clock
	sleeps    []time.Duration
	world     *fakeworld.World
	minutes   int
	httpCodes map[string]int
	urlFile   string
	statePath string
	gh, ghRel map[string]ghReply
	// ghGlobal : avis de la base globale, par GHSA (absent : 404).
	ghGlobal map[string]ghReply
	// ghIssues : issues par dépôt ; heads : réponses du catalogue des plugins Traefik (absent : 200) ; headCalls :
	// liens demandés au catalogue.
	ghIssues  map[string]ghReply
	heads     map[string]int
	headCalls []string
	ghCalls   []ghCall
	// Registre simulé pour les versions par empreinte : "image:étiquette@digest" -> version (absent : aucune
	// étiquette ne correspond). nil : pas de registre branché.
	vers     map[string]string
	verErr   error // panne du registre
	verCalls []string
	tagErr   error             // panne du registre pour les étiquettes
	digCalls []string          // étiquettes demandées au registre
	hubDesc  map[string]string // image (telle que dans le compose) -> description Docker Hub
	hubErr   error             // panne de Docker Hub
	hubCalls []string          // descriptions demandées à Docker Hub
	absent   map[string]bool   // images que le registre ne connaît pas (Available faux)
	// ghLimit : GitHub compte ses requêtes comme le vrai (60 par heure pleine depuis la première), et chacune met deux secondes à lui arriver.
	ghLimit          bool
	ghStart, ghCount int64
	patient          bool // lancé par le minuteur : peut attendre la fin de cette heure
	// ghLong : dépôts aux notes très longues ; au-delà de ce nombre de releases, la réponse dépasse la limite de lecture.
	ghLong map[string]int
	// ports : « ip:port » -> réponses successives (la dernière reste) ; absent : fermé. portCalls : adresses sondées.
	ports     map[string][]smoke.PortResult
	portCalls []string
	// toolRel : dernière release de l'outil ; tool : l'outil donné au cœur (nil : aucun).
	toolRel ghReply
	tool    *Tool
}

type fakeFinder struct{ b *env }

func (f fakeFinder) VersionOf(image, digest string) (registry.Match, error) {
	f.b.verCalls = append(f.b.verCalls, image+"@"+digest)
	if f.b.verErr != nil {
		return registry.Match{}, f.b.verErr
	}
	if v, ok := f.b.vers[image+"@"+digest]; ok {
		return registry.Match{Version: v, Tag: v}, nil
	}
	return registry.Match{}, registry.ErrNoMatch
}

func (f fakeFinder) Description(image string) (string, error) {
	f.b.hubCalls = append(f.b.hubCalls, image)
	if f.b.hubErr != nil {
		return "", f.b.hubErr
	}
	return f.b.hubDesc[image], nil
}

func (f fakeFinder) Available(image string) (bool, error) {
	if f.b.absent == nil {
		return false, errors.New("registre non simulé")
	}
	return !f.b.absent[image], nil
}

// TagDigest : l'empreinte de l'image que le faux registre range sous cette référence ("" : étiquette inconnue).
func (f fakeFinder) TagDigest(image string) (string, error) {
	f.b.digCalls = append(f.b.digCalls, image)
	if f.b.tagErr != nil {
		return "", f.b.tagErr
	}
	raw, ok := f.b.world.Registry[image]
	if !ok {
		return "", nil
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func (b *env) finder() RegistryInfo {
	if b.vers == nil && b.verErr == nil && b.hubDesc == nil && b.hubErr == nil && b.absent == nil && b.tagErr == nil {
		return nil
	}
	return fakeFinder{b}
}

func newBase(t *testing.T) *env {
	t.Helper()
	b := &env{t: t, tmp: t.TempDir(), clock: &clock{t: 1_000_000}, world: fakeworld.New(), minutes: 180,
		httpCodes: map[string]int{}, ports: map[string][]smoke.PortResult{}, gh: map[string]ghReply{}, ghRel: map[string]ghReply{}, ghGlobal: map[string]ghReply{},
		ghIssues: map[string]ghReply{}, heads: map[string]int{}, ghLong: map[string]int{}}
	b.urlFile = filepath.Join(b.tmp, "notify_url")
	if err := os.WriteFile(b.urlFile, []byte("https://discord.test/api/webhooks/1/SECRET-TOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.statePath = filepath.Join(b.tmp, "state", "state.json")
	return b
}

func (b *env) log(m string) { b.logs = append(b.logs, m) }

// sleep : rien n'attend pour de vrai. L'horloge n'avance que pour un GitHub qui compte comme le vrai.
func (b *env) sleep(d time.Duration) {
	b.sleeps = append(b.sleeps, d)
	if b.ghLimit {
		b.clock.t += int64(d / time.Second)
	}
}

// port : sonde de port simulée (jamais de vrai réseau).
func (b *env) port(addr string) smoke.PortResult {
	b.portCalls = append(b.portCalls, addr)
	seq := b.ports[addr]
	if len(seq) == 0 {
		return smoke.PortResult{}
	}
	r := seq[0]
	if len(seq) > 1 {
		b.ports[addr] = seq[1:]
	}
	return r
}

func (b *env) logtext() string { return strings.Join(b.logs, "\n") }

func (b *env) ghGet(url, token, etag string) (int, any, string) {
	b.ghCalls = append(b.ghCalls, ghCall{url, token, etag})
	if b.ghLimit {
		b.clock.t += 2
		if b.clock.t >= b.ghStart+3600 {
			b.ghStart, b.ghCount = b.clock.t, 0
		}
		if b.ghCount++; b.ghCount > 60 {
			return 429, nil, ""
		}
	}
	var rep ghReply
	var ok bool
	if strings.HasSuffix(url, "/repos/Bloopps/dockbump/releases/latest") { // l'outil lui-même
		if b.toolRel.code == 200 && etag != "" && etag == b.toolRel.etag {
			return 304, nil, etag
		}
		return b.toolRel.code, b.toolRel.body, b.toolRel.etag
	}
	if _, ghsa, isGlobal := strings.Cut(url, "/advisories/"); isGlobal && !strings.Contains(url, "/repos/") {
		rep, ok = b.ghGlobal[ghsa]
		if !ok {
			return 404, nil, ""
		}
		if rep.code == 200 && etag != "" && etag == rep.etag {
			return 304, nil, rep.etag
		}
		return rep.code, rep.body, rep.etag
	}
	if repoPath, tag, isTag := strings.Cut(strings.SplitN(url, "/repos/", 2)[1], "/releases/tags/"); isTag {
		// release d'une étiquette (détection du dépôt) : cherchée dans la liste des releases du dépôt
		rep, ok = b.ghRel[repoPath]
		if !ok {
			return 404, nil, ""
		}
		if rep.code != 200 {
			return rep.code, nil, ""
		}
		list, _ := rep.body.([]any)
		for _, r := range list {
			if m, _ := r.(M); m["tag_name"] == tag {
				return 200, m, ""
			}
		}
		return 404, nil, ""
	}
	if repo, _, isIssues := strings.Cut(strings.SplitN(url, "/repos/", 2)[1], "/issues?"); isIssues {
		rep, ok = b.ghIssues[repo]
	} else if _, page, isList := strings.Cut(url, "/releases?per_page="); isList {
		repo := strings.SplitN(strings.SplitN(url, "/repos/", 2)[1], "/releases", 2)[0]
		rep, ok = b.ghRel[repo]
		n, err := strconv.Atoi(page)
		if err != nil {
			b.t.Fatalf("adresse inattendue : %s", url)
		}
		if most := b.ghLong[repo]; most > 0 && n > most {
			return github.TooLarge, nil, ""
		}
		if list, _ := rep.body.([]any); len(list) > n {
			rep.body = list[:n]
		}
	} else {
		repo := strings.SplitN(strings.SplitN(url, "/repos/", 2)[1], "/security-advisories", 2)[0]
		rep, ok = b.gh[repo]
	}
	if !ok {
		rep = ghReply{code: 404}
	}
	if rep.code == 200 && etag != "" && etag == rep.etag {
		return 304, nil, rep.etag
	}
	return rep.code, rep.body, rep.etag
}

// head : faux catalogue des plugins Traefik (200 sauf réponse donnée).
func (b *env) head(url string) int {
	b.headCalls = append(b.headCalls, url)
	if c, ok := b.heads[url]; ok {
		return c
	}
	return 200
}

// mk : options de make.
type mk struct {
	Settings M
	Tool     string
	Dry      bool
	NoSave   bool
	Fmt      string
	// PageDir : dossier de l'instantané de la page ("" : aucun).
	PageDir string
	// DockerConfig : dossier des identifiants de registre (commande login de la page).
	DockerConfig string
}

// tryConfig construit la configuration du cœur à partir de dictionnaires : clés des réglages et des services du cœur
// (le fichier de choix, lui, est lu et testé dans config et plan). Une clé inconnue est une faute de frappe du test.
func tryConfig(settings M, services []M) (*config.Config, error) {
	cfg := &config.Config{Settings: config.DefaultSettings()}
	st := &cfg.Settings
	for _, k := range sortedM(settings) {
		v := settings[k]
		var err error
		switch k {
		case "state_file":
			st.StateFile = v.(string)
		case "lock_file":
			st.LockFile = v.(string)
		case "notify_url_file":
			st.NotifyURLFile = v.(string)
		case "notify_format":
			st.NotifyFormat = v.(string)
		case "registry_tool":
			st.RegistryTool = v.(string)
		case "settle_seconds":
			st.SettleSeconds = v.(int)
		case "health_timeout":
			st.HealthTimeout = v.(int)
		case "default_cooldown":
			st.DefaultCooldown, err = dur(v)
		case "window":
			st.Window = v.(string)
		case "github_api":
			st.GithubAPI = v.(string)
		case "github_token_file":
			st.GithubTokenFile = v.(string)
		case "advisory_poll":
			st.AdvisoryPoll, err = dur(v)
		case "advisory_lookback":
			st.AdvisoryLookback, err = dur(v)
		case "version_label":
			st.VersionLabel = v.(string)
		case "cleanup":
			b, ok := v.(bool)
			if !ok {
				err = fmt.Errorf("cleanup : booléen attendu")
			}
			st.Cleanup = b
		default:
			err = fmt.Errorf("réglage de test inconnu : %s", k)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, m := range services {
		s, err := testService(*st, m)
		if err != nil {
			return nil, err
		}
		cfg.Services = append(cfg.Services, s)
	}
	return cfg, nil
}

func sortedM(m M) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func dur(v any) (int64, error) {
	switch x := v.(type) {
	case int:
		return int64(x), nil
	case string:
		return textutil.ParseDuration(x)
	}
	return 0, fmt.Errorf("durée de test illisible : %v", v)
}

func joinDir(dir, f string) string {
	if f == "" || strings.HasPrefix(f, "/") {
		return f
	}
	return strings.TrimRight(dir, "/") + "/" + f
}

// testService : un service du cœur, avec les défauts des réglages (délai, fenêtre, nettoyage…).
func testService(st config.Settings, m M) (*config.Service, error) {
	s := &config.Service{Mode: "notify", Cooldown: st.DefaultCooldown, HealthTimeout: st.HealthTimeout, MinSeverity: "high",
		SecurityPolicy: "fast", SecurityCooldown: 6 * 3600, Cleanup: st.Cleanup}
	window := st.Window
	for _, k := range sortedM(m) {
		v := m[k]
		var err error
		switch k {
		case "name":
			s.Name = v.(string)
		case "compose_dir":
			s.ComposeDir = v.(string)
		case "service":
			s.Service = v.(string)
		case "compose_files":
			for _, f := range v.([]string) {
				s.ComposeFiles = append(s.ComposeFiles, joinDir(m["compose_dir"].(string), f))
			}
		case "mode":
			s.Mode = v.(string)
		case "cooldown":
			s.Cooldown, err = dur(v)
		case "group":
			s.Group = v.(string)
		case "stack":
			s.Stack, s.Project = v.(string), v.(string)
		case "health_timeout":
			s.HealthTimeout = v.(int)
		case "window":
			window = v.(string)
		case "smoke_url":
			s.SmokeURL = v.(string)
		case "smoke_expect":
			s.SmokeExpect = v.([]int)
		case "advisories":
			s.Advisories = v.([]string)
		case "min_severity":
			s.MinSeverity = v.(string)
		case "security_cooldown":
			s.SecurityCooldown, err = dur(v)
		case "security_policy":
			s.SecurityPolicy = v.(string)
		case "cleanup":
			b, ok := v.(bool)
			if !ok {
				err = fmt.Errorf("cleanup : booléen attendu")
			}
			s.Cleanup = b
		case "release_notes":
			s.ReleaseNotes = v.(bool)
		case "release_notes_repos":
			s.ReleaseNotesRepos = v.([]string)
		case "release_notes_ignore":
			s.ReleaseNotesIgnore = v.([]string)
			for _, p := range s.ReleaseNotesIgnore {
				re, cerr := config.CompileIgnore(p)
				if cerr != nil {
					return nil, cerr
				}
				s.IgnoreRE = append(s.IgnoreRE, re)
			}
		case "traefik_config":
			s.TraefikConfig = joinDir(m["compose_dir"].(string), v.(string))
		case "plugins":
			s.PluginsMode = v.(string)
		default:
			err = fmt.Errorf("clé de service de test inconnue : %s", k)
		}
		if err != nil {
			return nil, err
		}
	}
	w, err := textutil.ParseWindow(window)
	if err != nil {
		return nil, err
	}
	s.Window = w
	return s, nil
}

func parseConfig(t *testing.T, settings M, services []M) *config.Config {
	t.Helper()
	cfg, err := tryConfig(settings, services)
	if err != nil {
		t.Fatalf("configuration de test invalide : %v", err)
	}
	return cfg
}

func (b *env) make(services []M, o ...mk) *Updater {
	b.t.Helper()
	var opt mk
	if len(o) > 0 {
		opt = o[0]
	}
	if opt.Tool == "" {
		opt.Tool = "buildx"
	}
	if opt.Fmt == "" {
		opt.Fmt = "discord"
	}
	st := M{"state_file": b.statePath, "lock_file": filepath.Join(b.tmp, "lock"), "notify_url_file": b.urlFile,
		"notify_format": opt.Fmt, "registry_tool": opt.Tool, "settle_seconds": 7}
	for k, v := range opt.Settings {
		st[k] = v
	}
	cfg := parseConfig(b.t, st, services)
	b.world.Dry = opt.Dry
	notifier := notify.New(b.urlFile, opt.Fmt, b.log, opt.Dry)
	notifier.Post = func(url string, body []byte, headers map[string]string) error {
		b.posts = append(b.posts, post{url, body, headers})
		return nil
	}
	s, err := state.Load(b.statePath)
	if err != nil {
		b.t.Fatal(err)
	}
	return New(Deps{Cfg: cfg, Run: b.world, Notifier: notifier, State: s, Now: b.clock.now,
		Sleep: b.sleep, Patient: b.patient, Log: b.log,
		HTTP: func(url string) int { return b.httpCodes[url] }, Head: b.head, Port: b.port, Minutes: func() int { return b.minutes },
		NoSave: opt.NoSave, GHGet: b.ghGet, Registry: b.finder(), PageDir: opt.PageDir, DockerConfig: opt.DockerConfig, Tool: b.tool})
}

// svc : un service « traefik » par défaut, complété par kw.
func svc(kw M) M { return svcN("traefik", "/stack/traefik", "", kw) }

func svcN(name, dir, service string, kw M) M {
	if service == "" {
		service = name
	}
	d := M{"name": name, "compose_dir": dir, "service": service, "mode": "auto"}
	for k, v := range kw {
		d[k] = v
	}
	return d
}

func (b *env) traefik() string {
	return b.world.Add("traefik", "/stack/traefik", "traefik", "traefik:v3.6", 1)
}

func (b *env) newRemote(n int) { b.world.Registry["traefik:v3.6"] = manifest(n) }

func (b *env) cmds(prefix ...string) [][]string { return b.world.Cmds(prefix...) }

// ── assertions ──────────────────────────────────────────────────────────────

func (b *env) eq(got, want any, msg ...string) {
	b.t.Helper()
	if !reflect.DeepEqual(got, want) {
		b.t.Errorf("obtenu %#v, attendu %#v %s", got, want, strings.Join(msg, " "))
	}
}

func (b *env) in(needle, hay string, msg ...string) {
	b.t.Helper()
	if !strings.Contains(hay, needle) {
		b.t.Errorf("%q absent de :\n%s\n%s", needle, hay, strings.Join(msg, " "))
	}
}

func (b *env) notIn(needle, hay string, msg ...string) {
	b.t.Helper()
	if strings.Contains(hay, needle) {
		b.t.Errorf("%q présent dans :\n%s\n%s", needle, hay, strings.Join(msg, " "))
	}
}

func (b *env) regex(pattern, hay string) {
	b.t.Helper()
	if !regexp.MustCompile(pattern).MatchString(hay) {
		b.t.Errorf("%q ne correspond pas à :\n%s", pattern, hay)
	}
}

func (b *env) ok(cond bool, msg ...string) {
	b.t.Helper()
	if !cond {
		b.t.Errorf("condition fausse : %s", strings.Join(msg, " "))
	}
}

// cycle lance un passage et échoue le test sur une erreur inattendue.
func (b *env) cycle(u *Updater, apply bool, names ...string) int {
	b.t.Helper()
	rc, err := u.Cycle(apply, names, false)
	if err != nil {
		b.t.Fatalf("Cycle : %v", err)
	}
	return rc
}

func (b *env) nowCmd(u *Updater, yes bool, names ...string) int {
	b.t.Helper()
	rc, err := u.NowCmd(names, yes)
	if err != nil {
		b.t.Fatalf("NowCmd : %v", err)
	}
	return rc
}

func (b *env) hold(u *Updater, on bool, names ...string) {
	b.t.Helper()
	if _, err := u.Hold(names, on); err != nil {
		b.t.Fatalf("Hold : %v", err)
	}
}

func (b *env) allPosts() string {
	var parts []string
	for _, p := range b.posts {
		parts = append(parts, p.content())
	}
	return strings.Join(parts, " ")
}

func ups(w *fakeworld.World) []string {
	out := []string{}
	for _, u := range w.Ups {
		out = append(out, u.Service)
	}
	return out
}

func (b *env) containerImage(dir, service string) string {
	return b.world.Containers[fakeworld.Key{Dir: dir, Service: service}].ImageID
}

// wrapRunner remplace Run d'un monde simulé (les autres méthodes restent celles du monde).
type wrapRunner struct {
	*fakeworld.World
	run func(argv []string, mutating bool, timeout time.Duration) dockerx.Result
}

func (w wrapRunner) Run(argv []string, mutating bool, timeout time.Duration) dockerx.Result {
	return w.run(argv, mutating, timeout)
}

func regexpMatch(pattern, s string) bool { return regexp.MustCompile(pattern).MatchString(s) }
