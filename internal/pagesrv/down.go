package pagesrv

import "github.com/Bloopps/dockbump/internal/page"

const (
	cmdStatus = "systemctl status dockbump.timer dockbump.service"
	// ranAfter : un passage prévu depuis plus longtemps, sans nouvel instantané, n'a pas eu lieu.
	ranAfter = 30 * 60
	// staleAfter : sans heure de prochain passage, un instantané de plus de 2 h dit que l'outil ne passe plus.
	staleAfter = 2 * 3600
)

// downFor dit si l'outil ne tourne plus. Tout vient de l'instantané : la page ne lit pas systemd (l'utilisateur éphémère de son
// unité n'a pas accès à D-Bus sur certains serveurs). L'outil y écrit, à la fin de chaque passage, l'heure du prochain passage
// prévu du minuteur ; si elle est dépassée de plus de 30 minutes sans nouvel instantané, un passage manque, quelle qu'en soit la
// cause (minuteur arrêté, service en échec avant d'écrire, machine éteinte) : la commande donnée la montre. Sans heure prévue
// (minuteur arrêté ou illisible à ce moment-là), c'est l'âge de l'instantané qui décide, au-delà de 2 h. Le code de sortie 1
// d'un passage est un service en erreur, dit dans la liste. snap nil : aucun passage encore, l'écran le dit.
func downFor(now int64, snap *page.Snapshot) *page.Command {
	if snap == nil {
		return nil
	}
	if t := snap.Timer; t != nil && t.Next > 0 {
		if now-t.Next <= ranAfter {
			return nil
		}
	} else if now-snap.End <= staleAfter {
		return nil
	}
	return &page.Command{Label: "Voir pourquoi", Cmds: []string{cmdStatus}}
}
