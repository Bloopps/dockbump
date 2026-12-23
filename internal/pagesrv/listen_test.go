package pagesrv

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const routeHeader = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"

func routeFile(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "route")
	if err := os.WriteFile(p, []byte(routeHeader+strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func addrs(list ...string) func(string) ([]net.Addr, error) {
	return func(string) ([]net.Addr, error) {
		var out []net.Addr
		for _, c := range list {
			ip, n, err := net.ParseCIDR(c)
			if err != nil {
				return nil, err
			}
			n.IP = ip
			out = append(out, n)
		}
		return out, nil
	}
}

func TestListenIP_TakesThePrivateAddressOfTheDefaultRouteInterface(t *testing.T) {
	route := routeFile(t,
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0",
		"eth1\t00000000\t0102A8C0\t0003\t0\t0\t200\t00000000\t0\t0\t0",
		"eth0\t00000000\t0102A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0")
	var asked string
	ip, err := ListenIP(route, func(n string) ([]net.Addr, error) { asked = n; return addrs("2001:db8::5/64", "10.20.30.40/24")(n) })
	if err != nil || ip.String() != "10.20.30.40" || asked != "eth0" {
		t.Fatalf("ip %v, interface %q, erreur %v", ip, asked, err)
	}
}

func TestListenIP_Refusals(t *testing.T) {
	good := "eth0\t00000000\t0102A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0"
	cases := map[string]struct {
		route string
		addrs func(string) ([]net.Addr, error)
		want  string
	}{
		"adresse publique seule": {routeFile(t, good), addrs("203.0.113.7/24"), "adresse publique"},
		"IPv6 seul":              {routeFile(t, good), addrs("2001:db8::5/64"), "pas d'adresse IPv4"},
		"aucune adresse":         {routeFile(t, good), addrs(), "pas d'adresse IPv4"},
		"aucune route":           {routeFile(t, "eth0\t0002A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0"), addrs("10.20.30.40/24"), "route par défaut"},
		"route descendue":        {routeFile(t, "eth0\t00000000\t0102A8C0\t0002\t0\t0\t100\t00000000\t0\t0\t0"), addrs("10.20.30.40/24"), "route par défaut"},
		"fichier absent":         {filepath.Join(t.TempDir(), "absent"), addrs("10.20.30.40/24"), "route par défaut"},
		"interface illisible":    {routeFile(t, good), func(string) ([]net.Addr, error) { return nil, errors.New("boom") }, "illisibles"},
	}
	for name, c := range cases {
		ip, err := ListenIP(c.route, c.addrs)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s : ip %v, erreur %v, attendu %q", name, ip, err, c.want)
		}
	}
}

func TestListenIP_PrefersPrivateOverPublic(t *testing.T) {
	route := routeFile(t, "eth0\t00000000\t0102A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0")
	for _, a := range []string{"10.1.2.3/8", "172.16.0.9/12", "192.168.1.9/24"} {
		ip, err := ListenIP(route, addrs("203.0.113.7/24", a))
		if err != nil || ip.String() != strings.Split(a, "/")[0] {
			t.Errorf("%s : %v %v", a, ip, err)
		}
	}
}

func TestCheckListenable(t *testing.T) {
	for _, ok := range []string{"10.0.0.1", "172.16.5.4", "172.31.255.255", "192.168.0.1", "127.0.0.1"} {
		if err := CheckListenable(net.ParseIP(ok)); err != nil {
			t.Errorf("%s refusée : %v", ok, err)
		}
	}
	for _, bad := range []string{"0.0.0.0", "::", "::1", "8.8.8.8", "172.32.0.1", "172.15.0.1", "100.64.0.1", "169.254.1.1", "203.0.113.5", "fe80::1", "fd00::1", "224.0.0.1"} {
		if err := CheckListenable(net.ParseIP(bad)); err == nil {
			t.Errorf("%s acceptée", bad)
		}
	}
	if err := CheckListenable(net.IPv4zero); err == nil || !strings.Contains(err.Error(), "toutes les interfaces") {
		t.Errorf("0.0.0.0 : %v", err)
	}
	if CheckListenable(nil) == nil {
		t.Error("adresse nil acceptée")
	}
}
