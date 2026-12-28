package cli

import (
	"context"
	"net"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/Bloopps/dockbump/internal/pagesrv"
)

// pageCmd sert la page de suivi : lecture seule de page/page.json (écrit par les passages). Elle ne lit ni la configuration
// ni l'état, ne prend pas le verrou et ne lance aucune commande : elle peut tourner en parallèle d'un passage, sous un
// utilisateur sans droits (unité dockbump-page.service). Elle n'écrit que son certificat, dans son propre dossier
// ($CACHE_DIRECTORY, donné par l'unité).
func pageCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	port := pagesrv.DefaultPort
	if v := sub.values["--port"]; len(v) > 0 {
		n, err := strconv.Atoi(v[len(v)-1])
		if err != nil || n < 1 || n > 65535 {
			return 0, usagef("L'option --port attend un nombre entre 1 et 65535")
		}
		port = n
	}
	var (
		ln   net.Listener
		host string
		err  error
	)
	// Réservé aux tests : adresse de remplacement, acceptée seulement en local (127.0.0.1) ; sinon l'adresse privée
	// de l'interface de la route par défaut.
	if a := env.Getenv("DOCKBUMP_PAGE_ADDR"); a != "" {
		if h, _, e := net.SplitHostPort(a); e == nil && net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback() {
			ln, host, err = pagesrv.ListenAt(a)
		} else {
			return 0, usagef("DOCKBUMP_PAGE_ADDR n'accepte qu'une adresse locale (127.0.0.1:PORT)")
		}
	} else {
		ln, host, err = pagesrv.Listen(port)
	}
	if err != nil {
		return 0, err
	}
	local := pagesrv.Loopback(host)
	srv := pagesrv.New(pagesrv.Options{Dir: pagesrv.Dir(toolPaths(env, g).StateDir), Host: host, Local: local != nil, Now: env.Now})

	ctx := env.PageContext
	if ctx == nil {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
	}
	ip, _, _ := net.SplitHostPort(host)
	dir := env.Getenv("CACHE_DIRECTORY")
	cert, err := pagesrv.NewCert(dir, net.ParseIP(ip), env.Now)
	if cert == nil {
		return 0, err
	}
	log("Page web : https://" + host + "/")
	log("Le navigateur affichera un avertissement à la première visite : le certificat est propre à cette page.")
	log("Empreintes SHA-256 du certificat (le navigateur en affiche une) :")
	for _, p := range cert.Prints() {
		log("  " + p)
	}
	if dir == "" || err != nil {
		log("Le certificat ne peut pas être conservé : l'avertissement reviendra à chaque redémarrage. Pour corriger : sudo dockbump migrate")
	}
	if _, p, err := net.SplitHostPort(host); err == nil && local != nil {
		log("Depuis ce serveur : http://localhost:" + p + "/")
	}
	if err := pagesrv.Serve(ctx, ln, local, cert, srv); err != nil {
		return 0, err
	}
	return 0, nil
}
