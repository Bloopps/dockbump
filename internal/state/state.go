// Package state gère l'état mémorisé entre deux passages (digests vus, pauses, erreurs, caches GitHub, alertes).
//
// Le fichier est un objet JSON indenté d'un espace, clés triées, écrit de façon atomique. Les structures déclarent leurs
// champs dans l'ordre alphabétique de leurs clés JSON : deux états égaux donnent le même fichier, octet pour octet.
package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// Error est une erreur d'état (état illisible ou invalide) : code de sortie 1.
type Error struct {
	Msg string
	// Kind : cause que la page explique à part ("" : le message suffit).
	Kind string
}

func (e *Error) Error() string { return e.Msg }

// Image est ce qu'on sait d'une image candidate : digest vu, depuis quand, avertie, déjà essayée sans succès.
type Image struct {
	Digest    string `json:"digest"`
	Failed    bool   `json:"failed"`
	FirstSeen int64  `json:"first_seen"`
	// Fixes : failles de la version en cours que cette image corrige, comptées au dernier passage (pour le journal).
	Fixes    int  `json:"fixes,omitempty"`
	Notified bool `json:"notified"`
}

// Feed est le cache d'une liste GitHub (avis ou releases) pour un dépôt. Les champs vides (err, etag, full, ok)
// sont omis : en Python ils sont absents ou à zéro, ce que les deux versions lisent de la même façon.
type Feed[T any] struct {
	Err     int    `json:"err,omitempty"` // dernier code d'échec (0 : réseau)
	Etag    string `json:"etag,omitempty"`
	Fetched int64  `json:"fetched"`
	Full    int64  `json:"full,omitempty"` // releases : dernière synchronisation complète
	Items   []T    `json:"items"`
	Ok      bool   `json:"ok,omitempty"`
	// More : issues : la dernière page lue était pleine, il peut en manquer.
	More bool `json:"more,omitempty"`
	// Since : issues : début de la période demandée (paramètre « since ») ; une autre période se relit en entier.
	Since int64 `json:"since,omitempty"`
	// Tried : dernier essai sans réponse utilisable ; Fetched garde la date de ce qu'on a vraiment lu.
	Tried int64 `json:"tried,omitempty"`
}

// Failed : la dernière lecture a échoué ; ce qui est gardé date d'avant.
func (f *Feed[T]) Failed() bool { return f.Err != 0 || f.Tried != 0 }

// GithubUse : ce que l'outil demande à GitHub, pour rester sous sa limite (60 requêtes par heure et par adresse sans jeton).
type GithubUse struct {
	Calls []GithubCalls `json:"calls,omitempty"` // requêtes de l'heure en cours ; elle commence à la première
	Late  []string      `json:"late,omitempty"`  // listes reportées, la plus ancienne d'abord : les premières à lire
	Lists int           `json:"lists,omitempty"` // listes que demandent les applications suivies
}

// GithubCalls : des requêtes comptées ensemble, et la date de la première.
type GithubCalls struct {
	At int64 `json:"at"`
	N  int   `json:"n"`
}

// githubHour : GitHub compte par heure pleine, à partir de la première requête. Passé ce temps, tout est oublié d'un coup, et la requête
// suivante commence une nouvelle heure.
const githubHour = 3600

// CountGithub ajoute une requête à l'heure en cours, ou en commence une.
func (s *State) CountGithub(now int64) {
	if s.Github == nil {
		s.Github = &GithubUse{}
	}
	g := s.Github
	if s.GithubEnds(now) == 0 {
		g.Calls = []GithubCalls{{At: now}}
	}
	g.Calls[len(g.Calls)-1].N++
}

// GithubEnds : quand finit l'heure en cours. 0 : aucune, la prochaine requête en commence une.
func (s *State) GithubEnds(now int64) int64 {
	if s.Github == nil || len(s.Github.Calls) == 0 {
		return 0
	}
	first := s.Github.Calls[0].At
	if now < first || now >= first+githubHour {
		return 0
	}
	return first + githubHour
}

// GithubCalled : requêtes faites pendant l'heure en cours.
func (s *State) GithubCalled(now int64) int {
	n := 0
	if s.GithubEnds(now) != 0 {
		for _, c := range s.Github.Calls {
			n += c.N
		}
	}
	return n
}

// Version est une version retrouvée d'après l'empreinte d'une image (étiquette versionnée de même empreinte sur le
// registre). V vide : aucune étiquette ne correspondait à cette date.
type Version struct {
	At int64  `json:"at"`
	V  string `json:"v,omitempty"`
}

// Repo est le dépôt GitHub détecté pour un service (avis, notes de release), et pour quelle image.
type Repo struct {
	At     int64    `json:"at"`
	Digest string   `json:"digest"` // empreinte de l'image en cours lors de la détection
	Level  string   `json:"level"`
	Others []string `json:"others,omitempty"`
	Repo   string   `json:"repo,omitempty"`
	Source string   `json:"source,omitempty"`
}

// Types des entrées du journal.
const (
	JournalDone    = "faite"      // mise à jour appliquée et vérifiée par l'outil
	JournalFailed  = "echec"      // mise à jour tentée sans succès
	JournalBack    = "retour"     // retour à la version précédente (revert)
	JournalOutside = "hors-outil" // l'image a changé sans que l'outil y soit pour quelque chose
)

// Limites du journal : 30 jours, 200 entrées.
const (
	JournalKeep = 30 * 86400
	JournalMax  = 200
)

// JournalEntry est un événement de mise à jour d'un service. Les champs sont dans l'ordre alphabétique de leurs clés.
// From et To : versions avant et après, dans le sens du temps (pour un retour : la version quittée, puis celle
// retrouvée). Les identifiants (…_id) sont ceux des images sur l'hôte, les empreintes (…_digest) celles du registre :
// l'identifiant sert à reconnaître l'image en cours, l'empreinte à la retirer du registre quand l'image locale a été
// supprimée par le nettoyage.
type JournalEntry struct {
	At        int64  `json:"at"`
	Container string `json:"container,omitempty"`
	// Failed : un retour (revert) qui a échoué.
	Failed bool `json:"failed,omitempty"`
	// Fixed : failles que la mise à jour a corrigées (0 : aucune, ou pas comptées).
	Fixed      int    `json:"fixed,omitempty"`
	From       string `json:"from,omitempty"`
	FromDigest string `json:"from_digest,omitempty"`
	FromID     string `json:"from_id,omitempty"`
	// Intact : l'échec n'a rien modifié (tirage ou étiquetage impossible) : le conteneur n'a pas bougé.
	Intact bool `json:"intact,omitempty"`
	// Name : « pile/service ».
	Name string `json:"name"`
	// Ref : référence d'image du compose au moment de l'événement.
	Ref   string `json:"ref,omitempty"`
	Stack string `json:"stack,omitempty"`
	// Text : ce qui a été vérifié, ou la raison de l'échec (nettoyé et borné).
	Text     string `json:"text,omitempty"`
	To       string `json:"to,omitempty"`
	ToDigest string `json:"to_digest,omitempty"`
	ToID     string `json:"to_id,omitempty"`
	Type     string `json:"type"`
}

// PluginEvent est une installation de plugin Traefik faite par l'outil, réussie ou non, ou un retour (clé
// « plugin_journal », mêmes limites que le journal des images). Les champs sont dans l'ordre alphabétique de leurs clés.
// Journal à part : celui des images sert au retour d'une image et à la page, qu'une entrée de plugin fausserait.
type PluginEvent struct {
	At int64 `json:"at"`
	// Back : échec, ce que la remise de la configuration d'avant a donné (Text : la raison de l'échec).
	Back string `json:"back,omitempty"`
	// Backup, Hash : copie de la configuration statique d'avant et son empreinte sha256.
	Backup string `json:"backup,omitempty"`
	// Failed : un retour (revert --plugin) qui a échoué.
	Failed bool   `json:"failed,omitempty"`
	From   string `json:"from"`
	Hash   string `json:"hash,omitempty"`
	// Name : service Traefik (« pile/service ») ; Plugin : nom du plugin dans la configuration.
	Name   string `json:"name"`
	Plugin string `json:"plugin"`
	Repo   string `json:"repo,omitempty"`
	// Restored : échec dont la configuration d'avant a été remise, Traefik vérifié ensuite.
	Restored bool   `json:"restored,omitempty"`
	Text     string `json:"text,omitempty"`
	To       string `json:"to"`
	Type     string `json:"type"` // JournalDone, JournalFailed, JournalBack
}

// PluginFail est une version de plugin dont l'installation automatique a échoué : jamais réessayée (clé
// « plugin_failed », sans limite de durée ; oubliée quand la version déclarée l'atteint).
type PluginFail struct {
	At      int64  `json:"at"`
	Name    string `json:"name"`
	Plugin  string `json:"plugin"`
	Version string `json:"version"`
}

// PluginFailMax : au plus autant de versions en échec gardées (les plus anciennes oubliées).
const PluginFailMax = 100

// Stack : ce qu'on retient d'une pile suivie : ses services suivis (pour annoncer les nouveaux une seule fois) et son
// dernier emplacement connu (pour la retrouver quand plus aucun conteneur n'en donne l'adresse).
type Stack struct {
	EnvFiles []string `json:"env_files,omitempty"`
	Files    []string `json:"files,omitempty"`
	Services []string `json:"services"`
	WorkDir  string   `json:"work_dir,omitempty"`
}

// ToolRelease est la dernière release publiée de l'outil. Ready : l'heure depuis laquelle ses fichiers n'ont plus bougé.
type ToolRelease struct {
	Etag    string `json:"etag,omitempty"`
	Fetched int64  `json:"fetched"`
	Ready   int64  `json:"ready"`
	Tag     string `json:"tag"`
}

// ToolDone est la dernière installation de l'outil par lui-même : la page la dit pendant 24 h.
type ToolDone struct {
	At   int64  `json:"at"`
	From string `json:"from"`
	To   string `json:"to"`
}

// State est l'état complet. Les champs sont dans l'ordre alphabétique de leurs clés JSON.
type State struct {
	Advisories map[string]*Feed[textutil.Advisory] `json:"advisories"`
	Alerts     map[string]int64                    `json:"alerts"`
	Errors     map[string]string                   `json:"errors"`
	// Github : requêtes faites à GitHub (omis avant la première).
	Github *GithubUse `json:"github,omitempty"`
	// GlobalAdvisories : avis de la base globale de GitHub cités par des notes de release, par GHSA (omis quand vide).
	// Entrée trouvée : Items à un avis ; Err 404 : avis non publié, redemandé après un jour.
	GlobalAdvisories map[string]*Feed[textutil.Advisory] `json:"global_advisories,omitempty"`
	Holds            []string                            `json:"holds"`
	// IgnoredIssues : issues de dépôts de plugins Traefik que le propriétaire a écartées (« propriétaire/dépôt#N », dépôt
	// en minuscules) : elles ne bloquent plus et ne sont plus signalées (omis quand vide).
	IgnoredIssues []string          `json:"ignored_issues,omitempty"`
	Images        map[string]*Image `json:"images"`
	// Issues : issues GitHub des dépôts de plugins Traefik dont une version est examinée, par dépôt (omis quand vide).
	Issues map[string]*Feed[textutil.Issue] `json:"issues,omitempty"`
	// Journal : les mises à jour faites, échouées ou annulées, et les changements hors outil (omis quand vide).
	Journal []JournalEntry `json:"journal,omitempty"`
	// PluginFailed : versions de plugins Traefik jamais réessayées (omis quand vide).
	PluginFailed []PluginFail `json:"plugin_failed,omitempty"`
	// PluginJournal : installations de plugins Traefik (omis quand vide).
	PluginJournal []PluginEvent                      `json:"plugin_journal,omitempty"`
	Releases      map[string]*Feed[textutil.Release] `json:"releases"`
	// Repos : service -> dépôt GitHub détecté (omis quand vide).
	Repos  map[string]*Repo `json:"repos,omitempty"`
	Schema int              `json:"schema"`
	// Seen : service -> identifiant de l'image en cours au dernier passage, pour reconnaître un changement fait hors de
	// l'outil (omis quand vide).
	Seen map[string]string `json:"seen_images,omitempty"`
	// Stacks : pile suivie -> services connus et dernier emplacement (omis quand vide).
	Stacks map[string]*Stack `json:"stacks,omitempty"`
	// Tool : dernière version publiée de l'outil lui-même (omis quand elle n'a pas été lue).
	Tool *ToolRelease `json:"tool,omitempty"`
	// ToolDone : dernière installation de l'outil par lui-même (omis s'il n'y en a pas eu).
	ToolDone *ToolDone `json:"tool_done,omitempty"`
	// Versions : image@empreinte -> version retrouvée (omis quand vide : un état sans ce cache reste identique).
	Versions map[string]*Version `json:"versions,omitempty"`

	path string
	// migratedFrom : version lue dans le fichier quand elle était plus ancienne (-1 : rien à migrer).
	migratedFrom int
}

// CurrentSchema est la version du format d'état que cette version de l'outil écrit (clé « schema » ; absente = 0).
// Un changement de format non lisible tel quel ajoute une entrée à migrations et incrémente CurrentSchema.
const CurrentSchema = 6

// migrations[i] fait passer l'état de la version i à i+1. 0 -> 1 : la clé « schema » apparaît, rien d'autre ne change.
// 1 -> 2 : les services s'appellent désormais « pile/service » ; ce qui était rangé par nom de service (pauses,
// erreurs connues, alertes, dépôts détectés) est oublié. Ce qui est rangé par image ou par dépôt (première observation
// des images, avis, releases, versions) reste valable et est gardé. L'ancien fichier est copié (state.json.v1.bak).
// 2 -> 3 : les avis gardent la version qui les corrige (champ « patched »). Les listes d'avis déjà en cache ne l'ont
// pas, et une réponse « inchangée » (ETag) ne la leur apporterait jamais : leur ETag et leur date de lecture sont
// oubliés, la liste est relue en entier au prochain passage.
// 3 -> 4 : même chose, car la lecture de « patched_versions » a changé (la forme « >= 0.20.0 » des avis d'un dépôt
// n'était pas lue) : les listes mémorisées avec la lecture précédente sont relues en entier.
// 4 -> 5 : les releases gardent la ligne qui annonce une rupture (champ « breaking ») ; celles déjà en cache ne l'ont
// pas : leur ETag et leurs dates de lecture sont oubliés, la liste est relue en entier (30 releases).
// 5 -> 6 : les avis sont découpés en une plage par branche (« 9.0.2, 8.1.6 ») : les listes mémorisées sont relues en entier.
var migrations = []func(s *State) error{
	func(s *State) error { return nil },
	func(s *State) error {
		s.Holds, s.Errors, s.Alerts, s.Repos = []string{}, map[string]string{}, map[string]int64{}, map[string]*Repo{}
		return nil
	},
	func(s *State) error {
		for _, f := range s.Advisories {
			f.Etag, f.Fetched = "", 0
		}
		return nil
	},
	func(s *State) error {
		for _, f := range s.Advisories {
			f.Etag, f.Fetched = "", 0
		}
		return nil
	},
	func(s *State) error {
		for _, f := range s.Releases {
			f.Etag, f.Fetched, f.Full = "", 0, 0
		}
		return nil
	},
	func(s *State) error {
		for _, f := range s.Advisories {
			f.Etag, f.Fetched = "", 0
		}
		return nil
	},
}

func (s *State) init() {
	if s.Advisories == nil {
		s.Advisories = map[string]*Feed[textutil.Advisory]{}
	}
	if s.Alerts == nil {
		s.Alerts = map[string]int64{}
	}
	if s.Errors == nil {
		s.Errors = map[string]string{}
	}
	if s.GlobalAdvisories == nil {
		s.GlobalAdvisories = map[string]*Feed[textutil.Advisory]{}
	}
	if s.Holds == nil {
		s.Holds = []string{}
	}
	if s.Images == nil {
		s.Images = map[string]*Image{}
	}
	if s.Issues == nil {
		s.Issues = map[string]*Feed[textutil.Issue]{}
	}
	if s.Releases == nil {
		s.Releases = map[string]*Feed[textutil.Release]{}
	}
	if s.Versions == nil {
		s.Versions = map[string]*Version{}
	}
	if s.Repos == nil {
		s.Repos = map[string]*Repo{}
	}
	if s.Stacks == nil {
		s.Stacks = map[string]*Stack{}
	}
	if s.Seen == nil {
		s.Seen = map[string]string{}
	}
}

// Load lit l'état ; un fichier absent donne un état vide.
func Load(path string) (*State, error) {
	s := &State{path: path, migratedFrom: -1, Schema: CurrentSchema}
	s.init()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	unreadable := &Error{Msg: fmt.Sprintf("L'historique de dockbump est illisible : %s\nPour repartir d'un historique vide :\n  sudo mv %s %s.illisible", path, path, path)}
	if errors.Is(err, fs.ErrPermission) { // le fichier va bien : rien à déplacer
		return nil, &Error{Msg: fmt.Sprintf("L'historique de dockbump n'est lisible que par root : %s\nRelancez la commande avec sudo.", path)}
	}
	if err != nil {
		return nil, unreadable
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		var generic any
		if json.Unmarshal(data, &generic) == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide : %s", path)} // JSON valide, mais pas un objet
		}
		return nil, unreadable
	}
	version := 0
	if raw, ok := top["schema"]; ok {
		if json.Unmarshal(raw, &version) != nil || version < 0 {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (schema) : %s", path)}
		}
		if version > CurrentSchema {
			return nil, &Error{Msg: fmt.Sprintf("L'historique a été écrit par une version plus récente de dockbump (format %d, attendu : %d au plus).\nPour mettre dockbump à jour :\n  sudo dockbump update", version, CurrentSchema)}
		}
	}
	for _, f := range []struct {
		key string
		dst any
	}{{"images", &s.Images}, {"issues", &s.Issues}, {"holds", &s.Holds}, {"errors", &s.Errors}, {"advisories", &s.Advisories}, {"global_advisories", &s.GlobalAdvisories}, {"alerts", &s.Alerts}, {"releases", &s.Releases}, {"versions", &s.Versions}, {"repos", &s.Repos}, {"stacks", &s.Stacks}, {"journal", &s.Journal}, {"ignored_issues", &s.IgnoredIssues}, {"plugin_failed", &s.PluginFailed}, {"plugin_journal", &s.PluginJournal}, {"seen_images", &s.Seen}, {"github", &s.Github}, {"tool", &s.Tool}, {"tool_done", &s.ToolDone}} {
		raw, ok := top[f.key]
		if !ok {
			continue
		}
		// « null » n'est ni un objet ni une liste : refusé comme tout mauvais type (comme en Python).
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, f.dst) != nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (%s) : %s", f.key, path)}
		}
	}
	s.init()
	// Un élément « null » dans une table (images, caches) est un état invalide.
	for _, v := range s.Images {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (images) : %s", path)}
		}
	}
	for _, v := range s.Versions {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (versions) : %s", path)}
		}
	}
	for _, v := range s.Repos {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (repos) : %s", path)}
		}
	}
	for _, v := range s.Stacks {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (stacks) : %s", path)}
		}
	}
	for _, v := range s.Advisories {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (advisories) : %s", path)}
		}
		if v.Items == nil {
			v.Items = []textutil.Advisory{}
		}
	}
	for _, v := range s.GlobalAdvisories {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (global_advisories) : %s", path)}
		}
		if v.Items == nil {
			v.Items = []textutil.Advisory{}
		}
	}
	for _, v := range s.Releases {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (releases) : %s", path)}
		}
		if v.Items == nil {
			v.Items = []textutil.Release{}
		}
	}
	for _, v := range s.Issues {
		if v == nil {
			return nil, &Error{Msg: fmt.Sprintf("Historique de dockbump non valide (issues) : %s", path)}
		}
		if v.Items == nil {
			v.Items = []textutil.Issue{}
		}
	}
	// Format plus ancien : migré en mémoire ; l'ancien fichier est copié (path.vN.bak) à la première écriture.
	if version < CurrentSchema {
		for v := version; v < CurrentSchema; v++ {
			if err := migrations[v](s); err != nil {
				return nil, &Error{Msg: fmt.Sprintf("Conversion de l'historique impossible (format %d vers %d) : %v", v, v+1, err)}
			}
		}
		s.migratedFrom = version
	}
	s.Schema = CurrentSchema
	return s, nil
}

// Path est le fichier d'état.
func (s *State) Path() string { return s.path }

// Get renvoie l'enregistrement d'une image, ou nil.
func (s *State) Get(ref string) *Image { return s.Images[ref] }

// Put enregistre une image.
func (s *State) Put(ref string, img *Image) { s.Images[ref] = img }

// Drop oublie une image.
func (s *State) Drop(ref string) { delete(s.Images, ref) }

// Marshal produit le JSON du fichier d'état : indenté d'un espace, clés triées, sans retour à la ligne final, ASCII
// seulement (comme json.dump de Python).
func (s *State) Marshal() ([]byte, error) {
	s.init()
	for _, f := range s.Advisories {
		if f.Items == nil {
			f.Items = []textutil.Advisory{}
		}
	}
	for _, f := range s.GlobalAdvisories {
		if f.Items == nil {
			f.Items = []textutil.Advisory{}
		}
	}
	for _, f := range s.Releases {
		if f.Items == nil {
			f.Items = []textutil.Release{}
		}
	}
	for _, f := range s.Issues {
		if f.Items == nil {
			f.Items = []textutil.Issue{}
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return escapeNonASCII(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

// escapeNonASCII écrit \uXXXX (minuscules, paires de substitution) pour tout caractère non ASCII ; en JSON, ils ne
// peuvent se trouver que dans des chaînes.
func escapeNonASCII(b []byte) []byte {
	var out bytes.Buffer
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		switch {
		case r < 0x80:
			out.WriteByte(b[0])
		case r >= 0x10000:
			r -= 0x10000
			fmt.Fprintf(&out, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
		b = b[size:]
	}
	return out.Bytes()
}

// Save écrit l'état de façon atomique : fichier temporaire dans le même dossier, droits 600, renommage.
func (s *State) Save() error {
	s.Schema = CurrentSchema
	data, err := s.Marshal()
	if err != nil {
		return err
	}
	if s.migratedFrom >= 0 {
		if old, err := os.ReadFile(s.path); err == nil {
			if err := os.WriteFile(fmt.Sprintf("%s.v%d.bak", s.path, s.migratedFrom), old, 0o600); err != nil {
				return fmt.Errorf("Sauvegarde de l'historique impossible, rien n'est écrit : %w", err)
			}
		}
		s.migratedFrom = -1
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".state-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	ok = true
	return nil
}

// AddJournal ajoute un événement, puis oublie les plus anciens (30 jours, 200 au plus).
func (s *State) AddJournal(e JournalEntry, now int64) {
	s.Journal = append(s.Journal, e)
	s.PruneJournal(now)
}

// PruneJournal oublie les entrées de plus de 30 jours, puis les plus anciennes au-delà de 200.
func (s *State) PruneJournal(now int64) {
	kept := s.Journal[:0:0]
	for _, e := range s.Journal {
		if now-e.At <= JournalKeep {
			kept = append(kept, e)
		}
	}
	if len(kept) > JournalMax {
		kept = kept[len(kept)-JournalMax:]
	}
	s.Journal = kept
}

// JournalOf donne les entrées d'un service (« pile/service »), de la plus ancienne à la plus récente.
func (s *State) JournalOf(name string) []JournalEntry {
	var out []JournalEntry
	for _, e := range s.Journal {
		if e.Name == name {
			out = append(out, e)
		}
	}
	return out
}

// AddPluginEvent ajoute une installation de plugin, puis oublie les plus anciennes (30 jours, 200 au plus).
func (s *State) AddPluginEvent(e PluginEvent, now int64) {
	kept := s.PluginJournal[:0:0]
	for _, old := range append(s.PluginJournal, e) {
		if now-old.At <= JournalKeep {
			kept = append(kept, old)
		}
	}
	if len(kept) > JournalMax {
		kept = kept[len(kept)-JournalMax:]
	}
	s.PluginJournal = kept
}

// PluginFailedAt dit si l'installation automatique de cette version du plugin a déjà échoué (0 : jamais), et quand.
func (s *State) PluginFailedAt(name, plugin, version string) int64 {
	for _, f := range s.PluginFailed {
		if f.Name == name && f.Plugin == plugin && f.Version == version {
			return f.At
		}
	}
	return 0
}

// AddPluginFail retient une version en échec (une fois), au plus PluginFailMax.
func (s *State) AddPluginFail(f PluginFail) {
	if s.PluginFailedAt(f.Name, f.Plugin, f.Version) != 0 {
		return
	}
	s.PluginFailed = append(s.PluginFailed, f)
	if len(s.PluginFailed) > PluginFailMax {
		s.PluginFailed = s.PluginFailed[len(s.PluginFailed)-PluginFailMax:]
	}
}

// DropPluginFails oublie les versions en échec d'un plugin pour lesquelles reached dit vrai (version déclarée atteinte).
func (s *State) DropPluginFails(name, plugin string, reached func(version string) bool) {
	kept := s.PluginFailed[:0:0]
	for _, f := range s.PluginFailed {
		if f.Name == name && f.Plugin == plugin && reached(f.Version) {
			continue
		}
		kept = append(kept, f)
	}
	s.PluginFailed = kept
}

// IssueKey : clé d'une issue dans IgnoredIssues (dépôt en minuscules : GitHub ne distingue pas la casse).
func IssueKey(repo string, n int) string { return fmt.Sprintf("%s#%d", strings.ToLower(repo), n) }

// IssueIgnored dit si le propriétaire a écarté cette issue.
func (s *State) IssueIgnored(repo string, n int) bool {
	return slices.Contains(s.IgnoredIssues, IssueKey(repo, n))
}

// IgnoreIssue écarte une issue (on) ou la remet (off) ; vrai si la liste a changé.
func (s *State) IgnoreIssue(repo string, n int, on bool) bool {
	k := IssueKey(repo, n)
	i := slices.Index(s.IgnoredIssues, k)
	switch {
	case on && i < 0:
		s.IgnoredIssues = append(s.IgnoredIssues, k)
		return true
	case !on && i >= 0:
		s.IgnoredIssues = slices.Delete(s.IgnoredIssues, i, i+1)
		return true
	}
	return false
}

// HasHold dit si un nom (service ou groupe) est en pause.
func (s *State) HasHold(name string) bool {
	for _, h := range s.Holds {
		if h == name {
			return true
		}
	}
	return false
}
