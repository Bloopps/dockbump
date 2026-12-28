// Package page définit l'instantané que la page web lit : ce que le dernier passage complet (check, run) a trouvé,
// déjà composé pour l'affichage. Une seule définition, écrite par l'outil (internal/updater) et lue par `dockbump
// page`. Le navigateur ne calcule que ce qui dépend de l'heure (décomptes, « depuis … », fuseau, géométrie de la frise).
//
// Règles :
//   - les heures sont des secondes epoch UTC ;
//   - tout lien est construit ici à partir d'un identifiant validé par expression régulière, jamais recopié d'un texte
//     extérieur ; un identifiant invalide donne un lien vide, et la page n'affiche pas de lien vide ;
//   - rien de secret : ni URL de webhook, ni jeton GitHub, ni environnement, ni sortie de `docker compose config`, ni
//     contenu de la configuration.
package page

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Schema est le numéro de format de l'instantané. Une page qui reçoit un autre numéro l'annonce au lieu de dessiner.
const Schema = 4

// Dir est le sous-dossier du dossier d'état qui contient l'instantané : le serveur de la page n'y voit que lui.
const Dir = "page"

// File est le nom du fichier de l'instantané.
const File = "page.json"

// Nature d'une application, ou d'un élément de sa fiche, de la plus pressante à la moins pressante : elle donne le groupe
// de la page, l'icône et la couleur.
const (
	KindFail  = "fail"  // mise à jour, ou retour en arrière, en échec
	KindIssue = "issue" // issue GitHub depuis une installation ; dans une fiche : installation d'un plugin bloquée
	KindGrave = "grave" // faille grave ou critique
	KindSec   = "sec"   // autre faille connue
	KindNew   = "new"   // nouvelle version, à installer soi-même
	KindAuto  = "auto"  // nouvelle version, que l'outil installera
	KindPart  = "part"  // suivi incomplet : ce que l'outil ne peut pas surveiller tout seul
	KindHold  = "hold"  // en pause
	KindOK    = "ok"    // à jour
)

// Rank : rang d'une nature (0 : la plus pressante).
var Rank = map[string]int{KindFail: 0, KindIssue: 1, KindGrave: 2, KindSec: 3, KindNew: 4, KindAuto: 5, KindPart: 6, KindHold: 7, KindOK: 8}

// Morceaux d'une phrase ou d'une réponse de fiche (Part.K). Les trois derniers portent une heure (At) : le navigateur les
// écrit et les tient à jour, tout le reste est composé par l'outil.
const (
	PartText  = "text"  // texte
	PartTag   = "tag"   // tag Docker, adresse : chasse fixe
	PartLink  = "link"  // lien (T : texte, URL)
	PartRed   = "red"   // texte rouge
	PartAmber = "amber" // texte orange
	PartGreen = "green" // texte vert
	PartBreak = "br"    // retour à la ligne
	PartIn    = "in"    // « dans 4 h 10 », puis « au prochain passage » une fois l'heure passée
	PartSince = "since" // « 3 j » : durée écoulée
	PartClock = "clock" // « demain à 02:07 »
)

// Gravités d'une faille (VItem.Sev). « unknown » : gravité non publiée.
const (
	SevCritical = "critical"
	SevHigh     = "high"
	SevMedium   = "medium"
	SevLow      = "low"
	SevUnknown  = "unknown"
)

// Tons de la réponse en tête de page (Verdict.Tone) et ses icônes (Verdict.Icon).
const (
	ToneRed   = "red"   // échec, ou correctif d'une faille grave à installer
	ToneSec   = "sec"   // sécurité
	ToneAmber = "amber" // issue signalée
	ToneBlue  = "blue"  // nouvelles versions
	ToneGreen = "green" // rien à faire

	IconFail   = "x"
	IconShield = "shield"
	IconWarn   = "warn"
	IconUp     = "up"
	IconCheck  = "check"
)

// Snapshot : l'instantané complet.
type Snapshot struct {
	Schema int `json:"schema"`
	// Start, End : début et fin du passage. Cmd : « check » ou « run ». Exit : code de sortie (1 : un service en erreur
	// ou une mise à jour échouée, pas une panne de l'outil : une panne n'écrit pas d'instantané).
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Cmd   string `json:"cmd"`
	Exit  int    `json:"exit"`
	// Verdict : la réponse en tête de page.
	Verdict Verdict `json:"verdict"`
	// Apps : les applications dans l'ordre de la page.
	Apps []App `json:"apps"`
	// Plan : les installations que l'outil fera tout seul et dont l'heure est connue, la première d'abord (frise).
	Plan []Event `json:"plan,omitempty"`
	// Off : ce que l'outil ne suit pas, volontairement.
	Off *Off `json:"off,omitempty"`
	// Settings : réglages communs, en fragments courts pour le pied de page. Jamais l'adresse des notifications.
	Settings []string `json:"settings,omitempty"`
	// Timer : ce que le minuteur de l'outil disait à la fin du passage, lu par l'outil lui-même (en root). Absent si
	// systemd n'a pas répondu : la page n'en dit alors rien.
	Timer *Timer `json:"timer,omitempty"`
}

// Timer : l'état du minuteur à la fin du passage. La page ne lit pas systemd (l'utilisateur éphémère de son unité n'a pas
// accès à D-Bus sur certains serveurs) : l'heure du prochain passage prévu suffit à voir qu'un passage manque.
type Timer struct {
	// Active : ActiveState du minuteur (« active »…).
	Active string `json:"active,omitempty"`
	// Next : prochain passage prévu (secondes epoch UTC) ; absent si le minuteur n'en a pas (arrêté).
	Next int64 `json:"next,omitempty"`
	// Mode : ce que lance le passage automatique : « run » (suit les choix) ou « check » (observe : rien n'est installé ni
	// annoncé) ; absent si inconnu.
	Mode string `json:"mode,omitempty"`
}

// Verdict : la réponse en tête de page, une phrase et au plus un complément. Count : ce qu'il y a à faire, pour le titre de
// l'onglet (0 : rien).
type Verdict struct {
	Tone  string `json:"tone"`
	Icon  string `json:"icon"`
	Title string `json:"title"`
	Parts []Part `json:"parts,omitempty"`
	Count int    `json:"count,omitempty"`
}

// Ver : la colonne des versions : « From → To », « nouvelle image » (Img : version illisible), ou la version en place (Cur).
type Ver struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	Cur  string `json:"cur,omitempty"`
	Img  bool   `json:"img,omitempty"`
}

// App : une ligne de la page (une pile Compose suivie) et sa fiche.
type App struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Ver
	// Tag : le tag du compose, quand c'est tout ce que la fiche aurait à dire : la ligne le montre, et il n'y a pas de fiche.
	Tag string `json:"tag,omitempty"`
	// Say : la phrase de la ligne, en fragments courts (« quoi », puis « quand »). Vide : à jour, rien à dire. Halt : la
	// phrase à montrer quand l'outil ne tourne plus (absente : la même).
	Say  [][]Part `json:"say,omitempty"`
	Halt [][]Part `json:"halt,omitempty"`
	// Sig : signature stable (sans rien qui dépende de l'heure) : la page la compare à la visite précédente pour le point
	// « nouveau ».
	Sig   string `json:"sig"`
	Sheet *Sheet `json:"sheet,omitempty"`
}

// Sheet : la fiche d'une application : ce qu'il y a à faire, puis « libellé → réponse », puis le reste. Items : les
// services et plugins qui ont quelque chose à dire, quand il y en a plusieurs. Rest : ceux qui n'ont rien à dire ; Plain :
// toute l'application est à jour (la liste s'appelle alors « Services »).
type Sheet struct {
	Swap  *Swap     `json:"swap,omitempty"`
	Acts  []Command `json:"acts,omitempty"`
	Items []Item    `json:"items,omitempty"`
	Rows  []Row     `json:"rows,omitempty"`
	Rest  []Svc     `json:"rest,omitempty"`
	Plain bool      `json:"plain,omitempty"`
}

// Item : un service ou un plugin dans la fiche d'une application qui en a plusieurs.
type Item struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Ver
	Say  [][]Part  `json:"say,omitempty"`
	Halt [][]Part  `json:"halt,omitempty"`
	Swap *Swap     `json:"swap,omitempty"`
	Rows []Row     `json:"rows,omitempty"`
	Acts []Command `json:"acts,omitempty"`
}

// Swap : un tag, ou la version d'un plugin, à changer à la main : quoi et où (Label), l'ancienne valeur, la nouvelle, et la
// commande qui suit. From et To sont ce qui est écrit, et à écrire, dans le fichier : jamais une version remise en forme.
type Swap struct {
	Label string `json:"label"`
	From  string `json:"from"`
	To    string `json:"to"`
	Cmd   string `json:"cmd,omitempty"`
}

// Row : une ligne de fiche « libellé → réponse » : des morceaux de texte, des failles (pastilles qui s'ouvrent), des issues,
// ou l'historique. Plan : la ligne annonce une installation, elle n'a plus de sens quand l'outil ne tourne plus.
type Row struct {
	Label  string  `json:"label,omitempty"`
	Parts  []Part  `json:"parts,omitempty"`
	Vulns  *Vulns  `json:"vulns,omitempty"`
	Issues []Issue `json:"issues,omitempty"`
	Hist   []Hist  `json:"hist,omitempty"`
	Plan   bool    `json:"plan,omitempty"`
}

// Part : un morceau de phrase ou de réponse. At : heure (secondes epoch) des morceaux que le navigateur tient à jour.
type Part struct {
	K   string `json:"k"`
	T   string `json:"t,omitempty"`
	URL string `json:"url,omitempty"`
	At  int64  `json:"at,omitempty"`
}

// Vulns : des failles rangées par version qui les corrige, de la plus ancienne à la plus récente. Of : dépôt supposé, quand
// l'outil n'est pas sûr que ces failles soient celles de l'application.
type Vulns struct {
	Of     string   `json:"of,omitempty"`
	Groups []VGroup `json:"groups"`
}

// VGroup : les failles qu'une version corrige (Version vide : inconnue), le lien de sa release, et les identifiants que ses
// notes citent sans avis lisible.
type VGroup struct {
	Version string   `json:"version,omitempty"`
	Notes   string   `json:"notes,omitempty"`
	Items   []VItem  `json:"items,omitempty"`
	Cited   []string `json:"cited,omitempty"`
}

// VItem : une faille. Title est le titre d'origine de l'avis (anglais), nettoyé et borné à 200 caractères. URL : page
// de l'avis. CVEURL : page cve.org du CVE, quand il existe.
type VItem struct {
	Sev    string `json:"sev"`
	Title  string `json:"title"`
	GHSA   string `json:"ghsa,omitempty"`
	URL    string `json:"url,omitempty"`
	CVE    string `json:"cve,omitempty"`
	CVEURL string `json:"cve_url,omitempty"`
	Dep    string `json:"dep,omitempty"`
}

// Issue : une issue GitHub d'un plugin. After : bug corrigé après cette version (vide : issue ouverte).
type Issue struct {
	N     int    `json:"n"`
	Title string `json:"title"`
	URL   string `json:"url,omitempty"`
	After string `json:"after,omitempty"`
}

// Hist : une ligne d'historique.
type Hist struct {
	At   int64  `json:"at"`
	Text string `json:"text"`
}

// Svc : un service ou un plugin qui n'a rien à dire : nom, version, tag.
type Svc struct {
	Name string `json:"name"`
	Ver  string `json:"ver,omitempty"`
	Tag  string `json:"tag,omitempty"`
}

// Command : une action : son nom, une ou deux commandes à copier dans l'ordre, et le chemin à suivre ensuite dans le menu
// (« homepage › Réglages avancés › Dépôt GitHub »).
type Command struct {
	Label string   `json:"label"`
	Cmds  []string `json:"cmds"`
	Then  []string `json:"then,omitempty"`
}

// Event : une installation prévue. Name : ce que la frise écrit ; App : la ligne à ouvrir.
type Event struct {
	App  string `json:"app"`
	Name string `json:"name"`
	At   int64  `json:"at"`
	Sec  bool   `json:"sec,omitempty"`
	Ver
}

// Off : ce qui n'est pas suivi : un résumé, puis chaque application ou service avec sa raison.
type Off struct {
	Sum   string    `json:"sum"`
	Items []OffItem `json:"items"`
}

// OffItem : une application ou un service, et pourquoi il n'est pas suivi.
type OffItem struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

// ── liens ───────────────────────────────────────────────────────────────────

var (
	repoRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	ghsaRE = regexp.MustCompile(`^GHSA(?:-[23456789cfghjmpqrvwx]{4}){3}$`)
	cveRE  = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,19}$`)
	// tagRE : une étiquette de release, sans rien qui sorte du chemin d'une URL.
	tagRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

// ValidRepo dit si le dépôt a la forme « propriétaire/nom ».
func ValidRepo(repo string) bool { return repoRE.MatchString(repo) && !strings.Contains(repo, "..") }

// ValidGHSA dit si l'identifiant a la forme GHSA-xxxx-xxxx-xxxx (en forme canonique).
func ValidGHSA(id string) bool { return ghsaRE.MatchString(id) }

// ValidCVE dit si l'identifiant a la forme CVE-AAAA-N….
func ValidCVE(id string) bool { return cveRE.MatchString(id) }

// ReleaseURL : la release d'un dépôt ("" si le dépôt ou l'étiquette n'ont pas la forme attendue).
func ReleaseURL(repo, tag string) string {
	if !ValidRepo(repo) || !tagRE.MatchString(tag) {
		return ""
	}
	return "https://github.com/" + repo + "/releases/tag/" + tag
}

var releaseURLRE = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}/releases/tag/[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// ValidReleaseURL dit si l'adresse est exactement celle d'une release GitHub telle que ReleaseURL la construit.
func ValidReleaseURL(u string) bool { return releaseURLRE.MatchString(u) && !strings.Contains(u, "..") }

// AdvisoryURL : l'avis d'un dépôt (repo non vide), sinon l'avis de la base globale de GitHub.
func AdvisoryURL(repo, ghsa string) string {
	if !ValidGHSA(ghsa) {
		return ""
	}
	if repo == "" {
		return "https://github.com/advisories/" + ghsa
	}
	if !ValidRepo(repo) {
		return ""
	}
	return "https://github.com/" + repo + "/security/advisories/" + ghsa
}

// IssueURL : une issue d'un dépôt.
func IssueURL(repo string, n int) string {
	if !ValidRepo(repo) || n <= 0 {
		return ""
	}
	return fmt.Sprintf("https://github.com/%s/issues/%d", repo, n)
}

// IssuesURL : la liste des issues d'un dépôt.
func IssuesURL(repo string) string {
	if !ValidRepo(repo) {
		return ""
	}
	return "https://github.com/" + repo + "/issues"
}

// CVEURL : la page cve.org d'un CVE.
func CVEURL(cve string) string {
	if !ValidCVE(cve) {
		return ""
	}
	return "https://www.cve.org/CVERecord?id=" + cve
}

// ── fichier ─────────────────────────────────────────────────────────────────

// Write écrit l'instantané de façon atomique dans dir (créé en 0755 : le serveur de la page, d'un autre utilisateur, doit
// pouvoir le lire ; le fichier est en 0644 et ne contient rien de secret). Le dossier d'état, lui, reste en 0700.
func Write(dir string, s *Snapshot) error {
	s.Schema = Schema
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".page-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // sans effet après le renommage
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, File))
}

// runningFile est présent pendant un passage complet : sans instantané, la page dit alors qu'il arrive.
const runningFile = "en-cours"

// Begin dit à la page qu'un passage complet commence ; la fonction rendue dit qu'il est fini. Un échec ne prive que de ce message.
func Begin(dir string) func() {
	file := filepath.Join(dir, runningFile)
	if os.MkdirAll(dir, 0o755) != nil || os.WriteFile(file, nil, 0o644) != nil {
		return func() {}
	}
	return func() { os.Remove(file) }
}

// Running dit si un passage complet est en cours. Au-delà de max, il a été tué sans pouvoir le dire.
func Running(dir string, now time.Time, max time.Duration) bool {
	info, err := os.Stat(filepath.Join(dir, runningFile))
	return err == nil && now.Sub(info.ModTime()) < max
}

// ErrSchema : l'instantané a un format plus récent que cette version : l'outil a été mis à jour, pas ce processus. ErrOld :
// format plus ancien : l'outil vient de changer de version et n'a pas encore fait de passage.
var (
	ErrSchema = errors.New("format d'instantané inconnu")
	ErrOld    = errors.New("instantané d'une version précédente")
)

// Read lit l'instantané de dir.
func Read(dir string) (*Snapshot, error) {
	data, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil {
		return nil, err
	}
	// le numéro d'abord : un autre format peut ne pas se lire du tout avec les types de celui-ci
	var head struct {
		Schema int `json:"schema"`
	}
	if err := json.Unmarshal(data, &head); err == nil && head.Schema != Schema && head.Schema != 0 {
		return nil, schemaErr(head.Schema)
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("instantané illisible : %w", err)
	}
	if s.Schema != Schema {
		return nil, schemaErr(s.Schema)
	}
	return &s, nil
}

func schemaErr(got int) error {
	kind := ErrSchema
	if got < Schema {
		kind = ErrOld
	}
	return fmt.Errorf("%w : %d (attendu %d)", kind, got, Schema)
}
