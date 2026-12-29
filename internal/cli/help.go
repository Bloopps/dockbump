package cli

import (
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// L'aide. « help » : les commandes de tous les jours. « help --all » : toutes, et les options générales. « help COMMANDE » (ou
// « COMMANDE --help ») : une commande en détail. Une commande de subcommands sans fiche ici fait échouer les tests.

type helpEntry struct {
	name, args string
	brief      string      // une ligne, sans point
	rare       bool        // absente de l'aide courte
	text       []string    // une idée par ligne
	opts       [][2]string // option, effet
	examples   []string
}

type helpGroup struct {
	title   string
	entries []helpEntry
}

const helpIntro = "dockbump surveille vos applications Docker Compose et installe leurs mises à jour."

const helpNames = "NOM : une application (« boutique ») ou un de ses services (« boutique/web »)."

var helpYes = [2]string{"--yes", "Ne pas demander de confirmation"}

var helpGroups = []helpGroup{
	{"Au quotidien", []helpEntry{
		{name: "check", args: "[NOM…]", brief: "Rechercher les nouvelles versions, sans rien installer",
			text: []string{"Recherche les nouvelles versions et les failles de sécurité, puis affiche le résultat.",
				"Sans NOM, toutes les applications suivies sont vérifiées."},
			opts:     [][2]string{{"--notify", "Envoyer aussi le résultat par notification"}},
			examples: []string{"sudo dockbump check", "sudo dockbump check boutique"}},
		{name: "now", args: "NOM…", brief: "Installer une nouvelle version sans attendre",
			text: []string{"Installe la nouvelle version sans tenir compte du délai ni des heures d'installation.",
				"Sans --yes, affiche seulement ce qui serait installé."},
			opts:     [][2]string{{"--yes", "Installer"}},
			examples: []string{"sudo dockbump now boutique --yes"}},
		{name: "revert", args: "NOM…", brief: "Revenir à la version précédente",
			text: []string{"Annule la dernière mise à jour installée par dockbump, si elle a moins de 30 jours.",
				"Vos données ne sont pas modifiées. Si la nouvelle version les a converties, l'ancienne peut ne plus savoir les lire."},
			opts:     [][2]string{{"--plugin PLUGIN", "Revenir à la version précédente d'un plugin Traefik"}, helpYes},
			examples: []string{"sudo dockbump revert boutique/web"}},
		{name: "hold", args: "NOM…", brief: "Suspendre les mises à jour",
			text:     []string{"Une application en pause n'est ni vérifiée ni mise à jour, jusqu'à la commande unhold."},
			examples: []string{"sudo dockbump hold boutique"}},
		{name: "unhold", args: "NOM…", brief: "Reprendre les mises à jour",
			examples: []string{"sudo dockbump unhold boutique"}},
	}},
	{"Réglages", []helpEntry{
		{name: "edit", args: "[APPLICATION]", brief: "Modifier les réglages",
			text: []string{"Ouvre un menu. Rien n'est enregistré avant votre accord, et l'ancien fichier est sauvegardé."},
			opts: [][2]string{{"--fichier", "Ouvrir le fichier de réglages dans un éditeur de texte"}, helpYes}},
		{name: "list", brief: "Afficher les applications suivies",
			opts: [][2]string{{"--all", "Afficher aussi les applications non suivies"},
				{"--details", "Afficher chaque service, avec son image, son dépôt GitHub et son dossier"}, {"--json", "Tout afficher au format JSON, pour un script"}}},
		{name: "add", args: "APPLICATION…", brief: "Suivre une application",
			opts:     [][2]string{{"--mode MODE", "notify (prévenir, par défaut), auto (installer) ou manual (ignorer)"}, helpYes},
			examples: []string{"sudo dockbump add boutique"}},
		{name: "delete", args: "APPLICATION…", brief: "Ne plus suivre une application",
			text:     []string{"Ses conteneurs et ses images ne sont pas touchés."},
			opts:     [][2]string{{"--keep-state", "Conserver son historique"}, helpYes},
			examples: []string{"sudo dockbump delete boutique"}},
		{name: "login", args: "REGISTRE", brief: "Se connecter à un registre d'images privées",
			text: []string{"Demande un compte et un jeton en lecture seule, ou propose une connexion déjà faite sur ce serveur avec docker login.",
				"La connexion n'est enregistrée que si dockbump peut lire les images des applications suivies.",
				"Pour un script, le compte puis le jeton se donnent sur l'entrée standard, un par ligne, jamais en argument."},
			examples: []string{"sudo dockbump login ghcr.io"}},
		{name: "set-webhook", brief: "Configurer les notifications",
			text: []string{"Demande l'adresse d'un webhook (Discord, ntfy ou autre), puis envoie un message de test.",
				"Pour un script, l'adresse se donne sur l'entrée standard, jamais en argument."}},
		{name: "notify-test", brief: "Envoyer un message de test"},
	}},
	{"Installation", []helpEntry{
		{name: "init", brief: "Installer et configurer dockbump",
			text: []string{"Pose quelques questions, puis affiche un récapitulatif. Rien n'est installé avant votre accord.",
				"Sur un serveur déjà configuré, ne pose que les questions restées sans réponse."},
			opts: [][2]string{{"--check", "Vérifier l'installation, sans rien modifier"}, {"--force", "Refaire la configuration (l'ancienne est sauvegardée)"},
				{"--yes", "Ne poser aucune question"}, {"--mode MODE", "notify (prévenir), auto (installer) ou manual (ignorer)"},
				{"--delai DURÉE", "Délai avant une installation automatique : 1d, 3d, 12h…"},
				{"--include NOMS", "Ne suivre que ces applications, séparées par des virgules"},
				{"--exclude NOMS", "Ne pas suivre ces applications"},
				{"--passage run", "Vérification automatique : appliquer les réglages"},
				{"--passage check", "Vérification automatique : observer, sans message ni installation"},
				{"--no-install", "Configurer sans installer le programme ni ses services"},
				{"--skip-checks", "Continuer malgré les points à corriger"}}},
		{name: "update", brief: "Mettre à jour dockbump",
			text: []string{"Vos réglages, votre historique et vos conteneurs ne sont pas modifiés."},
			opts: [][2]string{{"--check", "Chercher une nouvelle version, sans l'installer"}}},
		{name: "uninstall", brief: "Désinstaller dockbump",
			text: []string{"Affiche ce qui sera supprimé et propose de garder vos réglages. Vos conteneurs et vos images ne sont pas touchés."},
			opts: [][2]string{{"--keep-data", "Garder les réglages et l'historique"}, helpYes}},
	}},
	{"Avancé", []helpEntry{
		{name: "run", args: "[NOM…]", rare: true, brief: "Vérifier et appliquer les réglages, comme la vérification automatique",
			text: []string{"Envoie les notifications et installe les versions prêtes des applications en installation automatique."}},
		{name: "validate", rare: true, brief: "Contrôler les réglages et la détection des applications",
			opts: [][2]string{{"--online", "Vérifier aussi que les dépôts GitHub écrits à la main existent"}}},
		{name: "migrate", rare: true, brief: "Mettre à jour les services systemd de dockbump",
			opts: [][2]string{helpYes}},
		{name: "page", rare: true, brief: "Lancer la page web dans ce terminal",
			opts: [][2]string{{"--port PORT", "Port à utiliser (8095 par défaut)"}}},
		{name: "ignore-issue", args: "DÉPÔT#N", rare: true, brief: "Ne plus tenir compte d'une issue GitHub d'un plugin Traefik",
			text:     []string{"L'issue ne bloque plus l'installation du plugin et n'est plus signalée."},
			examples: []string{"sudo dockbump ignore-issue exemple/plugin#12"}},
		{name: "unignore-issue", args: "DÉPÔT#N", rare: true, brief: "Tenir compte à nouveau d'une issue"},
		{name: "version", rare: true, brief: "Afficher la version"},
		{name: "help", args: "[COMMANDE]", rare: true, brief: "Afficher l'aide"},
	}},
}

var helpGlobals = [][2]string{
	{"--dry-run", "Simuler la commande : rien n'est modifié"},
	{"--config FICHIER", "Utiliser un autre fichier de réglages"},
	{"--allow-untrusted-config", "Accepter un fichier de réglages qui n'appartient pas à root (tests)"},
}

func helpFor(name string) *helpEntry {
	for _, g := range helpGroups {
		for i := range g.entries {
			if g.entries[i].name == name {
				return &g.entries[i]
			}
		}
	}
	return nil
}

// commandNames : les noms des commandes, dans l'ordre de l'aide.
func commandNames() []string {
	var out []string
	for _, g := range helpGroups {
		for _, e := range g.entries {
			out = append(out, e.name)
		}
	}
	return out
}

func (e helpEntry) usage() string { return strings.TrimSpace(e.name + " " + e.args) }

// table : deux colonnes ; un effet trop long pour le terminal continue sous le premier mot.
func (p palette) table(rows [][2]string, least int) []string {
	w := least
	for _, r := range rows {
		w = max(w, visible(r[0]))
	}
	room := 0
	if p.width > 0 {
		room = max(20, min(p.width-1, wideFrame)-w-5)
	}
	var out []string
	for _, r := range rows {
		left := p.accent(padRight(r[0], w))
		for _, l := range wrapWords(r[1], room) {
			out = append(out, "  "+left+"   "+l)
			left = strings.Repeat(" ", w)
		}
	}
	return out
}

func helpOverview(p palette, all bool) string {
	out := []string{helpIntro, "", p.wrap("1", "Utilisation") + " : sudo dockbump COMMANDE"}
	for _, g := range helpGroups {
		var rows [][2]string
		for _, e := range g.entries {
			if all || !e.rare {
				rows = append(rows, [2]string{e.usage(), e.brief})
			}
		}
		if len(rows) > 0 {
			out = append(append(out, "", p.wrap("1", g.title)), p.table(rows, 24)...)
		}
	}
	if all {
		out = append(append(out, "", p.wrap("1", "Options générales, à placer avant la commande")), p.table(helpGlobals, 24)...)
	}
	out = append(out, "", helpNames, "", "Aide d'une commande : dockbump help COMMANDE")
	if !all {
		out = append(out, "Toutes les commandes : dockbump help --all")
	}
	return strings.Join(out, "\n") + "\n"
}

func helpDetail(p palette, e *helpEntry) string {
	use := e.usage()
	if len(e.opts) > 0 {
		use += " [OPTIONS]"
	}
	width := 0
	if p.width > 0 {
		width = max(20, min(p.width-1, wideFrame))
	}
	out := []string{e.brief + ".", "", p.wrap("1", "Utilisation") + " : sudo dockbump " + use}
	if len(e.text) > 0 {
		out = append(out, "")
		for _, t := range e.text {
			out = append(out, wrapWords(t, width)...)
		}
	}
	if len(e.opts) > 0 {
		out = append(append(out, "", p.wrap("1", "Options")), p.table(e.opts, 0)...)
	}
	if len(e.examples) > 0 {
		out = append(out, "", p.wrap("1", map[bool]string{true: "Exemples", false: "Exemple"}[len(e.examples) > 1]))
		for _, x := range e.examples {
			out = append(out, "  "+p.accent(x))
		}
	}
	if strings.Contains(e.args, "NOM") {
		out = append(out, "", helpNames)
	}
	return strings.Join(out, "\n") + "\n"
}

// helpText : l'aide demandée. cmd et rest sont ceux de la ligne de commande : « help », « help check », « check --help ».
func helpText(p palette, cmd string, rest []string) (string, error) {
	if cmd == "help" {
		if slices.Contains(rest, "--all") {
			return helpOverview(p, true), nil
		}
		cmd = ""
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") {
				cmd = a
				break
			}
		}
	}
	if cmd == "" {
		return helpOverview(p, false), nil
	}
	if e := helpFor(cmd); e != nil {
		return helpDetail(p, e), nil
	}
	return "", unknownCommand(cmd)
}

func unknownMode() error {
	return usagef("L'option --mode attend notify (prévenir), auto (installer automatiquement) ou manual (ignorer)")
}

func unknownCommand(cmd string) error {
	msg := "Commande inconnue : " + textutil.CleanText(cmd, 40)
	if near := textutil.Closest(cmd, commandNames()); near != "" {
		msg += "\nVouliez-vous dire « " + near + " » ?"
	}
	return usagef("%s", msg)
}
