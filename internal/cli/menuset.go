package cli

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/tomlmini"
)

// Les réglages que montre le menu de `edit` : libellé, explication, valeurs proposées. Une valeur est une liste de textes
// (un seul pour tout ce qui n'est pas une liste) ; nil : non écrite.

type kind int

const (
	kindEnum kind = iota
	kindBool
	kindDuration
	kindWindow
	kindList // liste de textes
	kindText
	kindCodes // codes HTTP
)

// option : une valeur proposée.
type option struct{ val, label, help string }

// setting : un réglage du fichier. root, stack, service : où il peut être écrit.
type setting struct {
	key, label, help     string
	kind                 kind
	opts                 []option
	ask                  string // saisie libre : la question ("" : seulement les valeurs proposées)
	def                  string // valeur par défaut
	none                 string // texte d'une valeur absente
	root, stack, service bool
	adv                  bool
}

const (
	keyMode    = "mode"
	keyPlugins = "plugins"
	keyURL     = "verifier_url"
	keyCodes   = "codes_attendus"
	keyTool    = "maj_dockbump"
	keyGithub  = "lecture_github"
	keyDelay   = "delai"
	keyHours   = "fenetre"
	keySecure  = "securite"
	keyFast    = "delai_securite"
)

var modeOptions = []option{
	{"manual", "Ignorer", "aucun message, aucune installation"},
	{"notify", "Prévenir", "vous recevez un message, et vous lancez l'installation vous-même"},
	{"auto", "Installer automatiquement", "la nouvelle version s'installe après le délai, puis dockbump vérifie que le service redémarre"},
}

// nightHours : la plage proposée pour installer la nuit, dans init et dans edit.
const nightHours = "02:00-05:00"

var settingsList = []*setting{
	{key: keyMode, label: "Mode", kind: kindEnum, def: "notify", stack: true, service: true, opts: modeOptions,
		help: "Que faire quand une nouvelle version sort ?"},
	{key: keyDelay, label: "Délai", kind: kindDuration, def: "3d", root: true, stack: true, service: true,
		opts: []option{{val: "1d"}, {val: "3d"}, {val: "7d"}, {val: "14d"}},
		ask:  "Autre délai",
		help: "Temps d'attente avant une installation automatique. Si la version change entre-temps, l'attente recommence."},
	{key: keyHours, label: "Heures d'installation", kind: kindWindow, root: true, stack: true, service: true,
		opts: []option{{"", "À toute heure", ""}, {val: nightHours}},
		ask:  "Autre plage",
		help: "Les installations automatiques ont lieu pendant cette plage seulement, à l'heure du serveur."},
	{key: keyPlugins, label: "Plugins Traefik", kind: kindEnum, stack: true, service: true,
		opts: []option{
			{"manual", "Prévenir, sans contrôles", "vous recevez un message, sans contrôle préalable"},
			{"notify", "Prévenir", "vous recevez un message avec le résultat des contrôles"},
			{"auto", "Installer automatiquement", "le plugin s'installe si tous les contrôles réussissent. Traefik redémarre : comptez quelques secondes de coupure"},
		},
		help: "Que faire quand une nouvelle version d'un plugin sort ?"},
	{key: keyTool, label: "Mises à jour de dockbump", kind: kindEnum, def: "notify", root: true,
		opts: []option{
			{"manual", "Ignorer", "les nouvelles versions de dockbump ne sont pas recherchées"},
			{"notify", "Prévenir", "vous recevez un message, puis vous lancez « sudo dockbump update »"},
			{"auto", "Installer automatiquement", "les corrections s'installent après le délai. Les versions plus importantes sont seulement annoncées"},
		},
		help: "Que faire quand une nouvelle version de dockbump sort ?"},
	{key: "garder_ancienne_image", label: "Conserver l'ancienne image", kind: kindBool, def: "false", root: true, stack: true, service: true,
		help: "L'image précédente reste sur le disque après une mise à jour réussie."},
	{key: keySecure, label: "Correctifs de sécurité", kind: kindEnum, def: "rapide", root: true, stack: true, service: true, adv: true,
		opts: []option{{"alerte", "Délai normal", "le correctif attend aussi longtemps que les autres versions"},
			{"rapide", "Délai réduit", "un correctif confirmé attend seulement le délai de sécurité"}},
		help: "Délai appliqué quand une nouvelle version corrige une faille connue."},
	{key: keyFast, label: "Délai de sécurité", kind: kindDuration, def: "6h", root: true, stack: true, service: true, adv: true,
		opts: []option{{val: "1h"}, {val: "6h"}, {val: "12h"}, {val: "1d"}},
		ask:  "Autre délai",
		help: "Temps d'attente avant l'installation automatique d'un correctif de sécurité."},
	{key: "severite_min", label: "Gravité minimale", kind: kindEnum, def: "high", root: true, stack: true, service: true, adv: true,
		opts: []option{{"low", "Faible", ""}, {"medium", "Moyenne", ""}, {"high", "Élevée", ""}, {"critical", "Critique", ""}},
		help: "Les failles moins graves ne sont pas signalées."},
	{key: "attente_sante", label: "Attente après installation", kind: kindDuration, def: "180s", root: true, stack: true, service: true, adv: true,
		opts: []option{{val: "60s"}, {val: "180s"}, {val: "300s"}, {val: "600s"}},
		ask:  "Durée (exemples : 90s, 5m)",
		help: "Temps laissé au service pour redémarrer. Au-delà, la mise à jour est signalée en échec."},
	{key: "notes", label: "Lire les notes de version", kind: kindBool, def: "true", root: true, stack: true, service: true, adv: true,
		help: "Signale les notes de version qui parlent de sécurité."},
	{key: keyGithub, label: "Lecture de GitHub", kind: kindDuration, def: "1h", root: true, adv: true,
		opts: []option{{val: "1h"}, {val: "2h"}, {val: "3h"}, {val: "4h"}, {val: "6h"}, {val: "8h"}, {val: "12h"}, {val: "1d"}},
		help: "Intervalle entre deux lectures des failles et des notes de version. La recherche des nouvelles versions reste faite toutes les heures."},
	{key: "notes_ignorer", label: "Notes à ignorer", kind: kindList, stack: true, service: true, adv: true, none: "Aucune",
		ask:  "Expression régulière (exemple : ^chore)",
		help: "Les phrases qui correspondent à ces expressions ne sont pas signalées."},
	{key: "depot", label: "Dépôt GitHub", kind: kindList, stack: true, service: true, adv: true, none: "Détecté",
		ask:  "Dépôt (propriétaire/nom)",
		help: "À indiquer seulement si dockbump ne le trouve pas, ou se trompe."},
	{key: keyURL, label: "Adresse à tester", kind: kindText, service: true, adv: true, none: "Aucune",
		ask:  "Adresse (http:// ou https://)",
		help: "Cette adresse est testée après chaque installation, en plus des contrôles habituels."},
	{key: keyCodes, label: "Codes HTTP acceptés", kind: kindCodes, service: true, adv: true, none: "Aucun",
		ask:  "Codes HTTP (exemple : 200, 302)",
		help: "Réponses de cette adresse qui signifient que le service fonctionne."},
}

// dialed : une autre valeur se règle avec les flèches (dial) ; sinon, elle s'écrit.
func (s *setting) dialed() bool { return s.key == keyDelay || s.key == keyFast || s.key == keyHours }

func settingOf(key string) *setting {
	for _, s := range settingsList {
		if s.key == key {
			return s
		}
	}
	return nil
}

func (s *setting) at(sc scope) bool {
	switch {
	case sc.stack == "":
		return s.root
	case sc.service == "":
		return s.stack
	}
	return s.service
}

// decode : la valeur du fichier.
func (s *setting) decode(v tomlmini.Value) []string {
	switch {
	case v.Kind == tomlmini.Array:
		out := []string{}
		for _, it := range v.Items {
			out = append(out, it.PyStr())
		}
		return out
	case v.Kind == tomlmini.Bool:
		return []string{map[bool]string{true: "true", false: "false"}[v.Bool]}
	case s.key == "severite_min":
		return []string{strings.ToLower(v.PyStr())}
	}
	return []string{v.PyStr()}
}

// encode : la valeur telle qu'elle s'écrit dans le fichier.
func (s *setting) encode(v []string) string {
	switch {
	case s.kind == kindBool:
		return v[0]
	case s.kind == kindCodes:
		return "[" + strings.Join(v, ", ") + "]"
	case s.kind == kindList && (s.key != "depot" || len(v) != 1):
		return tomlList(v)
	}
	return tomlQuote(v[0])
}

func tomlList(v []string) string {
	q := make([]string, len(v))
	for i, x := range v {
		q[i] = tomlQuote(x)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// same : la même valeur, quelle que soit l'écriture (« 24h » et « 1d »).
func (s *setting) same(a, b []string) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if s.kind == kindDuration && len(a) == 1 && len(b) == 1 {
		x, e1 := textutil.ParseDuration(a[0])
		y, e2 := textutil.ParseDuration(b[0])
		return e1 == nil && e2 == nil && x == y
	}
	return slices.Equal(a, b)
}

// show : la valeur en clair.
func (s *setting) show(v []string) string {
	switch s.kind {
	case kindList, kindCodes:
		if len(v) == 0 {
			return s.none
		}
		return textutil.CleanText(strings.Join(v, ", "), 200)
	case kindBool:
		if len(v) == 1 && v[0] == "true" {
			return "Oui"
		}
		return "Non"
	}
	if len(v) == 0 {
		return s.none
	}
	for _, o := range s.opts {
		if o.val == v[0] && o.label != "" {
			return o.label
		}
	}
	if s.kind == kindDuration {
		return durationText(v[0])
	}
	return textutil.CleanText(v[0], 200)
}

// durationText : « 3 jours », « 12 h », sans jamais arrondir.
func durationText(v string) string {
	n, err := textutil.ParseDuration(v)
	if err != nil {
		return textutil.CleanText(v, 40)
	}
	switch {
	case n == 0:
		return "aucun"
	case n%86400 == 0:
		return fmt.Sprintf("%d %s", n/86400, plural(int(n/86400), "jour", "jours"))
	case n%3600 == 0:
		return fmt.Sprintf("%d h", n/3600)
	case n%60 == 0:
		return fmt.Sprintf("%d min", n/60)
	}
	return fmt.Sprintf("%d s", n)
}

// choices : les valeurs proposées, avec celle du fichier si elle n'en fait pas partie (rien n'est perdu en parcourant).
func (s *setting) choices(extra ...[]string) []string {
	if s.kind == kindBool {
		return []string{"false", "true"}
	}
	var out []string
	for _, o := range s.opts {
		out = append(out, o.val)
	}
	for _, e := range extra {
		if len(e) == 1 && !slices.ContainsFunc(out, func(o string) bool { return s.same([]string{o}, e) }) {
			out = append(out, e[0])
		}
	}
	if s.kind == kindDuration {
		slices.SortStableFunc(out, func(a, b string) int {
			x, _ := textutil.ParseDuration(a)
			y, _ := textutil.ParseDuration(b)
			return int(min(max(x-y, -1), 1))
		})
	}
	return out
}

// parse lit une saisie, contrôlée par le même code que le fichier. L'erreur se lit telle quelle.
func (s *setting) parse(text string) ([]string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("rien n'est saisi")
	}
	v := []string{text}
	doc := "[x]\n" + s.key + " = "
	switch s.key {
	case keyDelay, keyFast:
		if _, err := textutil.ParseDuration(text); err != nil { // « 5 jours », « 5 » : comme dans init
			d, err := readDelay(text)
			if err != nil {
				return nil, err
			}
			v = []string{d}
		}
	case keyHours:
		w, err := readHours(text)
		if err != nil {
			return nil, err
		}
		v = []string{w}
	case keyCodes:
		v = strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' })
		for _, c := range v {
			if len(c) != 3 || strings.Trim(c, "0123456789") != "" {
				return nil, fmt.Errorf("« %s » n'est pas un code HTTP. Exemple : 200, 302", textutil.CleanText(c, 20))
			}
		}
		if len(v) == 0 {
			return nil, fmt.Errorf("rien n'est saisi")
		}
		doc = "[x]\n[x.y]\n" + keyURL + " = \"http://x\"\n" + s.key + " = "
	case keyURL:
		if u, err := url.Parse(text); err != nil || u.Host == "" || strings.ContainsAny(text, " \t") {
			return nil, fmt.Errorf("adresse non valide. Exemple : https://exemple.fr/health")
		}
		doc = "[x]\n[x.y]\n" + keyCodes + " = [200]\n" + s.key + " = "
	}
	if _, err := checkChoices([]byte(doc + s.encode(v) + "\n")); err != nil {
		_, msg, ok := strings.Cut(err.Error(), "] : ")
		if !ok {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s", strings.TrimPrefix(msg, s.key+" : "))
	}
	return v, nil
}

// defaultOf : la valeur quand rien n'est écrit ; celle des plugins suit le mode.
func (s *setting) defaultOf(mode string) []string {
	switch {
	case s.key == keyPlugins:
		return []string{config.DefaultPluginsMode(mode)}
	case s.kind == kindList || s.kind == kindText || s.kind == kindCodes:
		return nil
	}
	return []string{s.def}
}
