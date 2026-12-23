<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/logo-sombre.svg">
    <img src="docs/logo/logo-clair.svg" alt="dockbump" height="72">
  </picture>
</h1>

<p align="center">
  Des mises à jour prudentes pour vos piles <strong>Docker Compose</strong> : il attend, contrôle, installe, vérifie, et vous le dit.<br>
  <a href="README.md">English</a> · <strong>Français</strong>
</p>

<p align="center">
  <a href="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/Bloopps/dockbump/releases/latest"><img alt="Dernière version" src="https://img.shields.io/github/v/release/Bloopps/dockbump"></a>
  <a href="LICENSE"><img alt="Licence MIT" src="https://img.shields.io/github/license/Bloopps/dockbump"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/page-sombre.png">
    <img src="docs/images/page-claire.png" alt="La page de suivi : d'abord ce qui demande votre attention, puis les installations prévues et les nouvelles versions" width="640">
  </picture>
</p>

## Pourquoi

Installer une image dès sa publication, c'est être le premier à rencontrer ses bugs, ou une version compromise. Ne jamais mettre à
jour, c'est garder des failles connues. dockbump se place entre les deux :

- **Il attend.** Une nouvelle image n'est installée qu'après 3 jours sans changement (à votre choix), ou 6 heures si elle corrige un
  avis de sécurité grave qui touche votre version.
- **Vous décidez.** Chaque pile commence en mode `notify` : dockbump vous prévient, vous installez. `auto` est toujours un choix explicite.
- **Il vérifie.** Après une mise à jour, il contrôle le conteneur, sa santé Docker, les ports qui répondaient avant, et une adresse si
  vous en donnez une.
- **Il reste discret.** Un seul binaire statique, lancé par un minuteur `systemd`. Aucun conteneur n'a accès au socket Docker, et il
  n'y a aucune dépendance tierce.
- **Vous donnez des choix, pas des faits.** Fichiers compose, services, ordre, dépôts GitHub et versions sont détectés à chaque passage.

```toml
# /etc/dockbump/config.toml
delai   = "3d"
fenetre = "02:00-05:00"    # quand installer

[traefik]                  # une table par pile Compose à suivre ; tous ses services sont suivis

[immich]

[blog]
delai = "1d"
```

## Installation

Il faut Linux (amd64 ou arm64) avec `systemd`, et Docker avec ses plugins `compose` et `buildx`.

```sh
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
url=https://github.com/Bloopps/dockbump/releases/latest/download
curl -fsSLO "$url/dockbump-linux-$arch" && curl -fsSLO "$url/SHA256SUMS"
sha256sum -c SHA256SUMS --ignore-missing      # doit répondre OK (ou « Réussi »)
chmod +x "dockbump-linux-$arch" && sudo "./dockbump-linux-$arch" init
```

Avec l'outil `gh` de GitHub, on peut aussi vérifier que le binaire a bien été construit par ce dépôt :
`gh attestation verify "dockbump-linux-$arch" -R Bloopps/dockbump`.

`init` contrôle le serveur, installe le binaire et ses unités `systemd`, liste les piles trouvées et demande lesquelles suivre. Il
demande avant chaque modification et ne met à jour aucun de vos services. Restent deux commandes, qu'il affiche à la fin :

```sh
sudo dockbump set-webhook                     # où envoyer les messages (Discord, ntfy ou JSON)
sudo systemctl enable --now dockbump.timer    # le passage automatique, toutes les heures
```

Vous venez de Watchtower ? Arrêtez-le d'abord : les deux ne doivent pas mettre à jour les mêmes services.
Le [guide de mise en service](docs/DEPLOIEMENT.md) avance pas à pas.

## Au quotidien

```sh
sudo dockbump check                  # ce qui a une mise à jour ; n'installe rien
sudo dockbump now blog --yes         # installer maintenant (une pile, ou un service : blog/web)
sudo dockbump revert blog/web        # revenir à la version d'avant la dernière mise à jour faite par dockbump
sudo dockbump hold blog              # mettre en pause ; unhold pour reprendre
sudo dockbump edit                   # changer tous les réglages dans un menu
sudo dockbump list                   # ce qui est suivi, et tout ce qui a été détecté
sudo dockbump validate               # refaire toutes les détections et dire ce qui ne va pas
sudo dockbump update                 # mettre à jour dockbump lui-même (sommes vérifiées)
```

## Mises à jour de dockbump lui-même

dockbump vous prévient une fois quand une nouvelle version de lui-même sort ; `sudo dockbump update` l'installe. Pour qu'il installe
seul les corrections, écrivez ceci en haut de `config.toml` (ou passez par `sudo dockbump edit`) :

```toml
maj_dockbump = "auto"      # par défaut : "notify" ; "manual" : ne jamais regarder
```

Il attend alors le même délai que pour vos images. Seules les versions qui ne vous demandent rien s'installent ainsi (0.2.1 → 0.2.2) ;
les autres sont annoncées. Le programme téléchargé est vérifié et essayé une fois avant de remplacer l'ancien.

## Désinstallation

```sh
sudo dockbump uninstall              # montre la liste de ce qui sera supprimé, puis demande
```

La commande arrête le passage automatique et la page de suivi, puis supprime le programme lui-même (la commande `dockbump`
n'existe plus), ses unités `systemd`, les réglages, l'historique et les identifiants enregistrés. Vos conteneurs, vos images et
vos fichiers compose ne sont pas touchés. Les fichiers que dockbump n'a pas créés sont laissés en place et cités. Ajoutez
`--keep-data` pour garder réglages et historique en vue d'un prochain `init`.

## Aussi inclus

- **Page de suivi** (facultative) : en lecture seule, pour votre réseau local, sans aucun droit. Elle n'a pas de mot de passe : toute
  personne sur ce réseau voit vos applications, leurs versions et leurs failles connues.
- **Veille de sécurité** : avis GitHub et notes de version des projets que vous utilisez.
- **Plugins Traefik** : comparés à leurs dernières versions. Installés seulement si vous écrivez `plugins = "auto"`, et remis comme
  avant si Traefik ne marche plus pareil.

## Bon à savoir

- **Sauvegardez vos données.** dockbump met à jour des images, il ne sauvegarde rien. Une application qui a migré sa base peut
  refuser de démarrer sur l'image précédente.
- Quand une mise à jour échoue, dockbump vous alerte et **ne revient pas en arrière tout seul** : `revert` tient en une commande, et la
  décision est à vous.
- Les bases de données, les images construites sur l'hôte et les images épinglées par digest ne sont jamais suivies.
- Podman et le binaire séparé `docker-compose` ne sont pas gérés.

Tous les réglages, le modèle de menace et les limites connues sont dans [`docs/REFERENCE.md`](docs/REFERENCE.md).

## Contribuer

Bugs, idées et pull requests sont les bienvenus, en français ou en anglais : voir [CONTRIBUTING.md](CONTRIBUTING.md). Les failles se
signalent [en privé](SECURITY.md). Les changements sont dans [CHANGELOG.md](CHANGELOG.md).

## Licence

[MIT](LICENSE). dockbump est un projet indépendant, ni affilié à Docker, Inc., ni approuvé ou financé par elle. Docker est une marque de
Docker, Inc.
