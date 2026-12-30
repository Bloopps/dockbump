// Package registry lit, en lecture seule, les registres d'images (API « distribution » v2) et l'API de Docker Hub :
// liste des étiquettes et empreinte (digest) d'une étiquette, sans jamais télécharger d'image. Il sert à retrouver la
// version d'une image publiée sous une étiquette flottante (`latest`, `1`…) : l'étiquette versionnée qui porte la même
// empreinte (voir VersionOf).
//
// Aucune dépendance tierce. Les réponses sont des données extérieures : tailles, nombre de pages, d'étiquettes et de
// requêtes bornés, formats validés. Les identifiants et jetons ne sont jamais journalisés ni renvoyés dans une erreur.
package registry

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// Bornes de lecture.
const (
	MaxBody   = 4 << 20 // une réponse (liste d'étiquettes, manifeste, jeton)
	MaxPages  = 10      // pages de /tags/list
	MaxTags   = 20000   // étiquettes lues au total pour un dépôt
	MaxProbes = 30      // requêtes HEAD pour une recherche de version
	HubPages  = 3       // pages (de 100) de l'API Docker Hub
)

// ErrNotFound : le registre ne connaît pas ce dépôt ou cette étiquette.
var ErrNotFound = errors.New("introuvable sur le registre")

// ErrDenied : le registre refuse l'accès (dépôt privé sans identifiants, ou inexistant sur un registre qui ne le dit pas).
var ErrDenied = errors.New("accès refusé par le registre")

var (
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// Grammaire des noms de dépôt de la distribution (minuscules, séparateurs . _ __ - entre composantes).
	repoRE = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	tagRE  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	hostRE = regexp.MustCompile(`^[A-Za-z0-9.-]+(?::[0-9]{1,5})?$`)
)

// manifestTypes : types acceptés pour une empreinte d'étiquette. L'index (multi-architecture) d'abord : c'est
// l'empreinte qu'enregistre `docker pull` et que l'outil compare.
var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// Ref est une référence d'image décomposée.
type Ref struct {
	Host string // hôte du registre ; « docker.io » pour Docker Hub
	Repo string // dépôt ; « library/x » pour une image officielle de Docker Hub
	Tag  string
}

// ParseRef décompose une référence d'image (`traefik:v3`, `ghcr.io/owner/app:latest`…). Un digest éventuel est ignoré.
func ParseRef(image string) (Ref, bool) {
	repo, tag, _ := textutil.SplitRef(strings.TrimSpace(image))
	host := "docker.io"
	if i := strings.Index(repo, "/"); i > 0 {
		first := repo[:i]
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			host, repo = first, repo[i+1:]
		}
	}
	switch host {
	case "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com":
		host = "docker.io"
	}
	if host == "docker.io" && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	if !hostRE.MatchString(host) || !repoRE.MatchString(repo) || !tagRE.MatchString(tag) {
		return Ref{}, false
	}
	return Ref{Host: host, Repo: repo, Tag: tag}, true
}

// Client interroge les registres. Le zéro n'est pas utilisable : passer par New.
type Client struct {
	http *http.Client
	// baseURL remplace l'adresse de tous les registres (tests seulement) ; vide : https://<hôte>.
	baseURL string
	hubAPI  string
	creds   func(host string) (user, pass string)

	mu    sync.Mutex
	auths map[string]string // hôte + dépôt -> en-tête Authorization obtenu
}

// Options règle un Client. Les champs vides prennent leur valeur par défaut.
type Options struct {
	// BaseURL : adresse qui remplace celle de tous les registres. Réservé aux tests (127.0.0.1).
	BaseURL string
	// HubAPI : adresse de l'API Docker Hub (défaut https://hub.docker.com).
	HubAPI string
	// Creds : identifiants d'un registre (voir DockerConfigCreds) ; nil : accès anonyme.
	Creds   func(host string) (user, pass string)
	Timeout time.Duration
}

// New crée un client.
func New(o Options) *Client {
	if o.HubAPI == "" {
		o.HubAPI = "https://hub.docker.com"
	}
	if o.Timeout == 0 {
		o.Timeout = 15 * time.Second
	}
	if o.Creds == nil {
		o.Creds = func(string) (string, string) { return "", "" }
	}
	return &Client{
		http: &http.Client{Timeout: o.Timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Une redirection (stockage des blobs, CDN) ne reçoit jamais l'en-tête d'authentification d'origine ;
			// en HTTPS seulement, sauf pour l'adresse de test.
			if len(via) >= 5 {
				return errors.New("trop de redirections")
			}
			if req.URL.Scheme != "https" && !strings.HasPrefix(req.URL.String(), o.BaseURL+"/") {
				return errors.New("redirection hors HTTPS refusée")
			}
			req.Header.Del("Authorization")
			return nil
		}},
		baseURL: strings.TrimRight(o.BaseURL, "/"),
		hubAPI:  strings.TrimRight(o.HubAPI, "/"),
		creds:   o.Creds,
		auths:   map[string]string{},
	}
}

func (c *Client) base(r Ref) string {
	if c.baseURL != "" {
		return c.baseURL
	}
	if r.Host == "docker.io" {
		return "https://registry-1.docker.io"
	}
	return "https://" + r.Host
}

// do envoie une requête au registre, avec l'authentification déjà obtenue pour ce dépôt ; sur un 401, il obtient un
// jeton (ou utilise les identifiants en Basic) et réessaie une fois. L'appelant ferme le corps.
func (c *Client) do(method string, r Ref, path, accept string) (*http.Response, error) {
	key := r.Host + "/" + r.Repo
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequest(method, c.base(r)+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "dockbump/1.0")
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		c.mu.Lock()
		if a := c.auths[key]; a != "" {
			req.Header.Set("Authorization", a)
		}
		c.mu.Unlock()
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("registre %s injoignable", r.Host)
		}
		if resp.StatusCode != http.StatusUnauthorized || attempt > 0 {
			return resp, nil
		}
		challenge := resp.Header.Get("WWW-Authenticate")
		drain(resp)
		auth, err := c.authorize(r, challenge)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.auths[key] = auth
		c.mu.Unlock()
	}
}

// authorize répond à un défi WWW-Authenticate : jeton Bearer (anonyme, ou avec les identifiants) ou Basic.
func (c *Client) authorize(r Ref, challenge string) (string, error) {
	scheme, params := parseChallenge(challenge)
	user, pass := c.creds(r.Host)
	basic := ""
	if user != "" || pass != "" {
		basic = "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
	}
	switch scheme {
	case "basic":
		if basic == "" {
			return "", fmt.Errorf("registre %s : identifiants requis : %w", r.Host, ErrDenied)
		}
		return basic, nil
	case "bearer":
	default:
		return "", fmt.Errorf("registre %s : authentification non prise en charge", r.Host)
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Host == "" || (realm.Scheme != "https" && !(c.baseURL != "" && strings.HasPrefix(params["realm"], c.baseURL+"/"))) {
		return "", fmt.Errorf("registre %s : adresse de jeton refusée", r.Host)
	}
	q := realm.Query()
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	q.Set("scope", "repository:"+r.Repo+":pull")
	realm.RawQuery = q.Encode()
	req, err := http.NewRequest(http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "dockbump/1.0")
	if basic != "" {
		req.Header.Set("Authorization", basic)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("registre %s : jeton injoignable", r.Host)
	}
	defer drain(resp)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", fmt.Errorf("registre %s : jeton refusé (HTTP %d) : %w", r.Host, resp.StatusCode, ErrDenied)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registre %s : jeton refusé (HTTP %d)", r.Host, resp.StatusCode)
	}
	var tok struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := readJSON(resp, &tok); err != nil {
		return "", fmt.Errorf("registre %s : jeton illisible", r.Host)
	}
	t := tok.Token
	if t == "" {
		t = tok.AccessToken
	}
	if t == "" || strings.ContainsAny(t, " \t\r\n") || len(t) > 16<<10 {
		return "", fmt.Errorf("registre %s : jeton illisible", r.Host)
	}
	return "Bearer " + t, nil
}

// parseChallenge lit `Bearer realm="…",service="…"` : schéma en minuscules et paramètres.
func parseChallenge(h string) (string, map[string]string) {
	h = strings.TrimSpace(h)
	scheme, rest, _ := strings.Cut(h, " ")
	params := map[string]string{}
	for rest = strings.TrimSpace(rest); rest != ""; {
		k, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		k = strings.ToLower(strings.TrimSpace(k))
		var v string
		if strings.HasPrefix(after, `"`) {
			end := strings.Index(after[1:], `"`)
			if end < 0 {
				break
			}
			v, rest = after[1:1+end], after[2+end:]
		} else {
			v, rest, _ = strings.Cut(after, ",")
		}
		params[k] = strings.TrimSpace(v)
		rest = strings.TrimLeft(strings.TrimSpace(rest), ",")
		rest = strings.TrimSpace(rest)
	}
	return strings.ToLower(scheme), params
}

// Tags liste les étiquettes du dépôt (pages suivies par l'en-tête Link, bornées).
func (c *Client) Tags(r Ref) ([]string, error) {
	path := "/v2/" + r.Repo + "/tags/list?n=1000"
	var out []string
	for page := 0; page < MaxPages && path != ""; page++ {
		resp, err := c.do(http.MethodGet, r, path, "application/json")
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound {
			drain(resp)
			return nil, ErrNotFound
		}
		if resp.StatusCode != http.StatusOK {
			drain(resp)
			return nil, fmt.Errorf("registre %s : liste des tags refusée (HTTP %d)", r.Host, resp.StatusCode)
		}
		var body struct {
			Tags []string `json:"tags"`
		}
		next := nextLink(resp.Header.Get("Link"))
		if err := readJSON(resp, &body); err != nil {
			return nil, fmt.Errorf("registre %s : liste des tags illisible", r.Host)
		}
		for _, t := range body.Tags {
			if tagRE.MatchString(t) && len(out) < MaxTags {
				out = append(out, t)
			}
		}
		path = ""
		if next != "" && len(out) < MaxTags {
			if strings.HasPrefix(next, "/v2/"+r.Repo+"/tags/list") {
				path = next
			}
		}
	}
	return out, nil
}

// nextLink lit `</v2/…/tags/list?last=x&n=1000>; rel="next"` ; seule une adresse relative est suivie.
func nextLink(h string) string {
	for _, part := range strings.Split(h, ",") {
		target, attrs, ok := strings.Cut(part, ";")
		if !ok || !strings.Contains(strings.ReplaceAll(attrs, " ", ""), `rel="next"`) {
			continue
		}
		target = strings.TrimSpace(target)
		if strings.HasPrefix(target, "<") && strings.HasSuffix(target, ">") {
			return target[1 : len(target)-1]
		}
	}
	return ""
}

// Digest renvoie l'empreinte que le registre annonce pour une étiquette (requête HEAD ; si l'en-tête manque, le
// manifeste est lu et haché, comme le fait le registre).
func (c *Client) Digest(r Ref, tag string) (string, error) {
	if !tagRE.MatchString(tag) {
		return "", fmt.Errorf("tag invalide")
	}
	path := "/v2/" + r.Repo + "/manifests/" + tag
	resp, err := c.do(http.MethodHead, r, path, manifestTypes)
	if err != nil {
		return "", err
	}
	drain(resp)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", ErrNotFound
	case resp.StatusCode == http.StatusOK:
		if d := strings.TrimSpace(resp.Header.Get("Docker-Content-Digest")); d != "" {
			if !digestRE.MatchString(d) {
				return "", fmt.Errorf("registre %s : empreinte invalide", r.Host)
			}
			return d, nil
		}
	case resp.StatusCode != http.StatusMethodNotAllowed:
		return "", fmt.Errorf("registre %s : empreinte refusée (HTTP %d)", r.Host, resp.StatusCode)
	}
	resp, err = c.do(http.MethodGet, r, path, manifestTypes)
	if err != nil {
		return "", err
	}
	defer drain(resp)
	if resp.StatusCode == http.StatusNotFound {
		return "", ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registre %s : manifeste refusé (HTTP %d)", r.Host, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil || len(raw) > MaxBody {
		return "", fmt.Errorf("registre %s : manifeste illisible", r.Host)
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// TagDigest renvoie l'empreinte de l'image que désigne une référence complète (`traefik:v3`), sans la télécharger. "" sans
// erreur : le registre ne connaît pas cette étiquette. Une erreur : panne ou refus, rien à conclure.
func (c *Client) TagDigest(image string) (string, error) {
	r, ok := ParseRef(image)
	if !ok {
		return "", fmt.Errorf("référence d'image invalide")
	}
	d, err := c.Digest(r, r.Tag)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return d, err
}

// hubTag est une étiquette lue dans l'API Docker Hub.
type hubTag struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// hubTags lit les étiquettes d'une image Docker Hub avec leur empreinte (pages de 100, les plus récentes d'abord).
func (c *Client) hubTags(r Ref) ([]hubTag, error) {
	next := c.hubAPI + "/v2/repositories/" + r.Repo + "/tags?page_size=100&ordering=last_updated"
	var out []hubTag
	for page := 0; page < HubPages && next != ""; page++ {
		req, err := http.NewRequest(http.MethodGet, next, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "dockbump/1.0")
		req.Header.Set("Accept", "application/json")
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, errors.New("Docker Hub injoignable")
		}
		if resp.StatusCode == http.StatusNotFound {
			drain(resp)
			return nil, ErrNotFound
		}
		if resp.StatusCode != http.StatusOK {
			drain(resp)
			return nil, fmt.Errorf("Docker Hub : HTTP %d", resp.StatusCode)
		}
		var body struct {
			Next    string   `json:"next"`
			Results []hubTag `json:"results"`
		}
		if err := readJSON(resp, &body); err != nil {
			return nil, errors.New("Docker Hub : réponse illisible")
		}
		for _, t := range body.Results {
			if tagRE.MatchString(t.Name) && digestRE.MatchString(t.Digest) {
				out = append(out, t)
			}
		}
		next = ""
		if strings.HasPrefix(body.Next, c.hubAPI+"/v2/repositories/"+r.Repo+"/tags?") {
			next = body.Next
		}
	}
	return out, nil
}

func readJSON(resp *http.Response, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return err
	}
	if len(raw) > MaxBody {
		return errors.New("réponse trop grande")
	}
	return json.Unmarshal(raw, dst)
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxBody))
	resp.Body.Close()
}

// Available dit si le registre connaît l'image (référence complète, étiquette comprise) : false pour 404, 401 ou 403
// (inconnue, ou privée sans identifiants). Une erreur : panne, rien à conclure.
func (c *Client) Available(image string) (bool, error) {
	r, ok := ParseRef(image)
	if !ok {
		return false, fmt.Errorf("référence d'image invalide")
	}
	resp, err := c.do(http.MethodHead, r, "/v2/"+r.Repo+"/manifests/"+r.Tag, manifestTypes)
	if err != nil {
		if errors.Is(err, ErrDenied) {
			return false, nil
		}
		return false, err
	}
	drain(resp)
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		return false, nil
	}
	return false, fmt.Errorf("registre %s : réponse HTTP %d", r.Host, resp.StatusCode)
}

// Description renvoie la description d'une image Docker Hub (courte et longue), pour y chercher des liens vers son
// dépôt de sources. "" sans erreur pour une image d'un autre registre ou inconnue de Docker Hub. Le texte est une
// donnée extérieure : il ne sert qu'à extraire des candidats, jamais à être affiché.
func (c *Client) Description(image string) (string, error) {
	r, ok := ParseRef(image)
	if !ok || r.Host != "docker.io" {
		return "", nil
	}
	req, err := http.NewRequest(http.MethodGet, c.hubAPI+"/v2/repositories/"+r.Repo+"/", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "dockbump/1.0")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", errors.New("Docker Hub injoignable")
	}
	if resp.StatusCode == http.StatusNotFound {
		drain(resp)
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		drain(resp)
		return "", fmt.Errorf("Docker Hub : HTTP %d", resp.StatusCode)
	}
	var body struct {
		Description     string `json:"description"`
		FullDescription string `json:"full_description"`
	}
	if err := readJSON(resp, &body); err != nil {
		return "", errors.New("Docker Hub : réponse illisible")
	}
	return body.Description + "\n" + body.FullDescription, nil
}
