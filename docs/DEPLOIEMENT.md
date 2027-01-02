# Guide d'installation

L'installation elle-même tient en deux étapes. Tout ce qui vient après est facultatif.
Le détail de chaque réglage est dans [REFERENCE.md](REFERENCE.md).

## Installer

**1. Télécharger**

```sh
sudo curl -fsSL -o /usr/local/sbin/dockbump https://github.com/Bloopps/dockbump/releases/latest/download/dockbump
sudo chmod +x /usr/local/sbin/dockbump
```

**2. Installer**

```sh
sudo dockbump init
```

`init` comporte trois étapes, et une quatrième si des images choisies sont privées. On répond avec les flèches et Entrée, et Échap revient à la
question précédente ; la réponse recommandée est déjà sélectionnée :

| Étape | Réponse |
| --- | --- |
| Applications à suivre | Entrée : toutes. Espace pour en décocher une, → pour choisir parmi ses services |
| Quand une nouvelle version sort | Entrée : vous prévenir, sans installer. Si vous choisissez l'installation automatique, `init` demande aussi le délai et les heures d'installation : prenez une réponse proposée, ou réglez les vôtres avec les flèches |
| Comment vous prévenir ? | Entrée : par un message. `init` demande alors l'adresse du webhook (saisie masquée) et envoie un message de test ; Entrée pour la donner plus tard. Vous pouvez aussi choisir la page web, qui n'a pas de mot de passe, ou les deux |
| Connexion à un registre | Entrée : le compte que le serveur connaît déjà, sinon plus tard |

Il affiche ensuite un récapitulatif et demande votre accord. Avant cet accord, rien n'est écrit sur le serveur ; `q` annule. Après, dockbump
vérifie toutes les heures. L'installation ne met rien à jour et ne modifie aucun conteneur.

Les notifications et la page peuvent être configurées plus tard : relancez `sudo dockbump init`, il ne repose que les questions restées sans réponse.

Si vous choisissez l'installation automatique et qu'un autre outil met déjà vos conteneurs à jour, arrêtez-le : deux outils ne doivent pas gérer les
mêmes services. Si c'est Watchtower, `init` le signale et donne les commandes.

## Vérifier que tout va bien

```sh
sudo dockbump check      # n'installe rien, n'envoie rien
```

- Les services sans nouveauté sont sous « À jour ». S'ils sont **tous** sous « Nouvelles versions », arrêtez-vous et
  [ouvrez une issue](https://github.com/Bloopps/dockbump/issues).
- Sous « À vérifier », chaque ligne donne la commande ou le réglage qui la corrige.

## Images privées

`init`, `add` et `edit` reconnaissent les images qu'ils ne peuvent pas lire et proposent de se connecter à leur registre. Pour le faire plus tard,
ou pour remplacer un jeton expiré :

```sh
sudo dockbump login ghcr.io
```

- Si le serveur est déjà connecté à ce registre avec `docker login`, dockbump propose de reprendre cette connexion.
- Sinon, il demande un compte et un jeton en lecture seule : pour ghcr.io, un jeton classique GitHub avec le seul droit `read:packages`.
- La connexion est vérifiée aussitôt. Elle n'est enregistrée que si dockbump peut lire les images des applications suivies.

## Laisser dockbump installer seul

Par défaut, il prévient et c'est vous qui installez, avec `sudo dockbump now APPLICATION --yes`. Pour une installation automatique après le délai :

```sh
sudo dockbump edit       # choisissez l'application, puis le mode « Installer automatiquement »
```

- Vérifiez d'abord que vos données sont sauvegardées, et que vous savez les restaurer.
- Commencez par les applications les moins importantes.
- Laissez en « Prévenir » ce qui vous couperait l'accès en cas de problème : proxy inverse, authentification.

## Page web

`init` la propose. Si vous l'avez laissée pour plus tard, relancez `sudo dockbump init`, ou :

```sh
sudo systemctl enable --now dockbump-page.service
```

Ouvrez `https://<adresse du serveur>:8095/` et acceptez une fois l'avertissement : la page a son propre certificat, dont l'empreinte se lit
avec `sudo journalctl -u dockbump-page -n 20 --no-pager`. Elle n'a **pas de mot de passe** et montre vos versions et vos failles connues : ne la
publiez jamais sur Internet.

## Pour les prudents

**Vérifier le programme téléchargé**, avant `init` :

```sh
cd /usr/local/sbin && curl -fsSL https://github.com/Bloopps/dockbump/releases/latest/download/SHA256SUMS | sha256sum -c --ignore-missing     # OK ou « Réussi »
gh attestation verify dockbump -R Bloopps/dockbump                       # facultatif : construit par ce dépôt
```

**Voir ce que `init` ferait**, sans rien installer de plus : `sudo dockbump --dry-run init --yes`.

### Essayer sur une application sans importance

Créez `/srv/essai/compose.yml` :

```yaml
name: essai
services:
  web:
    image: nginx:1.27-alpine
```

Faites-la démarrer sur une version ancienne, puis laissez dockbump la mettre à jour :

```sh
docker pull nginx:1.27.0-alpine && docker tag nginx:1.27.0-alpine nginx:1.27-alpine
cd /srv/essai && docker compose up -d
sudo dockbump add essai
sudo dockbump check essai             # une nouvelle version est annoncée
sudo dockbump now essai --yes         # installée, puis vérifiée
sudo dockbump revert essai/web        # et retour
```

Ensuite : `sudo dockbump delete essai`, `docker compose down`, et supprimez le dossier.

## Plugins Traefik en `auto`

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

Écrivez ensuite `plugins = "auto"` dans la table de l'application (`sudo dockbump edit`), puis `sudo dockbump validate` : il refuse tant que l'API
ne répond pas.

## Mettre en pause, désinstaller

Pour une pause (rien n'est supprimé) :

```sh
sudo systemctl disable --now dockbump.timer
sudo systemctl disable --now dockbump-page.service    # si vous l'aviez activée
```

Pour désinstaller :

```sh
sudo dockbump --dry-run uninstall     # la liste de ce qui serait supprimé
sudo dockbump uninstall               # la même liste, puis le choix : tout supprimer, garder les réglages, annuler
```

Si vous gardez les réglages et l'historique, un prochain `init` les reprend. Dans tous les cas vos services continuent de
tourner tels quels. Le détail est dans [REFERENCE.md](REFERENCE.md#désinstallation--uninstall).

## Dépannage

| Message | Cause probable | Que faire |
| --- | --- | --- |
| « Exec format error », « cannot execute binary file » | machine ARM (Raspberry Pi…) | à l'étape 1, télécharger `dockbump-arm64` à la place de `dockbump` (sans changer le reste) ; `update` choisit ensuite tout seul |
| « Le fichier de réglages est modifiable par d'autres comptes que root » | propriétaire ou droits du fichier | les deux commandes affichées avec le message |
| « ancien format de configuration » | fichier d'une version 0.1 | `sudo dockbump init` (l'ancien fichier est repris et gardé) |
| « application introuvable » | application arrêtée par `down`, supprimée ou renommée | la relancer (commande donnée) ou `sudo dockbump delete APPLICATION` |
| « docker compose config a échoué : … no such file » | le fichier compose d'origine n'existe plus | `docker compose up -d` depuis le dossier actuel de l'application |
| « image introuvable sur ghcr.io » | image privée, jeton expiré, ou image construite sur l'hôte (avant Docker 29) | `sudo dockbump login ghcr.io` (« Images privées ») ; sinon rien à surveiller |
| « digest distant introuvable » | limite de Docker Hub atteinte, ou `buildx` absent | attendre, ou installer `buildx` ou `regctl` |
| « … utilisent la même image et sont mis à jour ensemble » | réglages différents dans un même groupe | écrire ces réglages dans la table `[APPLICATION]` |
| `verifier_url` « INATTENDU » | code attendu à corriger, ou le serveur n'atteint pas son propre nom | adapter `codes_attendus` ou l'adresse |
| « plugins = "auto" sans API de Traefik lisible » | entrée locale ou `api.insecure` absente, Traefik pas redémarré | voir « Plugins Traefik en `auto` » ; sinon `plugins = "notify"` |
| plugin « non installé : fichier monté seul » | la configuration de Traefik est montée comme fichier | monter son dossier |
| la page ne démarre pas : « refus d'écouter » | pas d'adresse privée sur l'interface principale | la page n'écoute jamais sur une adresse publique : corriger le réseau |
| la page refuse l'adresse (421) | nom de domaine ou autre adresse que celle annoncée | ouvrir l'adresse exacte du journal |

Le sens de chaque message envoyé est dans [REFERENCE.md](REFERENCE.md#notifications).
