package updater

import (
	"fmt"

	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Ce que l'étiquette du compose ne prendra jamais, et que le flux de releases d'un dépôt certain annonce pourtant :
//   - étiquette complète (X.Y.Z) : elle ne bougera jamais, toute version stable plus récente est à choisir à la main ;
//   - étiquette N ou X.Y : elle suit sa branche, mais une version MAJEURE plus récente est hors de son champ.
// Alertes seulement : rien n'est tiré, rien n'est appliqué, le délai n'est jamais touché. Sans dépôt certain, rien n'est
// dit : un flux deviné pourrait annoncer le contraire de la vérité.

// NewerRelease : une release stable plus récente, avec son lien (construit par l'outil).
type NewerRelease struct {
	Tag string
	URL string
	Pub int64
}

// TagWatch : ce que la veille sait de l'étiquette d'un service.
type TagWatch struct {
	// Stale : étiquette complète alors qu'une version stable plus récente existe.
	Stale *NewerRelease
	// Major : étiquette N ou X.Y alors qu'une version majeure plus récente existe.
	Major *NewerRelease
}

// fixedTag : l'étiquette complète d'un service qu'une release plus récente a dépassée ("" sinon).
func fixedTag(e *Eval) string {
	if e.TagWatch.Stale == nil {
		return ""
	}
	_, tag, _ := textutil.SplitRef(e.Ref)
	return textutil.CleanText(tag, 60)
}

// tagWatch examine les services actifs dont le dépôt est certain et dont les notes de release sont lues.
func (u *Updater) tagWatch(evals []*Eval) {
	for _, e := range evals {
		e.TagWatch = TagWatch{}
		svc := e.Svc
		if !svc.ReleaseNotes || !e.fastAllowed() || len(e.notesRepos()) == 0 || !isActive(e) || e.OldImageID == "" || e.Ref == "" {
			continue
		}
		_, tag, _ := textutil.SplitRef(e.Ref)
		form := registry.TagForm(tag)
		if form == "" {
			continue
		}
		cur, ok := textutil.ParseReleaseVersion(u.currentVersion(e, false))
		if !ok {
			continue
		}
		type found struct {
			v    textutil.Version
			repo string
			r    textutil.Release
		}
		var best *found
		for _, repo := range e.notesRepos() {
			for _, r := range u.releases(repo) {
				v, ok := textutil.ParseReleaseVersion(r.Tag)
				if r.Draft || r.Pre || !ok || v[3] == 0 || v.Compare(cur) <= 0 {
					continue
				}
				if form != registry.TagFull && v[0] <= cur[0] {
					continue // une étiquette N ou X.Y suit sa branche : seule une majeure plus récente lui échappe
				}
				if best == nil || v.Compare(best.v) > 0 {
					best = &found{v, repo, r}
				}
			}
		}
		if best == nil {
			continue
		}
		n := &NewerRelease{Tag: textutil.CleanText(best.r.Tag, 40), Pub: best.r.Pub,
			URL: fmt.Sprintf("https://github.com/%s/releases/tag/%s", best.repo, best.r.Tag)}
		if form == registry.TagFull {
			e.TagWatch.Stale = n
		} else {
			e.TagWatch.Major = n
		}
	}
}
