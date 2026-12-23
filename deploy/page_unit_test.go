package deploy

import (
	"regexp"
	"strings"
	"testing"
)

func has(t *testing.T, unit, line string) {
	t.Helper()
	for _, l := range strings.Split(unit, "\n") {
		if strings.TrimSpace(l) == line {
			return
		}
	}
	t.Errorf("l'unité de la page n'a pas la ligne %q", line)
}

// L'unité de la page : aucun droit, aucun secret, réseau local seulement (section 8 de la spécification).
func TestPageUnitIsLockedDown(t *testing.T) {
	u := PageService
	if !strings.HasPrefix(u, "# dockbump-unit-version: 4\n") || UnitVersion != 4 {
		t.Errorf("marqueur de version : %q (UnitVersion %d)", strings.SplitN(u, "\n", 2)[0], UnitVersion)
	}
	for _, l := range []string{
		"DynamicUser=yes", "NoNewPrivileges=yes", "CapabilityBoundingSet=", "PrivateDevices=yes", "ProtectSystem=strict", "ProtectHome=yes",
		"RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK", "IPAddressDeny=any", "IPAddressAllow=localhost 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16",
		"ExecStart=/usr/local/sbin/dockbump page",
		// le dossier d'état (0700) reste invisible : /var/lib est vidé, seul page/ revient, en lecture seule
		"TemporaryFileSystem=/var/lib:ro", "BindReadOnlyPaths=/var/lib/dockbump/page",
		// son certificat, dans un dossier à elle
		"CacheDirectory=dockbump-page", "CacheDirectoryMode=0700",
		// plafonds : une surcharge de la page ne ralentit pas le serveur
		"MemoryMax=64M", "MemorySwapMax=0", "TasksMax=64", "LimitNOFILE=256",
		// sans [Install], « systemctl enable » refuse l'unité (elle reste « static ») : la commande donnée partout échouerait
		"[Install]", "WantedBy=multi-user.target",
	} {
		has(t, u, l)
	}
	var code []string // les commentaires peuvent nommer ce qu'on interdit
	for _, l := range strings.Split(u, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			code = append(code, l)
		}
	}
	body := strings.Join(code, "\n")
	for _, bad := range []string{"User=root", "ReadWritePaths", "BindPaths=", "/etc/dockbump", "docker.sock", "StateDirectory", "ConfigurationDirectory",
		"DOCKER_CONFIG", "webhook", "AmbientCapabilities=CAP", "IPAddressAllow=any", "PrivateNetwork=no", "SupplementaryGroups"} {
		if strings.Contains(body, bad) {
			t.Errorf("l'unité de la page contient %q", bad)
		}
	}
	if regexp.MustCompile(`(^|[^0-9.])0\.0\.0\.0`).MatchString(body) {
		t.Error("l'unité de la page nomme 0.0.0.0")
	}
	// un seul dossier visible en dehors de /var/lib : jamais le dossier d'état entier
	if got := regexp.MustCompile(`(?m)^BindReadOnlyPaths=(.*)$`).FindAllStringSubmatch(u, -1); len(got) != 1 {
		t.Errorf("BindReadOnlyPaths : %v", got)
	}
}

func TestUnitsCarryTheSameVersionMarker(t *testing.T) {
	for name, u := range map[string]string{"service": Service, "minuteur": Timer, "page": PageService} {
		if !strings.HasPrefix(u, "# dockbump-unit-version: 4\n") {
			t.Errorf("%s : marqueur absent ou d'une autre version", name)
		}
	}
}
