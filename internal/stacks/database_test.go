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
		if !isDatabase(image) {
			t.Errorf("%s : base non reconnue", image)
		}
		why := databaseExclusion(image, []Container{{Image: image}})
		if (why == "") != followed || (why != "" && !strings.HasPrefix(why, "base de données sans version précise : ")) {
			t.Errorf("%s : %q, suivie attendue : %v", image, why, followed)
		}
	}
	for _, image := range []string{"traefik:v3.6", "ghcr.io/o/postgres-backup:1", "x/redisinsight:1", "dpage/pgadmin4:9"} {
		if isDatabase(image) {
			t.Errorf("%s n'est pas une base", image)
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
		if db := find(t, st, "db"); (db.Excluded == "") != followed || (!followed && !strings.Contains(db.Excluded, "le compose a changé")) {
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
