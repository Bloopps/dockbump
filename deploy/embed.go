// Package deploy embarque les unités systemd : `dockbump init` les installe lui-même.
package deploy

import _ "embed"

//go:embed dockbump.service
var Service string

//go:embed dockbump.timer
var Timer string

// PageService est l'unité de la page de suivi (facultative : `init` et `migrate` la proposent, rien ne l'active seul).
//
//go:embed dockbump-page.service
var PageService string

// UnitVersion est la version des unités fournies (ligne « # dockbump-unit-version: N » en tête de chaque fichier).
// À incrémenter quand une unité change d'une façon que `dockbump migrate` doit proposer d'appliquer.
const UnitVersion = 4
