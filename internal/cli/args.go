package cli

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// usageError est une erreur de ligne de commande (code de sortie 2, comme argparse).
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error { return &usageError{fmt.Sprintf(format, args...)} }

// options globales : elles précèdent la sous-commande (comme avec argparse, elles ne sont pas reconnues après).
type globals struct {
	config         string
	dryRun         bool
	allowUntrusted bool
	help           bool
	version        bool
}

// matchLong cherche une option longue : nom exact, ou préfixe unique (comme argparse).
func matchLong(name string, known []string) (string, error) {
	for _, k := range known {
		if k == name {
			return k, nil
		}
	}
	var found []string
	for _, k := range known {
		if strings.HasPrefix(k, name) {
			found = append(found, k)
		}
	}
	switch len(found) {
	case 0:
		return "", usagef("option inconnue : %s", name)
	case 1:
		return found[0], nil
	}
	sort.Strings(found)
	return "", usagef("option ambiguë : %s (%s)", name, strings.Join(found, ", "))
}

// parseGlobals lit les options avant la sous-commande ; renvoie la sous-commande et ses arguments.
func parseGlobals(args []string) (g globals, cmd string, rest []string, err error) {
	known := []string{"--config", "--dry-run", "--allow-untrusted-config", "--help", "--version"}
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "--":
			i++
			if i < len(args) {
				return g, args[i], args[i+1:], nil
			}
		case a == "-h":
			g.help = true
			i++
		case strings.HasPrefix(a, "--"):
			name, value, hasValue := strings.Cut(a, "=")
			full, err := matchLong(name, known)
			if err != nil {
				return g, "", nil, err
			}
			i++
			switch full {
			case "--config":
				if !hasValue {
					if i >= len(args) || (strings.HasPrefix(args[i], "-") && args[i] != "-") {
						return g, "", nil, usagef("l'option --config attend un argument")
					}
					value = args[i]
					i++
				}
				g.config = value
			case "--dry-run", "--allow-untrusted-config", "--help", "--version":
				if hasValue {
					return g, "", nil, usagef("l'option %s n'attend pas d'argument", full)
				}
				switch full {
				case "--dry-run":
					g.dryRun = true
				case "--allow-untrusted-config":
					g.allowUntrusted = true
				case "--help":
					g.help = true
				case "--version":
					g.version = true
				}
			}
		case strings.HasPrefix(a, "-") && a != "-":
			return g, "", nil, usagef("option inconnue : %s", a)
		default:
			return g, a, args[i+1:], nil
		}
	}
	return g, "", nil, nil
}

// sousCommande décrit les arguments d'une sous-commande.
type subSpec struct {
	names   string   // "" : aucun nom ; "*" : zéro nom ou plus ; "+" : au moins un ; "1" : exactement un ; "?" : zéro ou un
	flags   []string // options longues connues (sans valeur)
	valued  []string // options longues avec une valeur (--option valeur ou --option=valeur), répétables
	optBool []string // options booléennes qui acceptent aussi =true / =false (--cleanup, --cleanup=false)
}

var subcommands = map[string]subSpec{
	"validate":       {flags: []string{"--online"}},
	"check":          {names: "*", flags: []string{"--notify"}},
	"run":            {names: "*"},
	"notify-test":    {},
	"set-webhook":    {},
	"hold":           {names: "+"},
	"unhold":         {names: "+"},
	"now":            {names: "+", flags: []string{"--yes"}},
	"revert":         {names: "+", flags: []string{"--yes"}, valued: []string{"--plugin"}},
	"ignore-issue":   {names: "1"},
	"unignore-issue": {names: "1"},
	"version":        {},
	"update":         {flags: []string{"--check"}},
	"migrate":        {flags: []string{"--yes"}},
	"uninstall":      {flags: []string{"--yes", "--keep-data"}},
	"page":           {valued: []string{"--port"}},
	"list":           {flags: []string{"--json", "--all"}},
	"init":           {flags: []string{"--yes", "--check", "--force", "--skip-checks", "--no-install"}, valued: []string{"--mode", "--delai", "--passage", "--include", "--exclude"}},
	"edit":           {names: "?", flags: []string{"--fichier", "--yes"}},
	"add":            {names: "+", flags: []string{"--yes"}, valued: []string{"--mode"}},
	"delete":         {names: "+", flags: []string{"--keep-state", "--yes"}},
}

var commandOrder = []string{"validate", "check", "run", "now", "revert", "hold", "unhold", "ignore-issue", "unignore-issue", "list", "notify-test", "set-webhook", "init", "add", "edit", "delete", "update", "migrate", "uninstall", "page", "version"}

type subArgs struct {
	names  []string
	flags  map[string]bool
	values map[string][]string // options avec valeur, dans l'ordre de la ligne de commande
}

// parseSub lit les arguments d'une sous-commande. Les options peuvent être mêlées aux noms ; `--` termine les options.
// Un argument en trop n'est jamais répété dans le message pour `set-webhook` : l'URL du webhook pourrait y figurer.
func parseSub(cmd string, args []string) (subArgs, error) {
	spec := subcommands[cmd]
	out := subArgs{names: []string{}, flags: map[string]bool{}, values: map[string][]string{}}
	known := append(append(append([]string{}, spec.flags...), spec.valued...), spec.optBool...)
	onlyNames := false
	var extra int
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !onlyNames && a == "--":
			onlyNames = true
		case !onlyNames && strings.HasPrefix(a, "--"):
			name, value, hasValue := strings.Cut(a, "=")
			full, err := matchLong(name, known)
			if err != nil {
				return out, usagef("%s : option inconnue ou invalide", cmd)
			}
			switch {
			case slices.Contains(spec.valued, full):
				if !hasValue {
					if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
						return out, usagef("%s : l'option %s attend une valeur", cmd, full)
					}
					i++
					value = args[i]
				}
				out.values[full] = append(out.values[full], value)
			case slices.Contains(spec.optBool, full):
				switch {
				case !hasValue || value == "true":
					out.values[full] = append(out.values[full], "true")
				case value == "false":
					out.values[full] = append(out.values[full], "false")
				default:
					return out, usagef("%s : %s accepte seulement true ou false", cmd, full)
				}
			default:
				if hasValue {
					return out, usagef("%s : option inconnue ou invalide", cmd)
				}
				out.flags[full] = true
			}
		case !onlyNames && strings.HasPrefix(a, "-") && a != "-":
			return out, usagef("%s : option inconnue ou invalide", cmd)
		default:
			if spec.names == "" {
				extra++
				continue
			}
			out.names = append(out.names, a)
		}
	}
	if extra > 0 {
		return out, usagef("%s : %d argument(s) inattendu(s) (non répétés ici)", cmd, extra)
	}
	if spec.names == "+" && len(out.names) == 0 {
		return out, usagef("%s : au moins un nom est requis", cmd)
	}
	if spec.names == "1" && len(out.names) != 1 {
		return out, usagef("%s : un seul nom est attendu", cmd)
	}
	if spec.names == "?" && len(out.names) > 1 {
		return out, usagef("%s : un seul nom au plus", cmd)
	}
	return out, nil
}

// wantsHelp : --help ou -h après la commande (« dockbump check --help »).
func wantsHelp(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "--help":
			return true
		}
	}
	return false
}

const helpText = `dockbump : mises à jour d'images pour des piles Docker Compose, avec délai de sécurité.

Utilisation : sudo dockbump [--config FICHIER] [--dry-run] [--allow-untrusted-config] COMMANDE [...]

Les options viennent AVANT la commande. Le fichier de configuration ne contient que des choix (piles suivies, mode,
délai, fenêtre, exceptions) ; tout le reste est détecté. NOM : une pile (« boutique ») ou un service (« boutique/web »).

Commandes :
  validate [--online] refait toutes les détections et dit ce qui ne peut pas l'être ; ne touche à rien
  check [NOM...]      scan sans rien appliquer (--notify : envoie le tableau d'état)
  run [NOM...]        scan, applique le « auto » prêt, notifie
  now NOM... --yes    applique tout de suite (sans délai ni fenêtre)
  revert SERVICE...   remet la version d'avant la dernière mise à jour faite par l'outil (confirmation ; --yes : sans question)
  revert SERVICE --plugin NOM  même chose pour la dernière installation automatique d'un plugin Traefik
  hold NOM...         met en pause ; unhold NOM... reprend
  ignore-issue DÉPÔT#N  écarte une issue d'un plugin Traefik (elle ne bloque plus) ; unignore-issue DÉPÔT#N la remet
  list [--json]       piles suivies, services, réglages, détections et leur source, pauses, état (--all : et les piles non suivies)
  notify-test         envoie un message de test
  set-webhook         enregistre l'URL de notification (saisie masquée ou entrée standard, jamais en argument), détecte son format et envoie un test
  init                installe (binaire, dossiers, unités systemd), vérifie, puis propose les piles détectées à suivre (--check : vérifications seules ; --no-install : sans installer)
  init --passage run  la vérification automatique applique vos choix (prévient, installe les applications en auto) ; check : observation seule
  add PILE... [--mode M]  suit une pile de plus (aperçu, confirmation, sauvegarde)
  edit [PILE]         change tous les réglages dans un menu ; résumé, confirmation et sauvegarde avant d'écrire
                      (--fichier : ouvre le fichier lui-même dans nano, ou $EDITOR)
  delete PILE...      ne suit plus ces piles (fichier et état) ; ne touche à aucun conteneur ni image
  update [--check]    se met à jour depuis la dernière release GitHub (SHA256SUMS vérifié, remplacement atomique)
  migrate [--yes]     met à jour les unités systemd installées (aperçu, confirmation, sauvegarde)
  uninstall           retire tout ce que l'outil a installé, programme compris, après un aperçu ; aucun conteneur ni image touché
                      (--keep-data : garde les réglages et l'historique ; --yes : sans question)
  page [--port N]     sert la page de suivi des mises à jour sur le réseau local (lecture seule ; port 8095 par défaut)
  version             affiche la version
  help                affiche cette aide

Options :
  --config FICHIER           fichier de choix (défaut : $CONFIGURATION_DIRECTORY/config.toml, sinon /etc/dockbump/config.toml)
  --dry-run                  n'exécute aucune commande qui modifie quelque chose
  --allow-untrusted-config   ne pas exiger une configuration appartenant à root (tests uniquement)
`
