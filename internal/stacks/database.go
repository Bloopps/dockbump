package stacks

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// Bases de données. Les fichiers d'une base ne se relisent que dans la même série de versions : passer à la suivante demande une
// migration, à faire à la main. L'outil n'installe jamais autre chose que l'étiquette écrite dans le compose : une base est donc suivie
// quand cette étiquette fixe sa série (postgres:17, mysql:8.4) et que le conteneur en marche a été créé avec elle.
//
// Reconnaissance, dans l'ordre : le nom de l'image ; à défaut, les ports qu'elle déclare. Un moteur garde le port de son protocole
// quel que soit le nom de l'image qui l'emballe (5432 pour tout ce qui parle PostgreSQL), et les applications ne le déclarent pas.

// series : ce qui fixe la série dans l'étiquette d'une base.
type series int

const (
	seriesMinor    series = iota + 1 // N.M : le deuxième nombre peut changer le format (mysql 8.0 et 8.4) ; le choix prudent, par défaut
	seriesMajor                      // N : les versions d'une même majeure se relisent (redis 8)
	seriesPostgres                   // N depuis la version 10, N.M avant ; ou « pg17 » dans l'étiquette d'une extension
	seriesYear                       // l'année (SQL Server : 2022-latest)
)

// engine : un moteur, les noms d'image qui le désignent (dernier segment) et les ports qui ne vont ensemble que chez lui (tous exigés).
type engine struct {
	series series
	names  string
	ports  []string
}

var engines = []engine{
	{seriesPostgres, "postgres postgresql postgis pgvector pgvecto-rs timescaledb timescaledb-ha pgautoupgrade alloydbomni", []string{"5432"}},
	{seriesMinor, "mysql mysql-server mariadb mariadb-galera percona percona-server percona-xtradb-cluster", []string{"3306"}},
	{seriesMinor, "mongo mongodb mongodb-community-server mongodb-enterprise-server mongodb-atlas-local percona-server-mongodb ferretdb", []string{"27017"}},
	{seriesMajor, "redis valkey keydb dragonfly redis-stack redis-stack-server valkey-bundle", []string{"6379"}},
	{seriesMajor, "memcached", []string{"11211"}},
	{seriesMajor, "influxdb", []string{"8086"}},
	{seriesMajor, "elasticsearch opensearch", []string{"9200", "9300"}},
	{seriesMajor, "neo4j memgraph", []string{"7687"}},
	{seriesMajor, "couchdb", []string{"5984"}},
	{seriesMajor, "couchbase", []string{"8091", "11210"}},
	{seriesMajor, "solr", []string{"8983"}},
	{seriesMajor, "victoria-metrics vmstorage", []string{"8428"}},
	{seriesMajor, "firebird", []string{"3050"}},
	{seriesMajor, "oracle-free oracle-xe", []string{"1521"}},
	{seriesYear, "mssql mssql-server azure-sql-edge", []string{"1433"}},
	{seriesMinor, "cassandra scylla dse-server", []string{"9042"}},
	{seriesMinor, "clickhouse clickhouse-server", []string{"8123", "9000"}},
	{seriesMinor, "crate", []string{"4200", "4300"}},
	{seriesMinor, "cockroach", []string{"26257"}},
	{seriesMinor, "rethinkdb", []string{"28015"}},
	{seriesMinor, "arangodb", []string{"8529"}},
	{seriesMinor, "orientdb", []string{"2424"}},
	{seriesMinor, "ravendb", []string{"38888"}},
	{seriesMinor, "questdb", []string{"8812"}},
	{seriesMinor, "manticore", []string{"9306", "9312"}},
	{seriesMinor, "meilisearch", []string{"7700"}},
	{seriesMinor, "typesense", []string{"8108"}},
	{seriesMinor, "qdrant", []string{"6333"}},
	{seriesMinor, "zookeeper", []string{"2181", "2888"}},
	{seriesMinor, "etcd", []string{"2379", "2380"}},
	// celles-ci ne déclarent pas de port, ou un port trop courant : par leur nom seulement
	{seriesMinor, "weaviate milvus surrealdb dgraph chroma yugabyte tidb tikv libsql-server immudb eventstore foundationdb db2", nil},
}

var (
	seriesTagRE   = regexp.MustCompile(`^v?([0-9]{1,2})(?:\.([0-9]{1,3}))?(?:\.[0-9]{1,5})*(?:[-_+].+)?$`)
	extensionRE   = regexp.MustCompile(`(?:^|-)pg([0-9]{2})(?:[.-]|$)`)
	yearRE        = regexp.MustCompile(`^20[0-9]{2}(?:-|$)`)
	unstableTagRE = regexp.MustCompile(`(?i)(?:^|[-_.])(?:master|main|dev|edge|nightly|alpha|beta|rc)[0-9]*(?:[-_.]|$)`)
	// companionRE : un outil autour d'une base (sauvegarde, répartiteur…) déclare parfois son port, sans garder ses données.
	companionRE = regexp.MustCompile(`backup|bouncer|pool|proxy|export|admin|operator|client|migrat|tools`)
)

// databaseSeries : la série du moteur si l'image est une base de données, 0 sinon. ports : ceux que l'image déclare (nil : inconnus).
func databaseSeries(image string, ports map[string]bool) series {
	name := shortImage(image)
	for _, e := range engines {
		for _, n := range strings.Fields(e.names) {
			if n == name {
				return e.series
			}
		}
	}
	if companionRE.MatchString(name) {
		return 0
	}
	for _, e := range engines {
		all := len(e.ports) > 0
		for _, p := range e.ports {
			all = all && ports[p]
		}
		if all {
			return e.series
		}
	}
	return 0
}

// declaredPorts lit le champ ExposedPorts d'une image ({"5432/tcp":{}}) : ses ports TCP.
func declaredPorts(raw string) map[string]bool {
	var exposed map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &exposed) != nil {
		return nil
	}
	out := map[string]bool{}
	for p := range exposed {
		if port, proto, _ := strings.Cut(p, "/"); proto != "udp" {
			out[port] = true
		}
	}
	return out
}

// fixedSeries : l'étiquette ne peut pas faire changer la série de cette base. Dans le doute, faux.
func fixedSeries(tag string, kind series) bool {
	if unstableTagRE.MatchString(tag) {
		return false
	}
	if kind == seriesYear && yearRE.MatchString(tag) || kind == seriesPostgres && extensionRE.MatchString(tag) {
		return true
	}
	m := seriesTagRE.FindStringSubmatch(tag)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	switch kind {
	case seriesMajor:
		return true
	case seriesPostgres: // plus petit : le numéro d'une extension, pas celui de PostgreSQL
		return major >= 10 || (major >= 8 && m[2] != "")
	case seriesMinor:
		return m[2] != ""
	}
	return false
}

// databaseExclusion : pourquoi cette base n'est pas suivie ("" : elle l'est). created : l'image avec laquelle chaque conteneur en marche
// a été créé ; si le compose a changé depuis, l'outil appliquerait ce changement, peut-être une autre série.
func databaseExclusion(image string, kind series, created []Container) string {
	if _, tag, _ := textutil.SplitRef(image); !fixedSeries(tag, kind) {
		example := map[series]string{seriesMajor: "8", seriesMinor: "8.4", seriesPostgres: "17", seriesYear: "2022-latest"}[kind]
		return fmt.Sprintf("base de données sans version précise : l'étiquette « %s » peut installer une version incompatible avec ses données. "+
			"Pour la suivre, indiquez sa version dans le fichier compose, par exemple « %s »", textutil.CleanText(tag, 64), example)
	}
	for _, c := range created {
		if c.Image != image {
			return fmt.Sprintf("base de données dont le fichier compose a changé : le conteneur utilise « %s », le fichier demande « %s ». Changement à faire à la main, après une sauvegarde",
				textutil.CleanText(c.Image, 128), textutil.CleanText(image, 128))
		}
	}
	return ""
}

// asDatabase marque le service si c'est une base, et l'écarte s'il le faut.
func (s *Service) asDatabase(ports map[string]bool) {
	kind := databaseSeries(s.Image, ports)
	if kind == 0 || s.Database {
		return
	}
	s.Database = true
	if s.Excluded == "" {
		s.Excluded = databaseExclusion(s.Image, kind, s.Containers)
	}
}
