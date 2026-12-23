package pagesrv

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var certIP = net.ParseIP("192.0.2.10")

func newCert(t *testing.T, dir string, ip net.IP, now time.Time) *Cert {
	t.Helper()
	c, err := NewCert(dir, ip, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCert_IsKeptPrivateAndOnlyGoodForItsAddress(t *testing.T) {
	dir := t.TempDir()
	c := newCert(t, dir, certIP, fixedNow)
	for _, f := range []string{certFile, certFilePQ} {
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s : %v %v", f, st, err)
		}
	}
	if l, _ := os.ReadDir(dir); len(l) != 2 {
		t.Errorf("fichier temporaire laissé : %v", l)
	}
	if a, b := c.pq.cur.Leaf.PublicKeyAlgorithm, c.classic.cur.Leaf.PublicKeyAlgorithm; a != x509.MLDSA || b != x509.ECDSA {
		t.Errorf("signatures : %v, %v", a, b)
	}
	for _, leaf := range []*x509.Certificate{c.pq.cur.Leaf, c.classic.cur.Leaf} {
		if leaf.IsCA || leaf.KeyUsage&x509.KeyUsageCertSign != 0 {
			t.Error("le certificat de la page peut en signer d'autres")
		}
		if len(leaf.DNSNames) != 0 || len(leaf.IPAddresses) != 1 || leaf.VerifyHostname("192.0.2.10") != nil || leaf.VerifyHostname("192.0.2.11") == nil {
			t.Errorf("valable pour autre chose que son adresse : %v %v", leaf.DNSNames, leaf.IPAddresses)
		}
		if leaf.NotAfter.Sub(leaf.NotBefore) > 825*24*time.Hour {
			t.Error("trop long pour les appareils Apple")
		}
	}
}

// Le navigateur n'a accepté qu'un certificat : il ne change que quand il le faut. Vrai des deux.
func TestCert_ChangesOnlyWhenItMust(t *testing.T) {
	dir := t.TempDir()
	day := func(n int) time.Time { return fixedNow.AddDate(0, 0, n) }
	at := func(ip string, n int) []string { return newCert(t, dir, net.ParseIP(ip), day(n)).Prints() }
	check := func(what string, a, b []string, same bool) {
		t.Helper()
		if len(a) != 2 || len(b) != 2 || (a[0] == b[0]) != same || (a[1] == b[1]) != same {
			t.Errorf("%s : %v puis %v", what, a, b)
		}
	}
	first := at("192.0.2.10", 0)
	check("redémarrage, encore bon", first, at("192.0.2.10", 780), true)
	second := at("192.0.2.10", 800)
	check("à 20 jours de l'échéance", first, second, false)
	check("adresse changée", second, at("192.0.2.11", 801), false)
	// l'un abîmé ou absent (page d'une version précédente) : l'autre ne change pas
	before := at("192.0.2.11", 801)
	if err := os.WriteFile(filepath.Join(dir, certFilePQ), []byte("abîmé"), 0o600); err != nil {
		t.Fatal(err)
	}
	if after := at("192.0.2.11", 801); after[0] == before[0] || after[1] != before[1] {
		t.Errorf("fichier abîmé : %v puis %v", before, after)
	}
	// une page qui tourne depuis des mois les refait aussi
	now := fixedNow
	c, _ := NewCert(t.TempDir(), certIP, func() time.Time { return now })
	a := c.Prints()
	now = day(800)
	check("page qui tourne depuis longtemps", a, c.Prints(), false)
}

func TestCert_StillServesWhenItCannotBeKept(t *testing.T) {
	c, err := NewCert(filepath.Join(t.TempDir(), "absent"), certIP, nil)
	if err == nil || c == nil || len(c.Prints()) != 2 {
		t.Errorf("attendu : une erreur et un certificat utilisable ; reçu %v %v", c, err)
	}
	if _, err := NewCert("", certIP, nil); err != nil {
		t.Errorf("en mémoire : %v", err)
	}
}

// Sur le réseau : du https vérifiable, rien d'autre ; ni http, ni TLS ancien. Sur la machine elle-même : http.
func TestServe_SpeaksOnlyHTTPSOnTheNetwork(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := newCert(t, t.TempDir(), net.ParseIP("127.0.0.1"), time.Now())
	host := ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "page") })
	go func() { done <- Serve(ctx, ln, local, c, h) }()
	defer func() { cancel(); <-done }()

	pool := x509.NewCertPool()
	pool.AddCert(c.classic.cur.Leaf)
	pool.AddCert(c.pq.cur.Leaf)
	try := func(url string, conf *tls.Config) string {
		cl := &http.Client{Transport: &http.Transport{TLSClientConfig: conf}, Timeout: 5 * time.Second}
		defer cl.CloseIdleConnections()
		r, err := cl.Get(url)
		if err != nil {
			return "refusé"
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	if got := try("https://"+host+"/", &tls.Config{RootCAs: pool}); got != "page" {
		t.Errorf("https avec le bon certificat : %q", got)
	}
	if got := try("https://"+host+"/", &tls.Config{}); got != "refusé" {
		t.Errorf("certificat inconnu accepté : %q", got)
	}
	if got := try("http://"+host+"/", nil); got == "page" {
		t.Error("la page est servie en clair sur le réseau")
	}
	if got := try("https://"+host+"/", &tls.Config{RootCAs: pool, MaxVersion: tls.VersionTLS12}); got != "refusé" {
		t.Errorf("TLS 1.2 accepté : %q", got)
	}
	if got := try("http://"+local.Addr().String()+"/", nil); got != "page" {
		t.Errorf("sur la machine elle-même : %q", got)
	}
}

// Chacun reçoit le meilleur certificat qu'il sait lire, et l'échange de clés est post-quantique dans les deux cas.
func TestServe_IsPostQuantumWithTheClientsThatKnowHow(t *testing.T) {
	c := newCert(t, "", net.ParseIP("127.0.0.1"), time.Now())
	pool := x509.NewCertPool()
	pool.AddCert(c.classic.cur.Leaf)
	pool.AddCert(c.pq.cur.Leaf)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	for _, x := range []net.Conn{a, b} { // un désaccord doit échouer, pas attendre
		_ = x.SetDeadline(time.Now().Add(5 * time.Second))
	}
	go func() { _ = tls.Server(b, c.TLS()).Handshake() }()
	cl := tls.Client(a, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"})
	if err := cl.Handshake(); err != nil {
		t.Fatal(err)
	}
	st := cl.ConnectionState()
	if st.CurveID != tls.X25519MLKEM768 || st.PeerCertificates[0].PublicKeyAlgorithm != x509.MLDSA {
		t.Errorf("échange %v, certificat %v", st.CurveID, st.PeerCertificates[0].PublicKeyAlgorithm)
	}
	for _, x := range []struct {
		schemes []tls.SignatureScheme
		want    *tls.Certificate
	}{{[]tls.SignatureScheme{tls.MLDSA65, tls.ECDSAWithP384AndSHA384}, c.pq.cur}, {[]tls.SignatureScheme{tls.ECDSAWithP384AndSHA384}, c.classic.cur},
		{[]tls.SignatureScheme{tls.MLDSA44, tls.ECDSAWithP384AndSHA384}, c.classic.cur}} {
		if got, err := c.get(&tls.ClientHelloInfo{SignatureSchemes: x.schemes}); err != nil || got != x.want {
			t.Errorf("%v : mauvais certificat (%v)", x.schemes, err)
		}
	}
	c.pq = keyed{key: func() (crypto.Signer, error) { return nil, errors.New("indisponible") }}
	if got, _ := c.get(&tls.ClientHelloInfo{SignatureSchemes: []tls.SignatureScheme{tls.MLDSA65, tls.ECDSAWithP384AndSHA384}}); got != c.classic.cur {
		t.Error("sans ML-DSA, la page doit rester joignable")
	}
}

func TestQuietLog_DropsOnlyAbandonedHandshakes(t *testing.T) {
	var b bytes.Buffer
	l := log.New(quietLog{log.New(&b, "", 0)}, "", 0)
	l.Print("http: TLS handshake error from 192.0.2.7:5: remote error: tls: unknown certificate")
	if b.Len() != 0 {
		t.Errorf("négociation abandonnée journalisée : %q", b.String())
	}
	l.Print("http: Accept error: too many open files")
	if b.String() != "http: Accept error: too many open files\n" {
		t.Errorf("erreur utile perdue : %q", b.String())
	}
}

// Un appareil sans échange post-quantique passe par P-384 ; une courbe de 256 bits seule ne passe pas.
func TestServe_RefusesSmallCurvesAlone(t *testing.T) {
	c := newCert(t, "", net.ParseIP("127.0.0.1"), time.Now())
	pool := x509.NewCertPool()
	pool.AddCert(c.pq.cur.Leaf)
	for _, x := range []struct {
		offer []tls.CurveID
		want  tls.CurveID // 0 : refusé
	}{{[]tls.CurveID{tls.X25519}, 0}, {[]tls.CurveID{tls.CurveP256}, 0}, {[]tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384}, tls.CurveP384},
		{[]tls.CurveID{tls.X25519MLKEM768, tls.CurveP384}, tls.X25519MLKEM768}} {
		a, b := net.Pipe()
		for _, p := range []net.Conn{a, b} {
			_ = p.SetDeadline(time.Now().Add(5 * time.Second))
		}
		go func() { _ = tls.Server(b, c.TLS()).Handshake() }()
		cl := tls.Client(a, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", CurvePreferences: x.offer})
		err := cl.Handshake()
		if got := cl.ConnectionState().CurveID; (err == nil) != (x.want != 0) || err == nil && got != x.want {
			t.Errorf("proposé %v : %v, %v ; attendu %v", x.offer, got, err, x.want)
		}
		a.Close()
		b.Close()
	}
}

// Le certificat P-256 des premières versions est refait en P-384 au démarrage suivant, une seule fois.
func TestCert_ReplacesASmallCurveCertificateOnce(t *testing.T) {
	dir := t.TempDir()
	old := &Cert{dir: dir, ip: certIP, now: func() time.Time { return fixedNow }}
	k := keyed{file: certFile, key: func() (crypto.Signer, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) }}
	if err := old.renew(&k); err != nil {
		t.Fatal(err)
	}
	a, b := newCert(t, dir, certIP, fixedNow), newCert(t, dir, certIP, fixedNow)
	if small(a.classic.cur) || !small(k.cur) {
		t.Error("certificat P-256 gardé")
	}
	if a.Prints()[1] != b.Prints()[1] {
		t.Error("certificat P-384 refait à chaque démarrage")
	}
}
