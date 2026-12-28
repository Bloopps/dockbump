package notify

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Bloopps/dockbump/internal/config"
)

var (
	discordWebhookRE = regexp.MustCompile(`^https://(?:(?:ptb|canary)\.)?discord(?:app)?\.com/api/(?:v[0-9]{1,2}/)?webhooks/[0-9]{5,25}/[A-Za-z0-9_-]{20,120}$`)
	genericURLRE     = regexp.MustCompile(`^https?://[^\s/]+(?:/\S*)?$`)
	discordLikeRE    = regexp.MustCompile(`(?i)^[a-z]*:?/*[^/\s]*discord`)
)

// FormatName : le format d'un webhook, tel qu'on le montre.
func FormatName(format string) string {
	switch format {
	case FormatDiscord:
		return "Discord"
	case FormatNtfy:
		return "ntfy"
	}
	return "webhook"
}

// CheckWebhookURL valide l'URL saisie. Les messages d'erreur ne répètent jamais l'URL (c'est un secret).
func CheckWebhookURL(url, format string) (string, error) {
	url = strings.TrimSpace(url)
	if url == "" || utf8.RuneCountInString(url) > 600 {
		return "", &config.Error{Msg: "Adresse vide ou trop longue."}
	}
	if format == FormatDiscord {
		if !discordWebhookRE.MatchString(url) {
			return "", &config.Error{Msg: "Adresse de webhook Discord non valide.\nElle a cette forme : https://discord.com/api/webhooks/<id>/<jeton>"}
		}
	} else if !genericURLRE.MatchString(url) {
		return "", &config.Error{Msg: "Adresse non valide.\nElle commence par https:// ou http://, par exemple https://ntfy.exemple.fr/dockbump"}
	}
	return url, nil
}

// WriteSecretFile écrit un fichier secret de façon atomique : droits 600 dès sa création, jamais lisible par d'autres.
func WriteSecretFile(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".secret-")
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
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// DetectFormat : Discord si l'URL est un webhook Discord ; sinon ntfy si le serveur répond à /v1/health (probe renvoie
// le code HTTP, 0 si injoignable) ; sinon JSON (corps {"title","message","level"}).
func DetectFormat(url string, probe func(string) int) string {
	url = strings.TrimSpace(url)
	if discordWebhookRE.MatchString(url) {
		return FormatDiscord
	}
	if m := regexp.MustCompile(`^(https?://[^\s/]+)`).FindString(url); m != "" && probe != nil && probe(m+"/v1/health") == 200 {
		return FormatNtfy
	}
	return FormatJSON
}

// ReadWebhook lit une URL de webhook par read et la valide, sans rien écrire. Renvoie l'URL et son format détecté.
func ReadWebhook(read func() (string, error), probe func(string) int) (url, format string, err error) {
	raw, err := read()
	if err != nil {
		return "", "", &config.Error{Msg: "Adresse vide ou trop longue."}
	}
	format = DetectFormat(raw, probe)
	if format != FormatDiscord && discordLikeRE.MatchString(strings.TrimSpace(raw)) {
		return "", "", &config.Error{Msg: "Adresse de webhook Discord incomplète.\nElle a cette forme : https://discord.com/api/webhooks/<id>/<jeton>"}
	}
	url, err = CheckWebhookURL(raw, format)
	return url, format, err
}

// SaveWebhook enregistre une URL validée et son format, en 600.
func SaveWebhook(path, fmtPath, url, format string) error {
	if err := WriteSecretFile(path, url+"\n"); err != nil {
		return err
	}
	return WriteSecretFile(fmtPath, format+"\n")
}

// SetWebhook enregistre l'URL du webhook dans path (droits 600) et son format détecté dans fmtPath. L'URL est lue par
// read (saisie masquée ou entrée standard) ; elle n'est JAMAIS un argument de ligne de commande (historique du shell,
// `ps`) ni affichée. Renvoie le format retenu.
func SetWebhook(path, fmtPath string, dryRun bool, read func() (string, error), probe func(string) int, log func(string)) (string, error) {
	url, format, err := ReadWebhook(read, probe)
	if err != nil {
		return "", err
	}
	if dryRun {
		log(fmt.Sprintf("Simulation : l'adresse est valide (%s). Elle n'a pas été enregistrée.", FormatName(format)))
		return format, nil
	}
	if err := SaveWebhook(path, fmtPath, url, format); err != nil {
		return "", err
	}
	log(fmt.Sprintf("Adresse enregistrée (%s).", FormatName(format)))
	return format, nil
}
