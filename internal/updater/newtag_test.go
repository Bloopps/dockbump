package updater

import (
	"errors"
	"testing"

	"github.com/Bloopps/dockbump/internal/fakeworld"
)

// ntSetup : un service « web » à jour dont le compose suit `tag`, en version `version` ; `releases` sont celles de son dépôt et
// `published` les tags que le registre connaît, avec la version que chacun donne.
func ntSetup(t *testing.T, tag, version string, releases []string, published map[string]string) (*env, []M) {
	t.Helper()
	b := newBase(t)
	const dir = "/stack/web"
	b.world.Add("web/app", dir, "app", "example.org/app:"+tag, 1, fakeworld.WithVersion(version))
	b.world.Registry["example.org/app:"+tag] = manifest(1)
	b.vers = map[string]string{}
	n := 10
	for tg, v := range published {
		n++
		b.world.Registry["example.org/app:"+tg] = manifest(n)
		if v != "" {
			b.vers["example.org/app:"+tg+"@"+dg(n)] = v
		}
	}
	b.gh["example/app"] = ghReply{200, []any{}, "e"}
	rels := make([]M, len(releases))
	for i, tg := range releases {
		rels[i] = release(b.clock, tg, "")
	}
	b.releasesOf("example/app", "r", rels...)
	return b, []M{svcN("web/app", dir, "app", M{"stack": "web", "mode": "notify", "advisories": []string{"example/app"}, "release_notes": true})}
}

// tagSeen : la ligne « Tag » que montre la page.
func (b *env) tagSeen(services []M) string {
	b.t.Helper()
	s := b.snap(b.mkPage(services), false)
	return partsAt(s.End, rowOf(b.t, appNamed(b.t, s, "web"), tagLabel).Parts)
}

// La page dit quoi écrire : le tag tel que le registre le connaît, pas la version remise en forme.
func TestNewTag_ThePageSaysWhatToWrite(t *testing.T) {
	b, list := ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, map[string]string{"v1.8.3": "v1.8.3"})
	s := b.snap(b.mkPage(list), false)
	b.voit(s, "web", `
		new | 1.8.1 → 1.8.3 | Tag à changer
		Tag : [v1.8.1] → [v1.8.3]
		Notes : 1.8.3<example/app/releases/tag/v1.8.3>`)

	// l'image n'a pas le « v » de sa release
	b, list = ntSetup(t, "3.9.0", "3.9.0", []string{"v3.10.0", "v3.9.0"}, map[string]string{"3.10.0": "3.10.0"})
	b.eq(b.tagSeen(list), "[3.9.0] → [3.10.0]")
	// et l'inverse
	b, list = ntSetup(t, "3.9.0", "3.9.0", []string{"3.10.0", "3.9.0"}, map[string]string{"v3.10.0": "v3.10.0"})
	b.eq(b.tagSeen(list), "[3.9.0] → [v3.10.0]")
}

// « 8 » devient « 9 », qui donne la dernière 9 : la page annonce la version qui sera vraiment installée.
func TestNewTag_ABranchTagAnnouncesTheVersionItReallyGives(t *testing.T) {
	b, list := ntSetup(t, "8", "8.1.13", []string{"9.2.2", "9.1.2", "8.1.13"}, map[string]string{"9": "9.2.2"})
	b.gh["example/app"] = ghReply{200, []any{fixedIn(b, "high", "9.1.2")}, "e"}
	s := b.snap(b.mkPage(list), false)
	b.voit(s, "web", `
		grave | 8.1.13 → 9.2.2 | Corrige !1 faille grave! · version majeure
		Tag : [8] → [9]
		Corrigée : 9.1.2 : high/`+ghsaA+`
		Notes : 9.2.2<example/app/releases/tag/9.2.2>`)

	// la branche existe, mais n'a pas encore la version qui corrige, ou sa version est illisible : 9 n'est dit nulle part
	for _, given := range []string{"9.1.1", ""} {
		b, list = ntSetup(t, "8", "8.1.13", []string{"9.1.2", "8.1.13"}, map[string]string{"9": given})
		b.gh["example/app"] = ghReply{200, []any{fixedIn(b, "high", "9.1.2")}, "e"}
		b.voit(b.snap(b.mkPage(list), false), "web", `
			grave | 8.1.13 → 9.1.2 | Corrige !1 faille grave! · version majeure
			Tag : [8]
			Corrigée : 9.1.2 : high/`+ghsaA+`
			Notes : 9.1.2<example/app/releases/tag/9.1.2>`)
	}
}

// Rien de sûr : la page dit que le tag est à changer, sans jamais inventer le nouveau.
func TestNewTag_ATagTheRegistryDoesNotKnowIsNeverProposed(t *testing.T) {
	want := `
		new | 1.8.1 → 1.8.3 | Tag à changer
		Tag : [v1.8.1]
		Notes : 1.8.3<example/app/releases/tag/v1.8.3>`
	b, list := ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, nil)
	b.voit(b.snap(b.mkPage(list), false), "web", want)
	b.eq(b.digCalls, []string{"example.org/app:v1.8.3", "example.org/app:1.8.3"})

	b, list = ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, map[string]string{"v1.8.3": "v1.8.3"})
	b.tagErr = errors.New("registre en panne")
	b.voit(b.snap(b.mkPage(list), false), "web", want)
}

// Un dépôt aux milliers de tags : la recherche générale ne trouve pas la version, le tag complet la prouve.
func TestNewTag_TheFullTagProvesTheVersionOfABranchTag(t *testing.T) {
	b, list := ntSetup(t, "v3", "v3.4.3", []string{"v4.0.1", "v3.4.3"}, map[string]string{"v4": ""})
	b.world.Registry["example.org/app:v4.0.1"] = b.world.Registry["example.org/app:v4"]
	b.in(`"t": "v4"`, dump(appNamed(t, b.snap(b.mkPage(list), false), "web")))
	// une autre empreinte : v4 n'est pas encore la 4.0.1
	b, list = ntSetup(t, "v3", "v3.4.3", []string{"v4.0.1", "v3.4.3"}, map[string]string{"v4": ""})
	b.world.Registry["example.org/app:v4.0.1"] = manifest(99)
	b.notIn(`"t": "v4"`, dump(appNamed(t, b.snap(b.mkPage(list), false), "web")))
}

func TestNewTag_AMajorReleaseIsSaidWithTheTagThatGivesIt(t *testing.T) {
	b, list := ntSetup(t, "v3", "v3.4.3", []string{"v4.0.1", "v3.4.3"}, map[string]string{"v4": "v4.0.1"})
	day := dayMonth(b.clock.t - 3600)
	b.voit(b.snap(b.mkPage(list), false), "web", `
		ok | 3.4.3 | Version majeure 4.0.1 · sortie le `+day+`
		Tag : [v3]
		Majeure : 4.0.1<example/app/releases/tag/v4.0.1>, avec le tag [v4]`)
}

// Le tag ouvre la fiche, même quand la faille n'a pas de correctif et que la nouvelle version ne la corrige pas.
func TestNewTag_TheTagOpensTheSheetEvenWhenNothingFixesTheFlaw(t *testing.T) {
	b, list := ntSetup(t, "v1.8.1", "v1.8.1", []string{"v1.8.3", "v1.8.1"}, map[string]string{"v1.8.3": "v1.8.3"})
	open := b.adv(advGHSA(ghsaA), advSev("medium"))
	open["vulnerabilities"] = []any{M{"vulnerable_version_range": "<= 1.8.3", "patched_versions": ""}}
	b.gh["example/app"] = ghReply{200, []any{open}, "e2"}
	b.voit(b.snap(b.mkPage(list), false), "web", `
		sec | 1.8.1 | 1 faille moyenne · pas encore de correctif
		Tag : [v1.8.1] à remplacer par [v1.8.3] pour la 1.8.3
		À faire : rien, aucune version ne la corrige encore
		Faille : ? : medium/`+ghsaA)
}
