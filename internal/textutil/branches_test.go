package textutil

import (
	"slices"
	"strings"
	"testing"
)

// branchAdvisory : un avis d'une seule ligne, tel que GitHub le renvoie.
func branchAdvisory(t *testing.T, rng string, patched any) Advisory {
	t.Helper()
	a, ok := CompactAdvisory(advisory(1_000_000, map[string]any{"vulnerabilities": []any{
		map[string]any{"vulnerable_version_range": rng, "patched_versions": patched}}}))
	if !ok {
		t.Fatal("avis illisible")
	}
	return a
}

// hit : « touchée », « saine » ou « illisible ».
func hit(a Advisory, version string) string {
	verdict := "saine"
	for _, r := range a.Ranges {
		in, err := InRange(version, r)
		if in {
			return "touchée"
		}
		if err != nil {
			verdict = "illisible"
		}
	}
	return verdict
}

// Formes réelles (avis publiés par valkey, redis et argo-cd) : une valeur par branche, en une seule ligne.
func TestSplitBranches_RealAdvisories(t *testing.T) {
	for _, c := range []struct {
		name, rng, patched, latest string
		want                       map[string]string // version : verdict, puis version corrigée
	}{
		{"une fin, un correctif par branche", "<= 9.0.1", "9.0.2, 8.1.6, 8.0.7, 7.2.12", "", map[string]string{
			"8.1.10": "saine", "8.1.6": "saine", "8.1.5": "touchée 8.1.6", "8.0.7": "saine", "8.0.6": "touchée 8.0.7",
			"7.2.11": "touchée 7.2.12", "7.2.12": "saine", "7.0.0": "touchée 7.2.12", "9.0.1": "touchée 9.0.2", "9.0.2": "saine", "9.1.0": "saine",
			"8.2.0": "touchée 9.0.2", "8.2.0-rc1": "touchée 9.0.2", "8.1.6-rc1": "touchée 8.1.6"}}, // 8.2 : branche absente de la liste
		{"sans fin, dernière release connue", ">= 7.2", "7.2.9, 8.0.3, 8.1.1", "9.2.2", map[string]string{
			"8.1.10": "saine", "8.1.0": "touchée 8.1.1", "8.0.3": "saine", "7.2.8": "touchée 7.2.9", "7.0.0": "saine", "9.2.2": "saine"}},
		{"sans fin, dernière release inconnue : la plage écrite fait foi", ">= 7.2", "7.2.9, 8.0.3, 8.1.1", "", map[string]string{
			"8.1.10": "touchée 8.1.1", "8.0.4": "saine"}},
		{"une fin par branche", "<= 9.1.0, <= 9.0.4, <= 8.1.8, <= 8.0.9, <= 7.2.13", "9.1.1, 9.0.5, 8.1.9, 8.0.10, 7.2.14", "9.2.2", map[string]string{
			"8.1.8": "touchée 8.1.9", "8.1.9": "saine", "9.0.2": "touchée 9.0.5", "9.1.0": "touchée 9.1.1", "9.1.1": "saine", "9.2.2": "saine",
			"7.2.14": "saine", "7.2.13": "touchée 7.2.14", "8.2.0": "touchée 9.0.5"}},
		{"une fin par branche, pré-version comprise", "<= 9.2.0-rc1, <= 9.1.2, <= 9.0.6", "9.2.0-rc2, 9.1.3, 9.0.7", "9.2.2", map[string]string{
			"9.2.0": "saine", "9.2.0-rc1": "touchée 9.2.0-rc2", "9.1.2": "touchée 9.1.3", "9.1.3": "saine", "9.0.7": "saine"}},
		{"une fin par branche, sans correctif", "<= 9.0.4, <= 8.1.8", "", "9.2.2", map[string]string{
			"9.0.2": "touchée ", "8.1.8": "touchée ", "8.1.9": "saine", "9.0.5": "saine"}},
		{"une fin par branche, un seul correctif", "< 9.0.3, < 8.5.9", "9.0.3", "9.2.2", map[string]string{
			"8.5.3": "touchée 9.0.3", "8.5.9": "saine", "9.0.2": "touchée 9.0.3", "9.0.3": "saine"}},
		{"numéros avec « v »", "> 2.4", "v2.10.7, v2.9.12, 2.8.16", "3.1.0", map[string]string{
			"2.9.12": "saine", "2.9.11": "touchée 2.9.12", "2.10.6": "touchée 2.10.7", "3.1.0": "saine"}},
		{"plage illisible", "All", "7.0.12, 6.2.13", "8.0.0", map[string]string{"6.2.14": "illisible", "6.2.1": "illisible"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := branchAdvisory(t, c.rng, c.patched).TrimContradictions(c.latest)
			for v, want := range c.want {
				got := hit(a, v)
				if got == "touchée" {
					got += " " + a.PatchedFor(v)
				}
				if got != want {
					t.Errorf("%s : %q, attendu %q (plages %q)", v, got, want, a.Ranges)
				}
			}
		})
	}
}

// Une seule version, une plage ordinaire ou une liste qu'on ne sait pas lire : la plage reste telle qu'elle est écrite.
func TestSplitBranches_LeavesOrdinaryRangesAlone(t *testing.T) {
	for _, c := range []struct {
		rng, patched string
		want         []string
	}{
		{"< 3.6.3", "3.6.3", []string{"3.6.3"}},
		{">= 3.0.0, < 3.6.3", "3.6.3", []string{"3.6.3"}},
		{"<= 9.0.1", "9.0.2, bientôt", nil},
		{"<= 9.0.1", "9.0.2 and above, 8.1.6 and above", nil},
		{"<= 9.0.1", strings.Repeat("9.0.2, ", maxBranches) + "9.0.2", nil},
		{"<= 9.0.1", "9.0.2, 9.0.3", []string{"9.0.3"}}, // même branche : la plus prudente
	} {
		a := branchAdvisory(t, c.rng, c.patched)
		if !slices.Equal(a.Ranges, []string{c.rng}) || !slices.Equal(a.Patched, c.want) {
			t.Errorf("%q, %q : %q %q", c.rng, c.patched, a.Ranges, a.Patched)
		}
	}
}
