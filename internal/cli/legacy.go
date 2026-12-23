package cli

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/tomlmini"
)

// Reprise d'une installation de la version 0.1 : ses choix (updates.toml, une table [[service]] par service) préremplissent
// init, et son webhook (discord_webhook) est repris. Les anciens fichiers restent en place.

// legacy : ce que l'ancien fichier disait pour toutes les piles, et ce qui n'est pas repris.
type legacy struct {
	delay, window string
	lost          []string // clés de service sans reprise, à revoir à la main
}

// legacyLost : réglages de service de la version 0.1 qui changent ce que l'outil fait et ne sont pas repris. Les autres (fichiers
// compose, groupes, dépôts) sont maintenant détectés.
var legacyLost = []string{"smoke_url", "min_severity", "security_policy", "security_cooldown", "cleanup", "release_notes", "release_notes_ignore"}

// legacyChoices coche les piles que l'ancien fichier suivait, avec leurs modes, délais et fenêtres ; les autres sont décochées.
// Une valeur illisible n'est pas reprise. nil : pas d'ancien fichier utilisable (illisible, ou aucun service reconnu), rien
// n'est changé.
func legacyChoices(path string, cands []*candidate) *legacy {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	doc, err := tomlmini.Parse(data)
	if err != nil {
		return nil
	}
	str := func(t *tomlmini.Table, key string) string {
		if t == nil {
			return ""
		}
		v, _ := t.Get(key)
		return v.Str
	}
	// valid : une valeur que le nouveau fichier accepte pour cette clé ("" sinon)
	valid := func(key, v string) string {
		if _, err := checkChoices([]byte(key + " = " + tomlQuote(v) + "\n")); err != nil {
			return ""
		}
		return v
	}
	settings := doc.Tables["settings"]
	l := &legacy{delay: cmp.Or(valid("delai", str(settings, "default_cooldown")), defaultDelay), window: valid("fenetre", str(settings, "window"))}
	type old struct {
		mode, delay string
		window      *string
	}
	services := map[[2]string]*old{} // {dossier compose, service}
	for _, t := range doc.Arrays["service"] {
		o := &old{mode: str(t, "mode"), delay: valid("delai", str(t, "cooldown"))}
		if !slices.Contains(config.Modes, o.mode) {
			o.mode = "notify"
		}
		if _, written := t.Get("window"); written {
			w := valid("fenetre", str(t, "window"))
			o.window = &w
		}
		services[[2]string{filepath.Clean(str(t, "compose_dir")), str(t, "service")}] = o
		for _, k := range legacyLost {
			if _, written := t.Get(k); written && !slices.Contains(l.lost, k) {
				l.lost = append(l.lost, k)
			}
		}
	}
	type found struct {
		c   *candidate
		old []*old // par ligne de c.subs ; nil : non suivi
	}
	var all []found
	matched := false
	for _, c := range cands {
		dirs := map[string]string{}
		for _, s := range c.st.Services {
			dirs[s.Name] = filepath.Clean(s.Location.WorkDir)
		}
		f := found{c: c, old: make([]*old, len(c.subs))}
		for i, sr := range c.subs {
			for _, n := range sr.names {
				if o := services[[2]string{dirs[n], n}]; o != nil {
					f.old[i], matched = o, true
				}
			}
		}
		all = append(all, f)
	}
	if !matched {
		return nil
	}
	for _, f := range all {
		f.c.chosen, f.c.mode, f.c.preset = false, "notify", true
		for i, o := range f.old {
			sr := f.c.subs[i]
			sr.follow = o != nil
			if o == nil {
				continue
			}
			if !f.c.chosen { // le premier service suivi donne le mode de la pile, les autres s'en écartent au besoin
				f.c.chosen, f.c.mode = true, o.mode
			} else if o.mode != f.c.mode {
				sr.mode = o.mode
			}
			if o.delay != l.delay {
				sr.delay = o.delay
			}
			if o.window != nil && *o.window != l.window {
				sr.window = o.window
			}
		}
		if !f.c.chosen { // pile non suivie : si on la coche dans la liste, elle l'est en entier
			for _, sr := range f.c.subs {
				sr.follow = true
			}
		}
	}
	return l
}

// legacyWebhook reprend l'adresse de notification de la version 0.1 si aucune n'est enregistrée. Elle n'est jamais affichée.
func legacyWebhook(env *Env, p paths.Paths, pal palette, log func(string)) {
	if _, there := exists(p.Webhook); there {
		return
	}
	b, err := os.ReadFile(p.OldWebhook)
	if err != nil {
		return
	}
	if _, err := notify.SetWebhook(p.Webhook, p.WebhookFmt, false, func() (string, error) { return string(b), nil }, env.Probe, func(string) {}); err != nil {
		log(" " + pal.warn("⚠") + " adresse de notification de la version 0.1 non reprise (illisible) : sudo dockbump set-webhook")
		return
	}
	log(" " + pal.ok("✓") + " adresse de notification de la version 0.1 reprise")
}

// legacyNotice : ce que l'ancien fichier réglait et qui n'est pas repris.
func legacyNotice(pal palette, p paths.Paths, old *legacy, log func(string)) {
	if old == nil {
		return
	}
	if len(old.lost) > 0 {
		log(" " + pal.warn("⚠") + " réglages de la version 0.1 à revoir (sudo dockbump edit) : " + strings.Join(old.lost, ", "))
	}
	log("   " + pal.dim("l'ancien fichier reste en place, il n'est plus lu : "+config.OldFile(p.Config)))
}
