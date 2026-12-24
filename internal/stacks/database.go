package stacks

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/Bloopps/dockbump/internal/textutil"
)

// Bases de données. Les fichiers d'une base ne se relisent que dans la même série de versions : passer à la suivante demande une
// migration, à faire à la main. L'outil n'installe jamais autre chose que l'étiquette écrite dans le compose : une base est donc suivie
// quand cette étiquette fixe sa série (postgres:17, mysql:8.4) et que le conteneur en marche a été créé avec elle.

// series : ce qui fixe la série dans l'étiquette d'une base.
type series int

const (
	seriesMajor    series = iota + 1 // N : les versions de la même majeure se relisent (redis 8)
	seriesMinor                      // N.M : le deuxième nombre est aussi une série (mysql 8.0 et 8.4, mariadb 11.4 et 11.8)
	seriesPostgres                   // N depuis la version 10, N.M avant
	seriesExtended                   // une extension de PostgreSQL : la série est dans « pg17 »
)

var databases = map[string]series{
	"postgres": seriesPostgres, "postgresql": seriesPostgres, "postgis": seriesPostgres,
	"pgvector": seriesExtended, "timescaledb": seriesExtended, "timescaledb-ha": seriesExtended,
	"mysql": seriesMinor, "mariadb": seriesMinor, "mongo": seriesMinor, "mongodb": seriesMinor,
	"redis": seriesMajor, "valkey": seriesMajor, "keydb": seriesMajor, "memcached": seriesMajor,
}

var (
	seriesTagRE   = regexp.MustCompile(`^v?([0-9]{1,2})(?:\.([0-9]{1,3}))?(?:\.[0-9]{1,4})*(?:[-_+](.+))?$`)
	extendedTagRE = regexp.MustCompile(`(?:^|-)pg([0-9]{2})(?:[.-]|$)`)
	unstableTagRE = regexp.MustCompile(`(?i)(?:^|[-_.])(?:master|main|dev|edge|nightly|alpha|beta|rc)[0-9]*(?:[-_.]|$)`)
)

// isDatabase : l'image est celle d'une base de données (nom de l'image, dernier segment).
func isDatabase(image string) bool { return databases[shortImage(image)] != 0 }

// fixedSeries : l'étiquette de cette base ne peut pas faire changer sa série. Dans le doute, faux.
func fixedSeries(image string) bool {
	_, tag, _ := textutil.SplitRef(image)
	kind := databases[shortImage(image)]
	if unstableTagRE.MatchString(tag) {
		return false
	}
	if kind == seriesExtended {
		return extendedTagRE.MatchString(tag)
	}
	m := seriesTagRE.FindStringSubmatch(tag)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	return kind == seriesMajor || m[2] != "" || (kind == seriesPostgres && major >= 10)
}

// databaseExclusion : pourquoi cette base n'est pas suivie ("" : elle l'est). created : l'image avec laquelle chaque conteneur en marche
// a été créé ; si le compose a changé depuis, l'outil appliquerait ce changement, peut-être une autre série.
func databaseExclusion(image string, created []Container) string {
	if !fixedSeries(image) {
		_, tag, _ := textutil.SplitRef(image)
		example := map[series]string{seriesMajor: "8", seriesMinor: "8.4", seriesPostgres: "17", seriesExtended: "pg17"}[databases[shortImage(image)]]
		return fmt.Sprintf("base de données sans version précise : avec l'étiquette « %s », une version qui ne relit pas ses données pourrait s'installer. "+
			"Pour la suivre, écrire sa version en cours dans le compose (de la forme « %s »)", textutil.CleanText(tag, 64), example)
	}
	for _, c := range created {
		if c.Image != image {
			return fmt.Sprintf("base de données dont le compose a changé : le conteneur vient de « %s », le compose demande « %s ». À appliquer à la main, après une sauvegarde",
				textutil.CleanText(c.Image, 128), textutil.CleanText(image, 128))
		}
	}
	return ""
}
