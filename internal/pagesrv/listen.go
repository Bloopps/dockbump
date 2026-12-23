// Package pagesrv sert la page web de suivi des mises à jour : la page (embarquée dans le binaire), l'instantané écrit
// par check et run, et l'état du minuteur systemd. Lecture seule : le serveur n'a accès ni à Docker, ni à la
// configuration, ni aux secrets, seulement au dossier de l'instantané.
package pagesrv

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// DefaultPort est le port de la page.
const DefaultPort = 8095

// defaultRouteIface lit la table de routage (/proc/net/route) et donne l'interface de la route par défaut : destination
// et masque nuls, route montée, métrique la plus basse.
func defaultRouteIface(routeFile string) (string, error) {
	f, err := os.Open(routeFile)
	if err != nil {
		return "", err
	}
	defer f.Close()
	best, bestMetric := "", -1
	sc := bufio.NewScanner(f)
	sc.Scan() // en-tête
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 8 || fields[1] != "00000000" || fields[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(fields[3], 16, 32)
		if err != nil || flags&1 == 0 { // RTF_UP
			continue
		}
		metric, err := strconv.Atoi(fields[6])
		if err != nil {
			continue
		}
		if bestMetric < 0 || metric < bestMetric {
			best, bestMetric = fields[0], metric
		}
	}
	if best == "" {
		return "", errors.New("aucune route par défaut")
	}
	return best, nil
}

// privateV4 : l'adresse est une adresse IPv4 privée (RFC 1918) ou de bouclage. Jamais l'adresse nulle, jamais une
// adresse publique, jamais IPv6.
func privateV4(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && !v4.IsUnspecified() && (v4.IsPrivate() || v4.IsLoopback())
}

// CheckListenable refuse d'écouter sur une adresse publique ou sur l'adresse nulle (0.0.0.0).
func CheckListenable(ip net.IP) error {
	switch {
	case ip == nil:
		return errors.New("adresse d'écoute illisible")
	case ip.IsUnspecified():
		return fmt.Errorf("refus d'écouter sur %s (toutes les interfaces)", ip)
	case !privateV4(ip):
		return fmt.Errorf("refus d'écouter sur %s : l'adresse n'est pas une adresse IPv4 privée", ip)
	}
	return nil
}

// ListenIP détecte l'adresse d'écoute : l'adresse IPv4 privée de l'interface de la route par défaut. addrsOf donne les
// adresses d'une interface (net.InterfaceByName en production).
func ListenIP(routeFile string, addrsOf func(name string) ([]net.Addr, error)) (net.IP, error) {
	iface, err := defaultRouteIface(routeFile)
	if err != nil {
		return nil, fmt.Errorf("interface de la route par défaut introuvable : %w", err)
	}
	addrs, err := addrsOf(iface)
	if err != nil {
		return nil, fmt.Errorf("adresses de %s illisibles : %w", iface, err)
	}
	var public net.IP
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.To4() == nil {
			continue
		}
		if privateV4(n.IP) {
			return n.IP.To4(), nil
		}
		public = n.IP
	}
	if public != nil {
		return nil, fmt.Errorf("refus d'écouter : %s n'a que l'adresse publique %s", iface, public)
	}
	return nil, fmt.Errorf("%s n'a pas d'adresse IPv4", iface)
}

func ifaceAddrs(name string) ([]net.Addr, error) {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	return i.Addrs()
}

// HostIP : l'adresse où la page écoutera sur cette machine (erreur : elle refusera de démarrer).
func HostIP() (net.IP, error) { return ListenIP("/proc/net/route", ifaceAddrs) }
