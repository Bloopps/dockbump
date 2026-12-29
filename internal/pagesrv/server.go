package pagesrv

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/Bloopps/dockbump/internal/page"
)

//go:embed web/index.html web/app.js web/app.css
var assets embed.FS

// csp : la page n'a besoin que d'elle-même (ni police, ni script, ni image extérieurs), et ne se laisse pas encadrer.
const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// State : ce que /etat.json renvoie. Snapshot est absent quand aucun instantané lisible n'existe : Screen dit alors pourquoi, à
// la place de la page. Down : l'outil ne tourne plus ; la page montre le dernier état connu, sans rien annoncer, et la commande
// qui dit pourquoi.
type State struct {
	Schema   int            `json:"schema"`
	Now      int64          `json:"now"`
	Snapshot *page.Snapshot `json:"snapshot,omitempty"`
	Screen   *Screen        `json:"screen,omitempty"`
	Down     *Command       `json:"down,omitempty"`
}

// Screen : un écran sans instantané : ce qui se passe, ce qui va se passer, la commande utile.
type Screen struct {
	Tone  string   `json:"tone"`
	Icon  string   `json:"icon"`
	Title string   `json:"title"`
	Text  string   `json:"text"`
	Act   *Command `json:"act,omitempty"`
}

// Command : la commande utile, et ce qu'elle fait.
type Command struct {
	Label string `json:"label"`
	Cmd   string `json:"cmd"`
}

var (
	checkNow = &Command{"Lancer une vérification", "sudo dockbump check"}

	screenEmpty  = &Screen{"grey", "clock", "Aucune vérification enregistrée", "La page se remplira à la première vérification.", checkNow}
	screenRuns   = &Screen{"grey", "clock", "Vérification en cours", "La page s'affichera d'elle-même dans une minute ou deux.", nil}
	screenBroken = &Screen{page.ToneAmber, page.IconWarn, "Dernière vérification illisible", "La page reviendra à la prochaine vérification.", checkNow}
	screenOld    = &Screen{"grey", "clock", "dockbump a changé de version", "La page reviendra à la prochaine vérification.", checkNow}
	screenNewer  = &Screen{page.ToneAmber, page.IconWarn, "Page à redémarrer", "dockbump a changé de version.",
		&Command{"Redémarrer la page", "sudo systemctl restart dockbump-page"}}
)

// runMax : un passage commencé depuis plus longtemps, sans instantané, a été interrompu.
const runMax = 30 * time.Minute

// Options : tout ce qui change entre la production et les tests.
type Options struct {
	Dir   string           // dossier de l'instantané (…/page)
	Host  string           // « adresse:port » d'écoute : l'en-tête Host doit lui être égal
	Local bool             // écoute aussi sur le bouclage (Loopback) : « localhost:port » et « 127.0.0.1:port » acceptés
	Now   func() time.Time // horloge (défaut : l'heure réelle)
}

// Server est le serveur de la page.
type Server struct {
	dir   string
	host  string
	names []string // en-têtes Host acceptés
	now   func() time.Time
}

// New crée le serveur.
func New(o Options) *Server {
	s := &Server{dir: o.Dir, host: o.Host, now: o.Now}
	if s.now == nil {
		s.now = time.Now
	}
	s.names = []string{o.Host}
	if _, port, err := net.SplitHostPort(o.Host); err == nil && o.Local {
		s.names = append(s.names, "localhost:"+port, "127.0.0.1:"+port)
	}
	return s
}

// state compose la réponse de /etat.json.
func (s *Server) state() State {
	st := State{Schema: page.Schema, Now: s.now().Unix()}
	snap, err := page.Read(s.dir)
	switch {
	case err == nil:
		st.Snapshot = snap
	case errors.Is(err, page.ErrSchema):
		st.Screen = screenNewer
	case errors.Is(err, page.ErrOld):
		st.Screen = screenOld
	case errors.Is(err, fs.ErrNotExist):
		st.Screen = screenEmpty
	default:
		st.Screen = screenBroken
	}
	if st.Screen != nil && st.Screen != screenNewer && page.Running(s.dir, s.now(), runMax) {
		st.Screen = screenRuns // rien à lancer : le résultat arrive
	}
	st.Down = downFor(st.Now, st.Snapshot)
	return st
}

func (s *Server) headers(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
}

var types = map[string]string{
	"/":          "text/html; charset=utf-8",
	"/app.js":    "text/javascript; charset=utf-8",
	"/app.css":   "text/css; charset=utf-8",
	"/etat.json": "application/json; charset=utf-8",
}

var files = map[string]string{"/": "web/index.html", "/app.js": "web/app.js", "/app.css": "web/app.css"}

// ServeHTTP : lecture seule, rien d'autre que les quatre routes de la page.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.headers(w)
	if !slices.Contains(s.names, r.Host) { // protection contre le rebinding DNS : joignable par son adresse seulement, pas par un nom
		http.Error(w, "Cette page ne s'ouvre que par son adresse : https://"+s.host+"/", http.StatusMisdirectedRequest)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "méthode refusée", http.StatusMethodNotAllowed)
		return
	}
	ct, known := types[r.URL.Path]
	if !known {
		http.NotFound(w, r)
		return
	}
	var body []byte
	if r.URL.Path == "/etat.json" {
		var err error
		if body, err = json.Marshal(s.state()); err != nil {
			http.Error(w, "erreur interne", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
	} else {
		var err error
		if body, err = assets.ReadFile(files[r.URL.Path]); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

// newHTTPServer : le serveur HTTP, avec des délais et une taille d'en-têtes bornés (un client lent ou bavard ne garde pas
// de connexion ouverte indéfiniment).
func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: log.New(quietLog{log.Default()}, "", 0)}
}

// Serve écoute jusqu'à l'annulation de ctx, puis s'arrête proprement : en https avec cert sur ln (le réseau), en http sur local
// s'il n'est pas nil (la machine elle-même : rien n'y passe par le réseau).
func Serve(ctx context.Context, ln, local net.Listener, cert *Cert, h http.Handler) error {
	srv := newHTTPServer(h)
	done := make(chan error, 1)
	if local != nil {
		go func() { _ = srv.Serve(local) }() // en plus de l'adresse du réseau : c'est elle qui décide de la fin
	}
	go func() { done <- srv.Serve(tls.NewListener(ln, cert.TLS())) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := srv.Shutdown(shutdown)
	if serveErr := <-done; serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return err
}

// Listen ouvre l'écoute : l'adresse privée de l'interface de la route par défaut, sur ce port.
func Listen(port int) (net.Listener, string, error) {
	if err := validPort(port); err != nil {
		return nil, "", err
	}
	ip, err := ListenIP("/proc/net/route", ifaceAddrs)
	if err != nil {
		return nil, "", err
	}
	if port < 1 {
		return nil, "", fmt.Errorf("port invalide : %d", port)
	}
	return listenOn(ip, port)
}

// Loopback ouvre l'écoute sur 127.0.0.1, au même port : la page s'ouvre alors sur la machine elle-même par
// « http://localhost:PORT/ ». nil si ce n'est pas possible (port déjà pris là) : la page reste joignable par son adresse.
func Loopback(host string) net.Listener {
	h, port, err := net.SplitHostPort(host)
	if err != nil || net.ParseIP(h).IsLoopback() {
		return nil
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil
	}
	return ln
}

// validPort : un vrai port de service (le port 0, « n'importe lequel », n'est que pour les tests, par ListenAt).
func validPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port invalide : %d", port)
	}
	return nil
}

func listenOn(ip net.IP, port int) (net.Listener, string, error) {
	if err := CheckListenable(ip); err != nil {
		return nil, "", err
	}
	if port < 0 || port > 65535 {
		return nil, "", fmt.Errorf("port invalide : %d", port)
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	if err != nil {
		return nil, "", err
	}
	return ln, ln.Addr().String(), nil // le port réel (pas celui demandé : 0 en test)
}

// ListenAt ouvre l'écoute sur une adresse donnée (« 127.0.0.1:8095 »), refusée si elle n'est pas privée.
func ListenAt(addr string) (net.Listener, string, error) {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", err
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return nil, "", fmt.Errorf("port invalide : %q", p)
	}
	return listenOn(net.ParseIP(h), port)
}

// Dir : le dossier de l'instantané sous un dossier d'état.
func Dir(stateDir string) string { return filepath.Join(stateDir, page.Dir) }
