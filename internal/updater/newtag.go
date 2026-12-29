package updater

import (
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Le tag à écrire à la place de l'actuel, pour la page. Il n'est proposé que si le registre le connaît et s'il donne bien la
// version annoncée ; sinon la page dit seulement que le tag est à changer.

// nextTag : le tag qui donne la version `release`, ou une plus récente, et la version qu'il donne vraiment. Même forme que
// le tag actuel : v1.8.1 → v1.8.3, mais 8 → 9 (qui peut donner une 9.2 quand une 9.1 suffisait). "" : rien de sûr à proposer.
func (u *Updater) nextTag(e *Eval, release string) (tag, version string) {
	repo, cur, _ := textutil.SplitRef(e.Ref)
	need, ok := textutil.ParseReleaseVersion(release)
	if !ok {
		return "", ""
	}
	for _, t := range registry.NextTags(cur, release) {
		if t == cur {
			continue
		}
		digest, err := u.registry.TagDigest(repo + ":" + t)
		if err != nil {
			return "", "" // panne : la prochaine vérification le dira
		}
		if digest == "" {
			continue
		}
		if registry.TagForm(t) == registry.TagFull {
			return t, stripV(release)
		}
		got := u.branchVersion(e, repo, t, digest, release)
		if v, ok := textutil.ParseReleaseVersion(got); ok && v.Compare(need) >= 0 {
			return t, stripV(got)
		}
		return "", "" // une branche qui n'a pas encore cette version, ou dont la version est illisible
	}
	return "", ""
}

// branchVersion : la version que donne un tag de branche (« v4 »). D'abord les releases connues, dont le tag complet doit
// avoir la même empreinte : une seule question, et sûre même quand le dépôt a des milliers de tags. Sinon, la recherche
// générale par empreinte.
func (u *Updater) branchVersion(e *Eval, repo, tag, digest, release string) string {
	known := []string{release}
	if m := e.TagWatch.Major; m != nil && stripV(m.Tag) != stripV(release) {
		known = append(known, m.Tag)
	}
	for _, r := range known {
		full := registry.FullTag(tag, r)
		if full == "" || registry.TagForm(full) == registry.TagForm(tag) {
			continue
		}
		if d, err := u.registry.TagDigest(repo + ":" + full); err == nil && d == digest {
			return r
		}
	}
	return u.digestVersion(repo+":"+tag, digest)
}
