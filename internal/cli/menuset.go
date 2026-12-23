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
)

var modeOptions = []option{
	{"manual", "ne rien faire", "n'annonce rien, n'installe rien"},
	{"notify", "prévenir", "vous prévient dès qu'une version sort, et c'est vous qui lancez l'installation"},
	{"auto", "auto", "installe seul une nouvelle version une fois le délai passé, puis vérifie que le service repart"},
}

var settingsList = []*setting{
	{key: keyMode, label: "Mode", kind: kindEnum, def: "notify", stack: true, service: true, opts: modeOptions,
		help: "Ce que l'outil fait d'une nouvelle version."},
	{key: "delai", label: "Délai", kind: kindDuration, def: "3d", root: true, stack: true, service: true,
		opts: []option{{val: "1d"}, {val: "3d"}, {val: "7d"}, {val: "14d"}},
		ask:  "Durée (exemples : 12h, 2d, 1w)",
		help: "En auto, une nouvelle version doit rester identique ce temps-là avant d'être installée. En prévenir, vous êtes prévenu tout de suite."},
	{key: "fenetre", label: "Heures d'installation", kind: kindWindow, root: true, stack: true, service: true,
		opts: []option{{"", "à toute heure", ""}, {val: "02:00-05:00"}},
		ask:  "Plage horaire (exemple : 02:00-05:00)",
		help: "En auto, l'outil n'installe que dans cette plage (heure du serveur)."},
	{key: keyPlugins, label: "Plugins Traefik", kind: kindEnum, stack: true, service: true,
		opts: []option{
			{"manual", "prévenir, sans contrôles", "prévient seulement, sans évaluer les contrôles"},
			{"notify", "prévenir", "vous prévient et montre les contrôles, n'installe rien"},
			{"auto", "auto", "installe un plugin quand tous les contrôles passent, et redémarre Traefik (quelques secondes de coupure)"},
		},
		help: "Ce que l'outil fait d'une nouvelle version d'un plugin."},
	{key: keyTool, label: "Nouvelles versions de dockbump", kind: kindEnum, def: "notify", root: true,
		opts: []option{
			{"manual", "ne rien faire", "ne regarde pas si une nouvelle version de dockbump existe"},
			{"notify", "prévenir", "vous prévient dès qu'une version de dockbump sort ; vous l'installez avec « sudo dockbump update »"},
			{"auto", "auto", "installe seul les corrections de dockbump une fois le délai passé ; une version qui change davantage est seulement annoncée"},
		},
		help: "Ce que dockbump fait de ses propres mises à jour."},
	{key: "garder_ancienne_image", label: "Garder l'ancienne image", kind: kindBool, def: "false", root: true, stack: true, service: true,
		help: "Oui : l'image d'avant reste sur le disque après une mise à jour réussie."},
	{key: "securite", label: "Correctif de sécurité", kind: kindEnum, def: "rapide", root: true, stack: true, service: true, adv: true,
		opts: []option{{"alerte", "délai normal", "prévient seulement, le délai reste le même"},
			{"rapide", "plus vite", "un correctif confirmé attend le délai de sécurité au lieu du délai normal"}},
		help: "Quand la nouvelle version corrige une faille connue."},
	{key: "delai_securite", label: "Délai de sécurité", kind: kindDuration, def: "6h", root: true, stack: true, service: true, adv: true,
		opts: []option{{val: "1h"}, {val: "6h"}, {val: "12h"}, {val: "1d"}},
		ask:  "Durée (exemples : 6h, 1d)",
		help: "Le délai d'un correctif de sécurité, s'il passe plus vite."},
	{key: "severite_min", label: "Gravité minimale", kind: kindEnum, def: "high", root: true, stack: true, service: true, adv: true,
		opts: []option{{"low", "faible", ""}, {"medium", "moyenne", ""}, {"high", "élevée", ""}, {"critical", "critique", ""}},
		help: "Les failles moins graves que ce niveau ne donnent pas d'alerte."},
	{key: "attente_sante", label: "Attente après installation", kind: kindDuration, def: "180s", root: true, stack: true, service: true, adv: true,
		opts: []option{{val: "60s"}, {val: "180s"}, {val: "300s"}, {val: "600s"}},
		ask:  "Durée (exemples : 90s, 5m)",
		help: "Temps laissé au service pour repartir avant de conclure à un échec."},
	{key: "notes", label: "Lire les notes de version", kind: kindBool, def: "true", root: true, stack: true, service: true, adv: true,
		help: "Signale les notes qui parlent de sécurité."},
	{key: "notes_ignorer", label: "Notes à ignorer", kind: kindList, stack: true, service: true, adv: true, none: "aucune",
		ask:  "Expression régulière (exemple : ^chore)",
		help: "Les extraits de notes qui correspondent ne sont pas signalés."},
	{key: "depot", label: "Dépôt GitHub", kind: kindList, stack: true, service: true, adv: true, none: "détecté",
		ask:  "Dépôt (propriétaire/nom)",
		help: "À remplir seulement si l'outil ne le trouve pas ou se trompe."},
	{key: keyURL, label: "Adresse à tester", kind: kindText, service: true, adv: true, none: "aucune",
		ask:  "Adresse (http:// ou https://)",
		help: "Testée après chaque installation, en plus des vérifications automatiques."},
	{key: keyCodes, label: "Codes acceptés", kind: kindCodes, service: true, adv: true, none: "aucun",
		ask:  "Codes HTTP (exemple : 200, 302)",
		help: "Les réponses de cette adresse qui veulent dire « tout va bien »."},
}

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
			return "oui"
		}
		return "non"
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
	case keyCodes:
		v = strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' })
		for _, c := range v {
			if len(c) != 3 || strings.Trim(c, "0123456789") != "" {
				return nil, fmt.Errorf("« %s » n'est pas un code HTTP (exemple : 200, 302)", textutil.CleanText(c, 20))
			}
		}
		if len(v) == 0 {
			return nil, fmt.Errorf("rien n'est saisi")
		}
		doc = "[x]\n[x.y]\n" + keyURL + " = \"http://x\"\n" + s.key + " = "
	case keyURL:
		if u, err := url.Parse(text); err != nil || u.Host == "" || strings.ContainsAny(text, " \t") {
			return nil, fmt.Errorf("adresse invalide (exemple : https://exemple.fr/health)")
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
