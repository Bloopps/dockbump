// Package smoke fait les vérifications réseau d'un service après sa mise à jour : URL écrite par le propriétaire
// (verifier_url) et ports exposés par l'image.
package smoke

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"time"
)

// Status renvoie le code HTTP d'un GET sans suivre les redirections ; 0 si la connexion échoue.
func Status(url string, timeout time.Duration) int {
	client := &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", "dockbump/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode
}

// Default est la vérification utilisée par défaut : délai de 10 s.
func Default(url string) int { return Status(url, 10*time.Second) }

// PortResult : ce qu'un port répond. Open : la connexion TCP est acceptée. Code : code HTTP s'il parle HTTP (0 sinon :
// autre protocole, TLS, ou rien de lisible dans le délai).
type PortResult struct {
	Open bool
	Code int
}

// Port ouvre une connexion TCP vers addr (« ip:port ») ; si elle est acceptée, envoie « GET / » et lit seulement la
// ligne d'état et les en-têtes (bornés). Ne suit aucune redirection, ne lit pas le corps.
func Port(addr string, timeout time.Duration) PortResult {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return PortResult{}
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	req := "GET / HTTP/1.1\r\nHost: " + addr + "\r\nUser-Agent: dockbump/1.0\r\nConnection: close\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		return PortResult{Open: true}
	}
	resp, err := http.ReadResponse(bufio.NewReader(io.LimitReader(conn, 64<<10)), nil)
	if err != nil {
		return PortResult{Open: true}
	}
	resp.Body.Close()
	return PortResult{Open: true, Code: resp.StatusCode}
}

// DefaultPort : vérification de port par défaut, délai de 3 s.
func DefaultPort(addr string) PortResult { return Port(addr, 3*time.Second) }
