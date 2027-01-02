// Package notify envoie les notifications (Discord, ntfy ou JSON) et construit le rapport d'un passage.
//
// L'URL du webhook est un secret : elle est lue dans un fichier, ne figure dans aucun message d'erreur ni aucun
// journal. Piège de Go : les erreurs de net/http (*url.Error) contiennent l'URL ; on ne journalise donc que le
// type de l'erreur.
package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// DiscordMax est la longueur maximale (en caractères) d'un message Discord.
const DiscordMax = 1900

// Formats de notification.
const (
	FormatDiscord = "discord"
	FormatNtfy    = "ntfy"
	FormatJSON    = "json"
)

// PostFunc envoie un message. Elle peut renvoyer une erreur dont le texte contient l'URL : l'appelant n'en journalise que la raison (Reason).
type PostFunc func(url string, body []byte, headers map[string]string) error

// Notifier envoie un message court.
type Notifier struct {
	URLFile string
	Format  string
	DryRun  bool
	Log     func(string)
	Post    PostFunc
	Failure string // pourquoi le dernier envoi raté n'est pas parti (Reason)
	address string // adresse pas encore enregistrée (NewFor) ; vide : celle de URLFile
}

// New crée un Notifier qui envoie réellement en HTTP (délai de 10 s).
func New(urlFile, format string, log func(string), dryRun bool) *Notifier {
	return &Notifier{URLFile: urlFile, Format: format, DryRun: dryRun, Log: log, Post: httpPost}
}

// NewFor : comme New, pour une adresse validée mais pas encore enregistrée.
func NewFor(address, format string, log func(string)) *Notifier {
	n := New("", format, log, false)
	n.address = address
	return n
}

// HTTPStatusError est l'erreur d'un POST refusé par le serveur.
type HTTPStatusError struct{ Code int }

func (e *HTTPStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }

func httpPost(url string, body []byte, headers map[string]string) error {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return &HTTPStatusError{resp.StatusCode}
	}
	return nil
}

// Reason dit pourquoi un envoi a échoué, sans jamais reprendre le texte de l'erreur : il peut contenir l'URL du webhook.
func Reason(err error) string {
	var status *HTTPStatusError
	var netErr net.Error
	switch {
	case errors.As(err, &status):
		return fmt.Sprintf("refusé par le serveur (HTTP %d)", status.Code)
	case errors.As(err, &netErr) && netErr.Timeout():
		return "le serveur n'a pas répondu à temps"
	case errors.As(err, &netErr):
		return "la connexion au serveur a échoué"
	}
	return "envoi impossible"
}

// URL lit l'URL du webhook dans son fichier ; vide si le fichier est absent ou illisible.
func (n *Notifier) URL() string {
	if n.address != "" {
		return n.address
	}
	if n.URLFile == "" {
		return ""
	}
	b, err := os.ReadFile(n.URLFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

var icons = map[string]string{"info": "ℹ️", "ok": "✅", "warn": "⚠️", "error": "🚨"}

type discordBody struct {
	Content         string           `json:"content"`
	AllowedMentions map[string][]any `json:"allowed_mentions"`
}

type jsonBody struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	Level string `json:"level"`
}

func encode(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// titleHeader : un titre dans un en-tête HTTP. Les accents y passent encodés (RFC 2047), que ntfy sait relire ; un titre
// sans accent reste tel quel.
func titleHeader(s string) string { return mime.BEncoding.Encode("utf-8", s) }

// Budget : longueur du corps d'un message (caractères). Discord coupe à 2000 ; ntfy à 4096 octets, accents compris.
func Budget(format string) int {
	if format == FormatDiscord {
		return ReportBudget
	}
	return LongBudget
}

// Ready dit si une adresse est enregistrée : sans elle, rien ne part et rien ne doit être retenu comme annoncé.
func (n *Notifier) Ready() bool { return n.URL() != "" }

// Send envoie un message. Sans URL (ou fichier illisible) : rien. En simulation : seulement journalisé.
// Elle dit si le message est parti : faux seulement quand l'envoi a échoué (rien à renvoyer en simulation ou sans URL).
func (n *Notifier) Send(title, text, level string) bool {
	if n.DryRun {
		n.Log("Simulation, message non envoyé : " + title)
		return true
	}
	url := n.URL()
	if url == "" {
		return true
	}
	headers := map[string]string{"User-Agent": "dockbump/1.0"}
	var body []byte
	switch n.Format {
	case FormatDiscord:
		content := icons[level] + " **" + title + "**\n" + text
		if utf8.RuneCountInString(content) > DiscordMax {
			content = string([]rune(content)[:DiscordMax])
		}
		body = encode(discordBody{Content: content, AllowedMentions: map[string][]any{"parse": {}}})
		headers["Content-Type"] = "application/json"
	case FormatNtfy:
		body = []byte(text)
		headers["Title"] = titleHeader(title)
		if level == "error" {
			headers["Priority"] = "high"
		} else {
			headers["Priority"] = "default"
		}
	default:
		body = encode(jsonBody{Title: title, Text: text, Level: level})
		headers["Content-Type"] = "application/json"
	}
	if err := n.Post(url, body, headers); err != nil {
		// jamais l'URL (ni le texte de l'erreur, qui peut la contenir) dans le journal
		n.Failure = Reason(err)
		n.Log("Le message n'a pas pu être envoyé : " + n.Failure + ".")
		return false
	}
	return true
}
