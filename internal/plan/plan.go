// Package plan combine les CHOIX du fichier de configuration et les FAITS détectés (piles, services, emplacements,
// configuration Traefik) en services prêts pour le passage (config.Service). Refait à chaque passage : un service
// ajouté dans une pile suivie est suivi au passage suivant, un dossier déplacé est retrouvé.
package plan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/stacks"
)

// Skip : service d'une pile suivie qui n'est pas suivi, avec la raison.
type Skip struct {
	Name   string // pile/service
	Reason string
}

// Result : services suivis (dans l'ordre : piles du fichier, puis ordre de mise à jour de chaque pile), services
// écartés, et problèmes de pile (pile suivie introuvable, table d'un service absent).
type Result struct {
	Services []*config.Service
	Skipped  []Skip
	Problems []Skip // Name = pile ou pile/service
	// Stacks : services suivis par pile (pour repérer les nouveaux services) et emplacement principal.
	Stacks map[string]StackSeen
}

// StackSeen : ce qu'on retient d'une pile détectée.
type StackSeen struct {
	Services []string
	Location stacks.Location
}

// TraefikFunc lit la configuration d'un conteneur Traefik (stacks.Traefik en réel).
type TraefikFunc func(containerID string) stacks.TraefikInfo

// Build construit les services suivis. detected : piles détectées (au moins celles du fichier).
func Build(ch *config.Choices, detected []*stacks.Stack, traefikOf TraefikFunc) Result {
	res := Result{Stacks: map[string]StackSeen{}}
	byName := map[string]*stacks.Stack{}
	for _, s := range detected {
		byName[s.Name] = s
	}
	for _, sc := range ch.Stacks {
		st := byName[sc.Name]
		if st == nil {
			res.Problems = append(res.Problems, Skip{sc.Name,
				"pile suivie introuvable : aucun conteneur de ce projet Compose sur l'hôte (arrêtée par « down », supprimée, ou renommée ?)"})
			continue
		}
		if st.Problem != "" {
			res.Problems = append(res.Problems, Skip{sc.Name, st.Problem})
		}
		known := map[string]bool{}
		for _, s := range st.Services {
			known[s.Name] = true
		}
		for _, name := range sc.SvcOrder {
			if !known[name] {
				res.Problems = append(res.Problems, Skip{config.FullName(sc.Name, name),
					fmt.Sprintf("table [%s.%s] : la pile n'a pas de service %s (services : %s)", sc.Name, name, name, strings.Join(serviceNames(st), ", "))})
			}
		}
		seen := StackSeen{}
		groups := groupNames(st)
		for _, d := range st.Services {
			full := config.FullName(sc.Name, d.Name)
			switch {
			case slices.Contains(sc.Ignorer, d.Name):
				res.Skipped = append(res.Skipped, Skip{full, "listé dans « ignorer »"})
				continue
			case d.Excluded != "":
				res.Skipped = append(res.Skipped, Skip{full, d.Excluded})
				continue
			}
			rules := ch.Resolve(sc.Name, d.Name)
			if d.Database && rules.Mode == "auto" && !ch.OwnMode(sc.Name, d.Name) { // une base ne s'installe seule que si on l'a demandé pour elle
				rules.Mode = "notify"
			}
			svc := service(rules, st, d, groups[d.Group])
			if d.Problem == "" && stacks.IsTraefik(d.Image) && len(d.Containers) > 0 && traefikOf != nil {
				ti := traefikOf(d.Containers[0].ID)
				svc.TraefikConfig, svc.TraefikPlugins = ti.ConfigFile, ti.ArgPlugins
			}
			res.Services = append(res.Services, svc)
			seen.Services = append(seen.Services, d.Name)
			if seen.Location.WorkDir == "" && d.Location.WorkDir != "" {
				seen.Location = d.Location
			}
		}
		res.Stacks[sc.Name] = seen
	}
	checkGroups(res.Services)
	return res
}

// checkGroups : les services d'un groupe (même image, même emplacement) sont mis à jour ensemble, avec un seul jeu de
// réglages. Si des tables [pile.service] leur en donnent de différents, aucun n'est mis à jour (erreur dite, avec la
// correction) plutôt que d'appliquer en silence les réglages de l'un aux autres.
func checkGroups(services []*config.Service) {
	type key struct {
		mode, window, depot, severity, policy string
		delai, securite                       int64
		cleanup                               bool
	}
	members := map[string][]*config.Service{}
	for _, s := range services {
		if s.Group != "" {
			members[s.Group] = append(members[s.Group], s)
		}
	}
	for g, list := range members {
		keys := map[key]bool{}
		for _, s := range list {
			keys[key{s.Mode, fmt.Sprint(s.Window), strings.Join(s.Advisories, ","), s.MinSeverity, s.SecurityPolicy,
				s.Cooldown, s.SecurityCooldown, s.Cleanup}] = true
		}
		if len(keys) < 2 {
			continue
		}
		for _, s := range list {
			if s.Problem == "" {
				s.Problem = fmt.Sprintf("%s partagent la même image et sont mis à jour ensemble : mode, delai, fenetre, depot, "+
					"garder_ancienne_image et réglages de sécurité doivent être les mêmes (écrivez-les dans [%s] plutôt que par service)",
					strings.ReplaceAll(strings.TrimPrefix(g, s.Stack+"/"), "+", ", "), s.Stack)
			}
		}
	}
}

func serviceNames(st *stacks.Stack) []string {
	out := make([]string, len(st.Services))
	for i, s := range st.Services {
		out[i] = s.Name
	}
	return out
}

// groupNames : nom lisible de chaque groupe détecté, « pile/a+b+c » (membres dans l'ordre de mise à jour).
func groupNames(st *stacks.Stack) map[string]string {
	members := map[string][]string{}
	for _, s := range st.Services {
		if s.Group != "" {
			members[s.Group] = append(members[s.Group], s.Name)
		}
	}
	out := map[string]string{"": ""}
	for id, m := range members {
		out[id] = st.Name + "/" + strings.Join(m, "+")
	}
	return out
}

func service(e config.Effective, st *stacks.Stack, d *stacks.Service, group string) *config.Service {
	svc := &config.Service{
		Name: config.FullName(st.Name, d.Name), Service: d.Name, Stack: st.Name, Project: st.Name,
		ComposeDir: d.Location.WorkDir, ComposeFiles: d.Location.Files, EnvFiles: d.Location.EnvFiles,
		Mode: e.Mode, Cooldown: e.Delai, Group: group, HealthTimeout: e.AttenteSante, Window: e.Fenetre,
		SmokeURL: e.VerifierURL, SmokeExpect: e.Codes, Advisories: e.Depot, MinSeverity: e.SeveriteMin,
		SecurityCooldown: e.DelaiSecurite, SecurityPolicy: e.Securite, Cleanup: !e.Garder,
		ReleaseNotes: e.Notes, ReleaseNotesIgnore: e.NotesIgnorer, Problem: d.Problem, PluginsMode: e.Plugins, Database: d.Database,
	}
	if svc.PluginsMode == "" {
		svc.PluginsMode = config.DefaultPluginsMode(e.Mode)
	}
	for _, p := range e.NotesIgnorer {
		if re, err := config.CompileIgnore(p); err == nil { // déjà validée à la lecture
			svc.IgnoreRE = append(svc.IgnoreRE, re)
		}
	}
	if svc.Problem == "" && d.Location.WorkDir == "" {
		svc.Problem = "emplacement de la pile inconnu"
	}
	return svc
}
