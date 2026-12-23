# Mise en service, pas à pas

Ce guide installe dockbump prudemment sur un serveur qui sert déjà : regarder d'abord, prévenir ensuite, installer seul en dernier.
Pour l'essentiel en deux minutes, le [README](../README.fr.md) suffit. Pour le détail de chaque réglage : [REFERENCE.md](REFERENCE.md).

## 1. Avant de commencer

```sh
docker --version ; docker compose version ; docker buildx version
docker compose ls          # les piles que dockbump verra
```

- Vérifiez que vos données sont sauvegardées, et que vous savez les restaurer.
- Une pile dont le fichier compose a été déplacé ou supprimé ne pourra pas être suivie : relancez-la depuis son dossier actuel.

## 2. Regarder sans rien installer

Téléchargez et vérifiez le binaire (voir le README), puis lancez-le avec des dossiers temporaires :

```sh
mkdir -p /tmp/essai/conf /tmp/essai/etat
docker compose ls -q | sed 's/.*/[&]/' > /tmp/essai/conf/config.toml     # toutes les piles, en « prévenir »
export CONFIGURATION_DIRECTORY=/tmp/essai/conf STATE_DIRECTORY=/tmp/essai/etat
./dockbump-linux-amd64 --allow-untrusted-config validate
./dockbump-linux-amd64 --allow-untrusted-config list
rm -r /tmp/essai ; unset CONFIGURATION_DIRECTORY STATE_DIRECTORY
```

`list` montre les services suivis, ceux écartés d'office et pourquoi (bases de données, Watchtower, proxys du socket Docker, images
construites sur l'hôte ou épinglées par digest), et le dépôt GitHub trouvé pour chacun.

## 3. Installer

```sh
sudo ./dockbump-linux-amd64 init
```

`init` contrôle le serveur, installe, puis propose les piles dans une liste à cocher. Laissez-les en « prévenir » (`notify`) et, à la
question du passage automatique, choisissez **observer seulement** (`check`) pour les premiers jours.

```sh
sudo dockbump set-webhook      # l'adresse n'est ni affichée ni journalisée ; un message de test part
sudo dockbump validate         # aucune ERREUR attendue
```

**Image privée** (ghcr.io par exemple) : créez un jeton en lecture seule (`read:packages`), réservé à dockbump :

```sh
sudo env DOCKER_CONFIG=/var/lib/dockbump/docker docker login ghcr.io -u <compte> --password-stdin
sudo chmod 600 /var/lib/dockbump/docker/config.json
```

## 4. Premier passage

```sh
sudo dockbump check
```

Rien n'est installé ni envoyé. À vérifier :

- les services sans nouveauté sont sous « À jour ». S'ils sont **tous** sous « Nouvelles versions », la comparaison ne correspond pas
  à votre moteur Docker : arrêtez-vous et [ouvrez une issue](https://github.com/Bloopps/dockbump/issues) ;
- sous « À vérifier », chaque ligne donne la commande ou le réglage qui la corrige ;
- un dépôt « deviné » est à confirmer : écrivez `depot = "propriétaire/nom"` avec `sudo dockbump edit`.

## 5. Essayer sur une pile sans importance

Avant de confier vos vrais services à dockbump, voyez-le faire une mise à jour. Créez `/srv/essai/compose.yml` :

```yaml
name: essai
services:
  web:
    image: nginx:1.27-alpine
```

Faites-la démarrer sur une version ancienne, puis suivez-la :

```sh
docker pull nginx:1.27.0-alpine && docker tag nginx:1.27.0-alpine nginx:1.27-alpine
cd /srv/essai && docker compose up -d
sudo dockbump add essai
sudo dockbump check essai             # une nouvelle version est annoncée
sudo dockbump now essai --yes         # installée, puis vérifiée
sudo dockbump revert essai/web        # et retour
```

Ensuite : `sudo dockbump delete essai`, `docker compose down`, et supprimez le dossier.

## 6. Observer, puis laisser faire

1. `sudo systemctl enable --now dockbump.timer` : un passage toutes les heures, qui observe seulement.
2. Après un jour ou deux, regardez `journalctl -u dockbump --since "2 days ago"` : pas d'erreur répétée.
3. **Si vous utilisez Watchtower, arrêtez-le maintenant** : `docker stop watchtower`. Gardez-le quelques jours avant de le supprimer.
4. `sudo dockbump init --passage run` : le passage automatique suit vos choix. En `notify`, il prévient ; en `auto`, il installe.
5. Passez en `auto` pile par pile avec `sudo dockbump edit`, en commençant par les moins importantes. Gardez en `notify` ce qui vous
   couperait l'accès en cas de problème (proxy inverse, authentification).

## 7. Page de suivi (facultative)

`init` pose l'unité sans l'activer :

```sh
sudo systemctl enable --now dockbump-page.service
sudo journalctl -u dockbump-page -n 20 --no-pager      # l'adresse à ouvrir, et l'empreinte du certificat
```

Ouvrez `https://<adresse du serveur>:8095/` et acceptez une fois l'avertissement : la page a son propre certificat. Elle n'a **pas de mot de
passe** et montre vos versions et vos failles connues : ne la publiez jamais sur Internet. Après une mise à jour de dockbump :
`sudo systemctl restart dockbump-page`.

## 8. Plugins Traefik en `auto` (facultatif)

Par défaut, dockbump prévient seulement. Pour qu'il installe, il doit lire l'API de Traefik depuis l'intérieur du conteneur. Ajoutez à la
configuration statique, puis redémarrez Traefik (courte coupure de tous les sites) :

```yaml
entryPoints:
  traefik:
    address: "127.0.0.1:8080"   # joignable seulement depuis le conteneur : ne publiez pas ce port
api:
  insecure: true                # sans mot de passe, sur cette seule entrée locale
```

- Si `ping` ou les métriques passent déjà par l'entrée `traefik` (leur choix par défaut), ils ne répondront plus de l'extérieur.
- Le **dossier** de la configuration doit être monté dans le conteneur, pas le fichier seul.

Écrivez ensuite `plugins = "auto"` dans la table de la pile (`sudo dockbump edit`), puis `sudo dockbump validate` : il refuse tant que l'API
ne répond pas.

## 9. Tout arrêter

Pour une pause (rien n'est supprimé) :

```sh
sudo systemctl disable --now dockbump.timer
sudo systemctl disable --now dockbump-page.service    # si vous l'aviez activée
```

Pour désinstaller :

```sh
sudo dockbump --dry-run uninstall     # la liste de ce qui serait supprimé
sudo dockbump uninstall               # la même liste, puis une question avant de supprimer
```

Avec `--keep-data`, les réglages et l'historique restent : un prochain `init` les reprend. Dans tous les cas vos services continuent de
tourner tels quels. Le détail est dans [REFERENCE.md](REFERENCE.md#désinstallation--uninstall).

## 10. Dépannage

| Message | Cause probable | Que faire |
| --- | --- | --- |
| « … doit appartenir à root » | fichier modifiable par d'autres | `sudo chown root:root` et `sudo chmod 644` sur le fichier |
| « ancien format de configuration » | fichier d'une version 0.1 | `sudo dockbump init` (l'ancien fichier est repris et gardé) |
| « pile suivie introuvable » | pile arrêtée par `down`, supprimée ou renommée | la relancer (commande donnée) ou `sudo dockbump delete PILE` |
| « docker compose config a échoué : … no such file » | le fichier compose d'origine n'existe plus | `docker compose up -d` depuis le dossier actuel de la pile |
| « image introuvable sur son registre » | image construite sur l'hôte, ou privée sans identifiants | identifiants (étape 3) ; sinon rien à surveiller |
| « digest distant introuvable » | limite de Docker Hub atteinte, ou `buildx` absent | attendre, ou installer `buildx` ou `regctl` |
| « … partagent la même image et sont mis à jour ensemble » | réglages différents dans un même groupe | écrire ces réglages dans la table `[pile]` |
| `verifier_url` « INATTENDU » | code attendu à corriger, ou le serveur n'atteint pas son propre nom | adapter `codes_attendus` ou l'adresse |
| « plugins = "auto" sans API de Traefik lisible » | entrée locale ou `api.insecure` absente, Traefik pas redémarré | étape 8 ; sinon `plugins = "notify"` |
| plugin « non installé : fichier monté seul » | la configuration de Traefik est montée comme fichier | monter son dossier |
| la page ne démarre pas : « refus d'écouter » | pas d'adresse privée sur l'interface principale | la page n'écoute jamais sur une adresse publique : corriger le réseau |
| la page refuse l'adresse (421) | nom de domaine ou autre adresse que celle annoncée | ouvrir l'adresse exacte du journal |

Le sens de chaque message envoyé est dans [REFERENCE.md](REFERENCE.md#notifications).
