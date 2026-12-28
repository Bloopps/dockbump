package updater

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/state"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// RegistryInfo : ce que le cœur lit sur les registres (registry.Client). VersionOf retrouve la version d'une image
// d'après son empreinte (étiquette versionnée de même empreinte) ; Description renvoie la description Docker Hub.
type RegistryInfo interface {
	VersionOf(image, digest string) (registry.Match, error)
	Description(image string) (string, error)
	// Available : false si le registre ne connaît pas l'image (404) ou la refuse sans identifiants (401, 403).
	Available(image string) (bool, error)
	// TagDigest : empreinte de l'image que désigne une étiquette ("" sans erreur : elle n'existe pas).
	TagDigest(image string) (string, error)
}

// errNoFinder : aucun registre branché (tests du cœur qui ne s'en servent pas) ; rien n'est journalisé ni mémorisé.
var errNoFinder = errors.New("aucun registre")

type noFinder struct{}

func (noFinder) VersionOf(string, string) (registry.Match, error) {
	return registry.Match{}, errNoFinder
}

func (noFinder) Description(string) (string, error) { return "", nil }

func (noFinder) Available(string) (bool, error) { return false, errNoFinder }

func (noFinder) TagDigest(string) (string, error) { return "", errNoFinder }

// Délais de la mémoire des versions retrouvées par empreinte.
const (
	versionMissRetry = 86400      // aucune étiquette ne correspondait : on réessaie au plus une fois par jour
	versionKeep      = 30 * 86400 // une version retrouvée est oubliée (puis retrouvée) au bout de 30 jours
)

// digestVersion : version de l'image `ref` dont l'empreinte est `digest`, retrouvée sur le registre, ou "".
// Mémorisée dans l'état : une empreinte garde toujours sa version.
func (u *Updater) digestVersion(ref, digest string) string {
	if digest == "" {
		return ""
	}
	repo, tag, _ := textutil.SplitRef(ref)
	image := repo + ":" + tag
	key := image + "@" + digest
	if v := u.state.Versions[key]; v != nil && (v.V != "" || u.now()-v.At < versionMissRetry) {
		return v.V
	}
	m, err := u.registry.VersionOf(image, digest)
	switch {
	case err == nil:
		u.state.Versions[key] = &state.Version{At: u.now(), V: m.Version}
		u.log(fmt.Sprintf("  %s : version %s retrouvée par empreinte (tag %s)", textutil.CleanText(image, 120),
			textutil.CleanText(m.Version, 40), textutil.CleanText(m.Tag, 80)))
		return m.Version
	case errors.Is(err, registry.ErrNoMatch):
		u.state.Versions[key] = &state.Version{At: u.now()}
	case !errors.Is(err, errNoFinder):
		u.log(fmt.Sprintf("  %s : version non retrouvée par empreinte (%s)", textutil.CleanText(image, 120), textutil.CleanText(err.Error(), 150)))
		u.add(secCheck, Fact{Mark: MarkWarn, Who: textutil.CleanText(image, 120), Text: "version introuvable sur le registre (" + textutil.CleanText(err.Error(), 150) + ")"})
	}
	return ""
}

// shape met une version à la forme attendue : stricte (X.Y.Z, sans « v ») pour les plages des avis de sécurité,
// sinon forme de release (X.Y[.Z], telle qu'écrite) pour les notes de release et les messages. "" si elle ne s'y prête pas.
func shape(v string, strict bool) string {
	if strict {
		if _, ok := textutil.ParseVersion(v); ok {
			return strings.TrimLeft(v, "v")
		}
		return ""
	}
	if _, ok := textutil.ParseReleaseVersion(v); ok {
		return v
	}
	return ""
}

// currentVersion : version de l'image EN COURS. 1. étiquette de version de l'image, si elle est complète (X.Y.Z) ;
// 2. si l'image en cours est celle que l'étiquette du compose désigne (à jour), le nom de cette étiquette s'il est une
// version complète ; 3. empreinte retrouvée sur le registre ; 4. hors forme stricte, étiquette de version partielle
// (X.Y). Une étiquette partielle passe en dernier : elle est souvent héritée de l'image de base (24.04 d'Ubuntu sur une
// image en 1.29.1), et les deux veilles doivent s'accorder. Le nom de l'étiquette ne vaut pas pour une image qui n'est
// pas à jour : le compose a pu changer d'étiquette (v1.8.1 → v1.8.2) sans que le conteneur soit recréé.
func (u *Updater) currentVersion(e *Eval, strict bool) string {
	partial := ""
	if e.OldImageID != "" {
		full, part := u.labelReleaseVersions(e.OldImageID)
		if v := shape(full, strict); v != "" {
			return v
		}
		if !strict {
			partial = part
		}
	}
	digest := e.OldDigest
	if e.Status == "uptodate" && e.Remote != "" {
		_, tag, _ := textutil.SplitRef(e.Ref)
		if v := shape(registry.TagVersion(tag), strict); v != "" {
			return v
		}
		digest = e.Remote
	}
	if v := shape(u.digestVersion(e.Ref, digest), strict); v != "" {
		return v
	}
	return partial
}

// remoteVersion : version de l'image CANDIDATE sans la télécharger : nom de l'étiquette s'il est une version complète
// (la candidate est, par construction, ce que l'étiquette désigne), sinon empreinte retrouvée sur le registre.
func (u *Updater) remoteVersion(e *Eval, strict bool) string {
	_, tag, _ := textutil.SplitRef(e.Ref)
	if v := shape(registry.TagVersion(tag), strict); v != "" {
		return v
	}
	return shape(u.digestVersion(e.Ref, e.Remote), strict)
}

// pruneVersions oublie les versions mémorisées trop anciennes (elles seront retrouvées au besoin).
func (u *Updater) pruneVersions() {
	horizon := u.now() - versionKeep
	for k, v := range u.state.Versions {
		if v.At < horizon {
			delete(u.state.Versions, k)
		}
	}
}
