package pagesrv

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// certFile, certFilePQ contiennent chacun un certificat et sa clé : un seul fichier, remplacé d'un coup.
	certFile   = "certificat.pem"
	certFilePQ = "certificat-pq.pem"
	// certDays : les appareils Apple refusent au-delà de 825 jours.
	certDays = 820
	// certMargin : le certificat est refait quand il lui reste moins que cela.
	certMargin = 30 * 24 * time.Hour
)

// Cert est le certificat de la page. Aucune autorité publique n'en signe pour une adresse privée : la page fabrique le sien,
// valable pour cette seule adresse. Il n'est pas une autorité (CA) : sa clé, même volée, ne sert à imiter aucun autre site.
//
// Il existe en deux signatures : ML-DSA-65, qui résiste à un ordinateur quantique, pour les navigateurs qui l'annoncent, et
// ECDSA P-384 pour les autres.
type Cert struct {
	dir string // dossier où il est gardé ("" : en mémoire seulement)
	ip  net.IP
	now func() time.Time

	mu          sync.Mutex
	classic, pq keyed
}

// keyed : un certificat d'une signature donnée, et de quoi le refaire.
type keyed struct {
	file string
	key  func() (crypto.Signer, error)
	cur  *tls.Certificate
}

// NewCert lit les certificats gardés dans dir, ou les fabrique. Une erreur d'écriture est rendue avec un certificat
// utilisable : la page marche, mais le navigateur redemandera de l'accepter après un redémarrage.
func NewCert(dir string, ip net.IP, now func() time.Time) (*Cert, error) {
	if now == nil {
		now = time.Now
	}
	c := &Cert{dir: dir, ip: ip, now: now,
		classic: keyed{file: certFile, key: func() (crypto.Signer, error) { return ecdsa.GenerateKey(elliptic.P384(), rand.Reader) }},
		pq:      keyed{file: certFilePQ, key: func() (crypto.Signer, error) { return mldsa.GenerateKey(mldsa.MLDSA65()) }}}
	err := errors.Join(c.load(&c.classic), c.load(&c.pq))
	if c.classic.cur == nil {
		return nil, err
	}
	return c, err
}

func (c *Cert) load(k *keyed) error {
	if c.dir != "" {
		if raw, err := os.ReadFile(filepath.Join(c.dir, k.file)); err == nil {
			if t, err := tls.X509KeyPair(raw, raw); err == nil && c.good(&t) && !small(&t) {
				k.cur = &t
				return nil
			}
		}
	}
	return c.renew(k)
}

// good dit si le certificat vaut pour cette adresse, maintenant et pour un moment encore.
func (c *Cert) good(k *tls.Certificate) bool {
	n := c.now()
	return k != nil && k.Leaf != nil && !k.Leaf.IsCA && k.Leaf.VerifyHostname(c.ip.String()) == nil && !n.Before(k.Leaf.NotBefore) && n.Add(certMargin).Before(k.Leaf.NotAfter)
}

// small : clé d'une courbe de 256 bits, d'une version précédente de la page ; le certificat est refait.
func small(k *tls.Certificate) bool {
	e, ok := k.Leaf.PublicKey.(*ecdsa.PublicKey)
	return ok && e.Curve.Params().BitSize < 384
}

func (c *Cert) renew(k *keyed) error {
	key, err := k.key()
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	n := c.now()
	t := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "dockbump " + c.ip.String()},
		NotBefore: n.Add(-time.Hour), NotAfter: n.Add(certDays * 24 * time.Hour), IPAddresses: []net.IP{c.ip},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	_ = pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: pk})
	pair, err := tls.X509KeyPair(b.Bytes(), b.Bytes())
	if err != nil {
		return err
	}
	k.cur = &pair
	if c.dir == "" {
		return nil
	}
	return writePrivate(filepath.Join(c.dir, k.file), b.Bytes())
}

// writePrivate remplace le fichier d'un coup, lisible par son seul propriétaire (os.CreateTemp crée en 0600).
func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".certificat-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// get rend le certificat que ce navigateur sait lire, le post-quantique d'abord. Il est refait à l'approche de son échéance même
// si la page tourne depuis des mois.
func (c *Cert) get(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slices.Contains(hi.SignatureSchemes, tls.MLDSA65) {
		if k := c.fresh(&c.pq); k != nil {
			return k, nil
		}
	}
	return c.fresh(&c.classic), nil
}

func (c *Cert) fresh(k *keyed) *tls.Certificate {
	if !c.good(k.cur) {
		_ = c.renew(k) // au pire, l'ancien continue
	}
	return k.cur
}

// Prints sont les empreintes SHA-256 des certificats, comme le navigateur les affiche : le post-quantique, puis l'autre. Elles
// permettent de vérifier, à la première visite, que l'avertissement porte bien sur cette page.
func (c *Cert) Prints() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, k := range []*tls.Certificate{c.fresh(&c.pq), c.fresh(&c.classic)} {
		if k != nil {
			sum := sha256.Sum256(k.Certificate[0])
			out = append(out, strings.ReplaceAll(strings.ToUpper(fmt.Sprintf("% x", sum[:])), " ", ":"))
		}
	}
	return out
}

// exchanges : l'échange de clés est post-quantique (hybride) avec tout navigateur récent. Pour les autres, P-384 ou P-521 : les
// courbes de 256 bits seules (X25519, P-256) sont refusées, comme le recommandent la NSA et Mozilla depuis décembre 2026. Tous les
// navigateurs savent faire P-384.
var exchanges = []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024, tls.CurveP384, tls.CurveP521}

// TLS : les navigateurs actuels parlent tous TLS 1.3.
func (c *Cert) TLS() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: exchanges, GetCertificate: c.get, NextProtos: []string{"http/1.1"}}
}

// quietLog tait les négociations TLS abandonnées : chaque navigateur qui n'a pas encore accepté le certificat en produit, et un
// appareil du réseau pourrait en remplir le journal.
type quietLog struct{ to *log.Logger }

func (q quietLog) Write(p []byte) (int, error) {
	if !bytes.Contains(p, []byte("TLS handshake error")) {
		q.to.Print(string(p))
	}
	return len(p), nil
}
