package stacks

import (
	"strings"
	"testing"
)

// Une base n'est suivie que si l'étiquette du compose fixe sa série : sinon une version qui ne relit pas ses fichiers pourrait arriver.
func TestDatabaseNeedsATagThatFixesItsSeries(t *testing.T) {
	for image, followed := range map[string]bool{
		"postgres:17": true, "postgres:17-alpine": true, "postgres:18.6-alpine": true, "postgres:17.5-bookworm": true, "postgres:9.6": true, "postgres:v17": true,
		"ghcr.io/immich-app/postgres:18-vectorchord0.5.3": true, "bitnami/postgresql:17.5.0-debian-12-r3": true, "postgis/postgis:17-3.5-alpine": true,
		"postgres": false, "postgres:latest": false, "postgres:alpine": false, "postgres:bookworm": false, "postgres:9": false, "postgres:19beta1": false, "postgres:18-rc1": false,
		"postgis/postgis:17-master": false, "postgis/postgis:latest": false, "localhost:5000/postgres": false, "postgres:20250101": false,
		"pgvector/pgvector:pg17": true, "pgvector/pgvector:0.8.0-pg17": true, "pgvector/pgvector:0.8.0": false, "timescale/timescaledb:latest-pg17": true, "timescale/timescaledb:latest": false,
		"mysql:8.4": true, "mysql:8.0.43-debian": true, "mysql:8": false, "mysql:lts": false, "mariadb:11.4": true, "mariadb:11": false, "mariadb:lts-noble": false, "mongo:8.0-noble": true, "mongo:8": false, "bitnami/mongodb:latest": false,
		"redis:8": true, "redis:7.4-alpine": true, "redis:alpine": false, "valkey/valkey:8": true, "valkey/valkey:unstable": false, "memcached:1.6": true, "eqalpha/keydb:latest": false,
	} {
		kind := databaseSeries(image, nil)
		if kind == 0 {
			t.Errorf("%s : base non reconnue", image)
		}
		why := databaseExclusion(image, kind, []Container{{Image: image}})
		if (why == "") != followed || (why != "" && !strings.HasPrefix(why, "base de données sans version précise : ")) {
			t.Errorf("%s : %q, suivie attendue : %v", image, why, followed)
		}
	}
}

func ports(list ...string) map[string]bool {
	out := map[string]bool{}
	for _, p := range list {
		out[p] = true
	}
	return out
}

// Ports relevés sur les images publiées (décembre 2026) : une base se reconnaît à son port même sous un nom inconnu, une application n'est
// jamais prise pour une base.
func TestDatabasesAreRecognisedByTheirPorts(t *testing.T) {
	for _, c := range []struct {
		image string
		ports map[string]bool
		want  series
	}{
		{"acme/notre-base:1.0", ports("5432"), seriesPostgres}, {"supabase/postgres:15.8.1.040", ports("5432"), seriesPostgres},
		{"acme/sql:3", ports("3306", "33060"), seriesMinor}, {"acme/docs:1", ports("27017"), seriesMinor}, {"acme/cache:1", ports("6379"), seriesMajor},
		{"mcr.microsoft.com/mssql/server:2022-latest", ports("1433"), seriesYear}, {"crate:5.9", ports("4200", "4300", "5432"), seriesMinor},
		{"acme/search:2", ports("9200", "9300", "9600"), seriesMajor}, {"acme/columns:25", ports("8123", "9000", "9009"), seriesMinor},
		{"getmeili/meilisearch:v1.12", ports("7700"), seriesMinor}, {"influxdb:2", nil, seriesMajor}, {"milvusdb/milvus:v2.5.4", nil, seriesMinor},
		// un outil autour d'une base
		{"prodrigestivill/postgres-backup-local:latest", ports("5432"), 0}, {"edoburu/pgbouncer:latest", ports("5432"), 0},
		{"dpage/pgadmin4:latest", ports("80", "443"), 0}, {"redis/redisinsight:latest", ports("5540"), 0}, {"prometheuscommunity/postgres-exporter:latest", ports("9187"), 0},
		// des applications, dont certaines partagent un port avec une base
		{"portainer/portainer-ce:latest", ports("8000", "9000", "9443"), 0}, {"sonarqube:community", ports("9000"), 0}, {"graylog/graylog:6.1", ports("9000"), 0},
		{"gitlab/gitlab-ce:latest", ports("22", "80", "443"), 0}, {"zabbix/zabbix-appliance:latest", ports("80", "443", "10051"), 0}, {"grafana/grafana:latest", ports("3000"), 0},
		{"jellyfin/jellyfin:latest", ports("8096"), 0}, {"traefik:v3.6", ports("80"), 0}, {"homeassistant/home-assistant:latest", ports("8123"), 0}, {"acme/app:1", nil, 0},
	} {
		if got := databaseSeries(c.image, c.ports); got != c.want {
			t.Errorf("%s : %d, attendu %d", c.image, got, c.want)
		}
	}
	// une année ne fixe la série que d'un moteur qui se numérote ainsi
	if fixedSeries("2022-latest", seriesMinor) || fixedSeries("2022-latest", seriesMajor) || fixedSeries("2022-latest", seriesPostgres) {
		t.Error("2022-latest accepté pour un moteur sans année")
	}
	for tag, kind := range map[string]series{"2022-latest": seriesYear, "2025-CU1-ubuntu-24.04": seriesYear, "15.8.1.040": seriesPostgres} {
		if !fixedSeries(tag, kind) {
			t.Errorf("%s fixe sa série", tag)
		}
	}
	for tag, kind := range map[string]series{"latest": seriesYear, "1.0": seriesPostgres, "2": seriesMinor} {
		if fixedSeries(tag, kind) {
			t.Errorf("%s ne fixe pas sa série", tag)
		}
	}
	if got := declaredPorts(`{"5432/tcp":{},"53/udp":{},"80":{}}`); len(got) != 2 || !got["5432"] || !got["80"] {
		t.Errorf("ports : %v", got)
	}
	if declaredPorts("null") == nil && databaseSeries("acme/app:1", declaredPorts("illisible")) != 0 {
		t.Error("sans port : pas une base")
	}
}

// De bout en bout : l'image du conteneur trahit une base sous un nom inconnu, même quand cette image n'existe plus sur le serveur.
func TestDetectReadsThePortsOfTheImage(t *testing.T) {
	const pg = `{"5432/tcp":{}}`
	for name, f := range map[string]*fakeDocker{
		"image du conteneur": {ports: map[string]string{"sha256:imgdata": pg}},
		"image du compose":   {ports: map[string]string{"acme/notre-base:latest": pg}, refs: map[string]string{"acme/notre-base:latest": "1"}, gone: map[string]bool{"sha256:imgdata": true}},
	} {
		f.cons = []rawContainer{con("app", "data", "/srv/app", "acme/notre-base:latest"), con("app", "web", "/srv/app", "acme/web:latest")}
		f.compose = map[string]string{"/srv/app": composeJSON("app", map[string][3]string{"data": {"acme/notre-base:latest", "", ""}, "web": {"acme/web:latest", "", ""}})}
		st := detect(t, f, nil)[0]
		if d := find(t, st, "data"); !d.Database || !strings.Contains(d.Excluded, "sans version précise") {
			t.Errorf("%s : %+v", name, d)
		}
		if w := find(t, st, "web"); w.Database || w.Excluded != "" {
			t.Errorf("%s : application prise pour une base : %+v", name, w)
		}
	}
}

// Le compose demande une autre image que celle du conteneur : l'outil appliquerait ce changement, il s'abstient.
func TestDatabaseWithAChangedComposeIsLeftAlone(t *testing.T) {
	for created, followed := range map[string]bool{"postgres:18": true, "postgres:17": false, "postgres:18-alpine": false, "sha256:0123": false} {
		f := &fakeDocker{
			cons:    []rawContainer{con("app", "db", "/srv/app", created), con("app", "web", "/srv/app", "x/web:1")},
			compose: map[string]string{"/srv/app": composeJSON("app", map[string][3]string{"db": {"postgres:18", "", ""}, "web": {"x/web:2", "", ""}})},
		}
		st := detect(t, f, nil)[0]
		if db := find(t, st, "db"); (db.Excluded == "") != followed || (!followed && !strings.Contains(db.Excluded, "le fichier compose a changé")) {
			t.Errorf("conteneur en %s : %q", created, db.Excluded)
		}
		if web := find(t, st, "web"); web.Excluded != "" {
			t.Errorf("une application n'est pas concernée : %q", web.Excluded)
		}
	}
	f := &fakeDocker{ // aucun conteneur, étiquette vague ; empreinte écrite : c'est elle qui est dite
		cons: []rawContainer{con("app", "web", "/srv/app", "x/web:1"), con("app", "cache", "/srv/app", "redis:8@sha256:aa")},
		compose: map[string]string{"/srv/app": composeJSON("app", map[string][3]string{"db": {"postgres", "", ""}, "web": {"x/web:1", "", ""},
			"cache": {"redis:8@sha256:aa", "", ""}})},
	}
	st := detect(t, f, nil)[0]
	if db := find(t, st, "db"); !strings.Contains(db.Excluded, "sans version précise") {
		t.Errorf("db : %+v", db)
	}
	if c := find(t, st, "cache"); !strings.Contains(c.Excluded, "épinglée") {
		t.Errorf("cache : %+v", c)
	}
}
