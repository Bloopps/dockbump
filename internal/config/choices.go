package config

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
	"github.com/Bloopps/dockbump/internal/tomlmini"
)

// Le fichier de configuration ne contient que des CHOIX : quelles piles suivre, en quel mode, avec quel délai, à quelle
// heure, et les exceptions. Tout le reste (chemins, fichiers compose, ordre, dépôts, versions, emplacement de la
// configuration Traefik) est détecté (paquets stacks, sources, registry) et combiné aux choix à chaque passage.

// Rules : réglages qui s'héritent (service > pile > racine > défaut). nil : non écrit à ce niveau.
type Rules struct {
	Delai         *int64
	Fenetre       *textutil.Window
	Mode          *string
	Plugins       *string // mode des plugins Traefik (nil : celui du service)
	Garder        *bool
	Notes         *bool
	NotesIgnorer  []string
	Depot         []string
	DelaiSecurite *int64
	SeveriteMin   *string
	Securite      *string // fast ou alert (écrit « rapide » ou « alerte »)
	AttenteSante  *int
	VerifierURL   string
	Codes         []int
}

// StackChoice : une pile suivie ([nom]) et ses services réglés à part ([nom.service]).
type StackChoice struct {
	Name     string
	Line     int
	Rules    Rules
	Ignorer  []string
	Services map[string]*Rules
	SvcOrder []string // services réglés, dans l'ordre du fichier
}

// Choices : le fichier lu.
type Choices struct {
	Root Rules
	// Tool : ce que l'outil fait de sa propre nouvelle version (« maj_dockbump ») : auto, notify (défaut) ou manual.
	Tool string
	// Github : intervalle entre deux lectures de GitHub (« lecture_github »), en secondes.
	Github int64
	Stacks []*StackChoice // dans l'ordre du fichier
}

// Stack renvoie le choix d'une pile, ou nil si elle n'est pas suivie.
func (c *Choices) Stack(name string) *StackChoice {
	for _, s := range c.Stacks {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// Effective : réglages résolus d'un service.
type Effective struct {
	Delai         int64
	Fenetre       textutil.Window
	Mode          string
	Plugins       string // mode des plugins Traefik ; "" : non écrit (le mode du service s'applique)
	Garder        bool
	Notes         bool
	NotesIgnorer  []string
	Depot         []string
	DelaiSecurite int64
	SeveriteMin   string
	Securite      string
	AttenteSante  int
	VerifierURL   string
	Codes         []int
}

// Défauts des choix.
const (
	DefaultDelai         = 3 * 86400
	DefaultDelaiSecurite = 6 * 3600
	DefaultAttenteSante  = 180
	DefaultGithub        = 3600
	maxGithub            = 7 * 86400
)

// Resolve : réglages d'un service de la pile (service > pile > racine > défaut).
func (c *Choices) Resolve(stack, service string) Effective {
	e := Effective{Delai: DefaultDelai, Mode: "notify", Notes: true, DelaiSecurite: DefaultDelaiSecurite,
		SeveriteMin: "high", Securite: "fast", AttenteSante: DefaultAttenteSante}
	levels := []*Rules{&c.Root}
	if s := c.Stack(stack); s != nil {
		levels = append(levels, &s.Rules)
		if r := s.Services[service]; r != nil {
			levels = append(levels, r)
		}
	}
	for _, r := range levels {
		if r.Delai != nil {
			e.Delai = *r.Delai
		}
		if r.Fenetre != nil {
			e.Fenetre = *r.Fenetre
		}
		if r.Mode != nil {
			e.Mode = *r.Mode
		}
		if r.Plugins != nil {
			e.Plugins = *r.Plugins
		}
		if r.Garder != nil {
			e.Garder = *r.Garder
		}
		if r.Notes != nil {
			e.Notes = *r.Notes
		}
		if r.NotesIgnorer != nil {
			e.NotesIgnorer = r.NotesIgnorer
		}
		if r.Depot != nil {
			e.Depot = r.Depot
		}
		if r.DelaiSecurite != nil {
			e.DelaiSecurite = *r.DelaiSecurite
		}
		if r.SeveriteMin != nil {
			e.SeveriteMin = *r.SeveriteMin
		}
		if r.Securite != nil {
			e.Securite = *r.Securite
		}
		if r.AttenteSante != nil {
			e.AttenteSante = *r.AttenteSante
		}
		if r.VerifierURL != "" {
			e.VerifierURL, e.Codes = r.VerifierURL, r.Codes
		}
	}
	return e
}

// OwnMode : le mode est écrit pour ce service lui-même ([pile.service]), pas hérité.
func (c *Choices) OwnMode(stack, service string) bool {
	s := c.Stack(stack)
	return s != nil && s.Services[service] != nil && s.Services[service].Mode != nil
}

// Clés permises à chaque niveau.
var (
	advancedKeys = []string{"delai_securite", "severite_min", "securite", "attente_sante"}
	rootKeys     = append([]string{"delai", "fenetre", "maj_dockbump", "garder_ancienne_image", "notes", "lecture_github"}, advancedKeys...)
	stackKeys    = append([]string{"delai", "fenetre", "mode", "plugins", "garder_ancienne_image", "ignorer", "depot", "notes", "notes_ignorer"}, advancedKeys...)
	serviceKeys2 = append([]string{"delai", "fenetre", "mode", "plugins", "garder_ancienne_image", "depot", "notes", "notes_ignorer",
		"verifier_url", "codes_attendus"}, advancedKeys...)
)

var (
	// StackNameRE : nom de projet Compose (minuscules, chiffres, « - », « _ »).
	StackNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	// ServiceNameRE : nom de service Compose.
	ServiceNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
)

// Securites : valeurs écrites de « securite » -> politique interne.
var Securites = map[string]string{"rapide": "fast", "alerte": "alert"}

// ParseChoices valide un document au nouveau format.
func ParseChoices(doc *tomlmini.Document) (*Choices, error) {
	if _, ok := doc.Tables["settings"]; ok {
		return nil, errf("ancien format de configuration, qui n'est plus lu.\nPour reprendre vos réglages dans le nouveau format :\n  sudo dockbump init")
	}
	if _, old := doc.Arrays["service"]; old {
		return nil, errf("ancien format de configuration, qui n'est plus lu.\nPour reprendre vos réglages dans le nouveau format :\n  sudo dockbump init")
	}
	if names := sortedKeys(doc.Arrays); len(names) > 0 {
		return nil, errf("[[%s]] n'est pas accepté : une application s'écrit [nom], un service [application.service]", textutil.CleanText(names[0], 64))
	}
	c := &Choices{Tool: "notify", Github: DefaultGithub}
	if err := checkLevelKeys("Début du fichier", doc.Root, rootKeys, func(k string) string {
		switch k {
		case "mode", "plugins", "ignorer", "depot", "notes_ignorer":
			return "se règle par application ([application]) ou par service ([application.service])"
		case "verifier_url", "codes_attendus":
			return "se règle par service ([application.service])"
		}
		return ""
	}); err != nil {
		return nil, err
	}
	var err error
	if c.Root, err = parseRules("Début du fichier", doc.Root); err != nil {
		return nil, err
	}
	if v, ok := doc.Root.Get("maj_dockbump"); ok {
		if c.Tool = v.PyStr(); v.Kind != tomlmini.String || !slices.Contains(Modes, c.Tool) {
			return nil, errf("Début du fichier : maj_dockbump doit valoir auto, notify ou manual")
		}
	}
	if v, ok := doc.Root.Get("lecture_github"); ok {
		if c.Github, err = duration(v); err != nil {
			return nil, errf("Début du fichier : lecture_github : %s", err.Error())
		}
		if c.Github < DefaultGithub || c.Github > maxGithub {
			return nil, errf("Début du fichier : lecture_github doit aller de 1h à 7d")
		}
	}
	for _, t := range doc.Order {
		if t.Parent != "" {
			continue
		}
		where := "[" + t.Name + "]"
		if !StackNameRE.MatchString(t.Name) {
			return nil, errf("%s : nom d'application non valide.\nUn nom contient seulement des minuscules, des chiffres, « - » et « _ ».", textutil.CleanText(where, 80))
		}
		if err := checkLevelKeys(where, t, stackKeys, func(k string) string {
			if k == "verifier_url" || k == "codes_attendus" {
				return "se règle par service ([" + t.Name + ".service])"
			}
			return ""
		}); err != nil {
			return nil, err
		}
		s := &StackChoice{Name: t.Name, Line: t.Line, Services: map[string]*Rules{}}
		if s.Rules, err = parseRules(where, t); err != nil {
			return nil, err
		}
		if v, ok := t.Get("ignorer"); ok {
			l, ok := strList(v)
			if !ok {
				return nil, errf("%s : ignorer doit être une liste de noms de services", where)
			}
			for _, n := range l {
				if !ServiceNameRE.MatchString(n) {
					return nil, errf("%s : ignorer contient un nom de service non valide : %s", where, textutil.Repr(n))
				}
			}
			s.Ignorer = l
		}
		c.Stacks = append(c.Stacks, s)
	}
	for _, t := range doc.Order {
		if t.Parent == "" {
			continue
		}
		where := "[" + t.Parent + "." + t.Name + "]"
		s := c.Stack(t.Parent)
		if s == nil {
			return nil, errf("%s : l'application %s n'est pas suivie.\nAjoutez [%s] au-dessus.", textutil.CleanText(where, 80),
				textutil.CleanText(t.Parent, 64), textutil.CleanText(t.Parent, 64))
		}
		if !ServiceNameRE.MatchString(t.Name) {
			return nil, errf("%s : nom de service non valide", textutil.CleanText(where, 80))
		}
		if slices.Contains(s.Ignorer, t.Name) {
			return nil, errf("%s : ce service est dans « ignorer » de [%s]", where, s.Name)
		}
		if err := checkLevelKeys(where, t, serviceKeys2, func(k string) string {
			if k == "ignorer" {
				return "se règle par application ([" + t.Parent + "])"
			}
			return ""
		}); err != nil {
			return nil, err
		}
		r, err := parseRules(where, t)
		if err != nil {
			return nil, err
		}
		s.Services[t.Name] = &r
		s.SvcOrder = append(s.SvcOrder, t.Name)
	}
	return c, nil
}

func checkLevelKeys(where string, t *tomlmini.Table, allowed []string, hint func(string) string) error {
	var unknown []string
	for _, k := range t.Keys() {
		if slices.Contains(allowed, k) {
			continue
		}
		if h := hint(k); h != "" {
			return errf("%s : « %s » %s", where, k, h)
		}
		unknown = append(unknown, k)
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return errf("%s : %s", where, unknownKeys(unknown, allowed))
	}
	return nil
}

func parseRules(where string, t *tomlmini.Table) (Rules, error) {
	var r Rules
	get := t.Get
	for _, d := range []struct {
		key string
		dst **int64
	}{{"delai", &r.Delai}, {"delai_securite", &r.DelaiSecurite}} {
		if v, ok := get(d.key); ok {
			n, err := duration(v)
			if err != nil {
				return r, errf("%s : %s : %s", where, d.key, err.Error())
			}
			*d.dst = &n
		}
	}
	if v, ok := get("fenetre"); ok {
		w, err := window(v)
		if err != nil {
			return r, errf("%s : fenetre : %s", where, err.Error())
		}
		r.Fenetre = &w
	}
	if v, ok := get("mode"); ok {
		m := v.PyStr()
		if v.Kind != tomlmini.String || !slices.Contains(Modes, m) {
			return r, errf("%s : mode doit valoir auto, notify ou manual", where)
		}
		r.Mode = &m
	}
	if v, ok := get("plugins"); ok {
		m := v.PyStr()
		if v.Kind != tomlmini.String || !slices.Contains(Modes, m) {
			return r, errf("%s : plugins doit valoir auto, notify ou manual", where)
		}
		r.Plugins = &m
	}
	for _, d := range []struct {
		key string
		dst **bool
	}{{"garder_ancienne_image", &r.Garder}, {"notes", &r.Notes}} {
		if v, ok := get(d.key); ok {
			if !isBool(v) {
				return r, errf("%s : %s doit valoir true ou false", where, d.key)
			}
			b := v.Bool
			*d.dst = &b
		}
	}
	if v, ok := get("notes_ignorer"); ok {
		l, ok := strList(v)
		if !ok {
			return r, errf("%s : notes_ignorer doit être une liste d'expressions régulières", where)
		}
		for _, p := range l {
			if _, err := compileIgnore(p); err != nil {
				return r, errf("%s : notes_ignorer contient une expression non valide : %s (%v)", where, textutil.Repr(p), err)
			}
		}
		r.NotesIgnorer = l
	}
	if v, ok := get("depot"); ok {
		if v.Kind == tomlmini.String {
			v = tomlmini.Value{Kind: tomlmini.Array, Items: []tomlmini.Value{v}}
		}
		l, ok := repoList(v)
		if !ok || len(l) == 0 {
			return r, errf("%s : depot doit être un dépôt GitHub, par exemple « propriétaire/dépôt »", where)
		}
		r.Depot = l
	}
	if v, ok := get("severite_min"); ok {
		s := strings.ToLower(v.PyStr())
		if !slices.Contains(textutil.Severities, s) {
			return r, errf("%s : severite_min doit valoir low, medium, high ou critical", where)
		}
		r.SeveriteMin = &s
	}
	if v, ok := get("securite"); ok {
		p, ok := Securites[v.PyStr()]
		if !ok {
			return r, errf("%s : securite doit valoir rapide ou alerte", where)
		}
		r.Securite = &p
	}
	if v, ok := get("attente_sante"); ok {
		n, err := duration(v)
		if err != nil || n < 1 {
			return r, errf("%s : attente_sante doit être une durée, par exemple 180s", where)
		}
		i := int(n)
		r.AttenteSante = &i
	}
	if v, ok := get("verifier_url"); ok {
		u := v.PyStr()
		if v.Kind != tomlmini.String || !smokeURLRE.MatchString(u) {
			return r, errf("%s : verifier_url doit commencer par http:// ou https://", where)
		}
		cv, ok := get("codes_attendus")
		if !ok || cv.Kind != tomlmini.Array || len(cv.Items) == 0 {
			return r, errf("%s : verifier_url s'accompagne de codes_attendus, par exemple [200, 302]", where)
		}
		for _, c := range cv.Items {
			if !isInt(c) || c.Int < 100 || c.Int > 599 {
				return r, errf("%s : codes_attendus doit être une liste de codes HTTP, de 100 à 599", where)
			}
			r.Codes = append(r.Codes, int(c.Int))
		}
		r.VerifierURL = u
	} else if _, ok := get("codes_attendus"); ok {
		return r, errf("%s : codes_attendus nécessite verifier_url", where)
	}
	return r, nil
}

// LoadChoices lit le fichier de configuration (nouveau format).
func LoadChoices(path string) (*Choices, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, Absent(path)
		}
		return nil, errf("Impossible de lire le fichier de réglages %s\n%v", path, err)
	}
	doc, err := tomlmini.Parse(data)
	if err != nil {
		return nil, invalid(path, err)
	}
	c, err := ParseChoices(doc)
	if err != nil {
		return nil, invalid(path, err)
	}
	return c, nil
}

// invalid : l'erreur, le fichier où elle se trouve, et ce qu'on peut faire.
func invalid(path string, err error) error {
	return errf("Fichier de réglages non valide : %s\n%v\nPour le corriger :\n  sudo dockbump edit --fichier", path, err)
}

// unknownKeys : la clé la plus proche de chaque clé inconnue ; sans ressemblance, toutes les clés possibles.
func unknownKeys(unknown, allowed []string) string {
	shown := make([]string, len(unknown))
	near := ""
	for i, k := range unknown {
		shown[i] = "« " + textutil.CleanText(k, 40) + " »"
		if near == "" {
			near = textutil.Closest(k, allowed)
		}
	}
	msg := "réglage inconnu : " + strings.Join(shown, ", ")
	if near != "" {
		return msg + ".\nVouliez-vous dire « " + near + " » ?"
	}
	return msg + ".\nRéglages possibles : " + strings.Join(allowed, ", ") + "."
}

// String : pour les messages (« pile/service »).
func FullName(stack, service string) string { return fmt.Sprintf("%s/%s", stack, service) }
