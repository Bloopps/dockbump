package cli

// migrateCmd propose de mettre à jour les unités systemd installées dont la version est plus ancienne que celle de
// cet outil (aperçu, confirmation, sauvegarde), et de poser la page web si elle est absente. La configuration n'a qu'un format ; l'état se migre seul (copie de
// l'ancien fichier) à sa prochaine écriture.
func migrateCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	units := append(outdatedUnits(env, ""), missingPageUnit(env)...)
	if len(units) == 0 {
		log(newPalette(env).success("Les unités systemd sont à jour."))
		return 0, nil
	}
	return migrateUnits(env, g, newPrompter(env), sub.flags["--yes"], units, log)
}
