package cli

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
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
		return "", usagef("Option inconnue : %s", textutil.CleanText(name, 40))
	case 1:
		return found[0], nil
	}
	sort.Strings(found)
	return "", usagef("Option incomplète : %s\nOptions possibles : %s", name, strings.Join(found, ", "))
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
						return g, "", nil, usagef("L'option --config attend le nom d'un fichier")
					}
					value = args[i]
					i++
				}
				g.config = value
			case "--dry-run", "--allow-untrusted-config", "--help", "--version":
				if hasValue {
					return g, "", nil, usagef("L'option %s n'accepte pas de valeur", full)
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
			return g, "", nil, usagef("Option inconnue : %s", textutil.CleanText(a, 40))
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
	"login":          {names: "1"},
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
	"list":           {flags: []string{"--json", "--all", "--details"}},
	"init":           {flags: []string{"--yes", "--check", "--force", "--skip-checks", "--no-install"}, valued: []string{"--mode", "--delai", "--passage", "--include", "--exclude"}},
	"edit":           {names: "?", flags: []string{"--fichier", "--yes"}},
	"add":            {names: "+", flags: []string{"--yes"}, valued: []string{"--mode"}},
	"delete":         {names: "+", flags: []string{"--keep-state", "--yes"}},
}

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
	extra := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !onlyNames && a == "--":
			onlyNames = true
		case !onlyNames && strings.HasPrefix(a, "--"):
			name, value, hasValue := strings.Cut(a, "=")
			full, err := matchLong(name, known)
			if err != nil {
				return out, unknownOption(cmd, a, known)
			}
			switch {
			case slices.Contains(spec.valued, full):
				if !hasValue {
					if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
						return out, usagef("L'option %s attend une valeur", full)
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
					return out, usagef("L'option %s accepte seulement true ou false", full)
				}
			default:
				if hasValue {
					return out, unknownOption(cmd, a, known)
				}
				out.flags[full] = true
			}
		case !onlyNames && strings.HasPrefix(a, "-") && a != "-":
			return out, unknownOption(cmd, a, known)
		default:
			if spec.names == "" {
				extra = true
				continue
			}
			out.names = append(out.names, a)
		}
	}
	if extra {
		return out, usagef("La commande %s n'accepte pas d'argument", cmd)
	}
	if spec.names == "+" && len(out.names) == 0 {
		return out, usagef("Il manque un nom\nUtilisation : sudo dockbump %s", helpFor(cmd).usage())
	}
	if spec.names == "1" && len(out.names) != 1 {
		return out, usagef("La commande %s attend un seul nom\nUtilisation : sudo dockbump %s", cmd, helpFor(cmd).usage())
	}
	if spec.names == "?" && len(out.names) > 1 {
		return out, usagef("La commande %s accepte un seul nom", cmd)
	}
	return out, nil
}

// unknownOption : le nom de l'option est répété, jamais sa valeur ; ni l'un ni l'autre pour set-webhook et login, où l'adresse ou le jeton pourrait s'y trouver.
func unknownOption(cmd, arg string, known []string) error {
	if cmd == "set-webhook" || cmd == "login" {
		return usagef("La commande %s n'accepte pas d'option", cmd)
	}
	name, value, hasValue := strings.Cut(arg, "=")
	if full, err := matchLong(name, known); err == nil && hasValue && value != "" {
		return usagef("L'option %s n'accepte pas de valeur", full)
	}
	msg := "Option inconnue pour la commande " + cmd + " : " + textutil.CleanText(name, 40)
	if slices.Contains([]string{"--dry-run", "--config", "--allow-untrusted-config"}, name) {
		return usagef("%s", msg+"\nElle se place avant la commande :\n  sudo dockbump "+name+" "+cmd)
	}
	if near := textutil.Closest(name, known); near != "" {
		msg += "\nVouliez-vous dire « " + near + " » ?"
	}
	return usagef("%s", msg)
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
