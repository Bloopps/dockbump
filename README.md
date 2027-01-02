<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/logo-sombre.svg">
    <img src="docs/logo/logo-clair.svg" alt="dockbump" height="72">
  </picture>
</h1>

<p align="center">
  Vos applications <strong>Docker Compose</strong> à jour, sans mauvaise surprise.<br>
  <strong>Français</strong> · <a href="README.en.md">English</a>
</p>

<p align="center">
  <a href="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/Bloopps/dockbump/releases/latest"><img alt="Dernière version" src="https://img.shields.io/github/v/release/Bloopps/dockbump"></a>
  <a href="LICENSE"><img alt="Licence MIT" src="https://img.shields.io/github/license/Bloopps/dockbump"></a>
</p>

dockbump surveille les applications Docker de votre serveur et vous prévient quand une nouvelle version sort. Vous l'installez en une
commande, ou vous le laissez faire après quelques jours, le temps que les premiers bugs soient corrigés.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/page-sombre.png">
    <img src="docs/images/page-claire.png" alt="La page web : deux applications à mettre à jour, dont une pour la sécurité, et quatre à jour" width="640">
  </picture>
</p>

## Ce qu'il fait

- **Il prévient** sur Discord, ntfy ou un autre webhook. Rien ne s'installe sans votre accord.
- **Il repère les failles** publiées sur GitHub : si votre version en a une, il le dit, avec la version qui la corrige.
- **Il vérifie après chaque mise à jour** que l'application marche toujours. Sinon, il vous prévient.
- **Il revient en arrière** en une commande, si la nouvelle version ne vous convient pas.
- **Il trouve tout seul** vos applications et leurs réglages : pas d'étiquette à ajouter dans vos fichiers compose.

C'est un seul programme, installé sur le serveur. Il ne tourne pas dans un conteneur.

## Installation

Il faut un serveur Linux avec `systemd`, et Docker avec ses plugins `compose` et `buildx`.

```sh
sudo curl -fsSL -o /usr/local/sbin/dockbump https://github.com/Bloopps/dockbump/releases/latest/download/dockbump
sudo chmod +x /usr/local/sbin/dockbump
sudo dockbump init
```

`init` vous pose trois questions : les applications à suivre, le traitement des nouvelles versions, et la façon de vous prévenir (par un message,
sur une page web, ou les deux). Il affiche un récapitulatif avant d'installer, et ne met rien à jour. Les notifications et la page peuvent être
configurées plus tard : relancez `sudo dockbump init`. Si une application choisie utilise des images privées, il propose aussi de se connecter
à leur registre.

> [!IMPORTANT]
> Si un autre outil met déjà vos conteneurs à jour, arrêtez-le : deux outils ne doivent pas gérer les mêmes applications.

Chaque question est expliquée dans le [guide d'installation](docs/DEPLOIEMENT.md).

## Utiliser

| Pour | Commande |
| --- | --- |
| voir ce qui a une mise à jour | `sudo dockbump check` |
| mettre à jour l'application « blog » | `sudo dockbump now blog --yes` |
| remettre la version d'avant du service « web » de « blog » | `sudo dockbump revert blog/web` |
| mettre en pause, puis reprendre | `sudo dockbump hold blog`, `sudo dockbump unhold blog` |
| changer les réglages, dans un menu | `sudo dockbump edit` |

## Prévenir ou installer automatiquement

Au départ, toutes les applications sont en mode « Prévenir ». Avec `sudo dockbump edit`, vous choisissez pour chacune :

| Mode | Nouvelle version | Correctif d'une faille grave |
| --- | --- | --- |
| **Prévenir** | un message, vous installez | un message, vous installez |
| **Installer automatiquement** | installée après 3 jours | installée après 6 heures |
| **Ignorer** | rien | rien |

Les 3 jours se changent, et vous pouvez limiter les installations à certaines heures, la nuit par exemple.

## Bon à savoir

- **Sauvegardez vos données.** dockbump met à jour des applications, il ne sauvegarde rien. Si la nouvelle version a transformé sa base de
  données, l'ancienne peut refuser de démarrer.
- **Une mise à jour qui échoue n'est pas annulée toute seule.** Vous recevez une notification, et `revert` rétablit l'ancienne version.
- **Une base de données ne change jamais de version majeure** : dockbump ne la suit que si sa version est écrite dans le compose
  (`postgres:17`, pas `postgres:latest`). Il vous prévient ; il ne l'installe seul que si vous le choisissez pour elle.
- **Ne sont pas suivies** : les images construites sur votre serveur et celles figées par une empreinte (`@sha256:…`).
- **La page web n'a pas de mot de passe.** Elle est facultative et ne permet pas d'agir, mais tout votre réseau local peut la voir.
- Podman et l'ancienne commande `docker-compose` ne sont pas gérés.

## Mettre à jour ou retirer dockbump

```sh
sudo dockbump update       # installer la dernière version de dockbump
sudo dockbump uninstall    # retirer dockbump : montre la liste, puis demande
```

dockbump vous prévient de ses propres nouvelles versions. `uninstall` supprime la commande `dockbump` et vous laisse
choisir : garder vos réglages et l'historique, ou tout supprimer. Vos conteneurs et vos fichiers compose ne sont pas touchés.

## En savoir plus

- [Guide d'installation](docs/DEPLOIEMENT.md) : images privées, installation automatique, page web, dépannage.
- [Référence](docs/REFERENCE.md) : tous les réglages et commandes, plugins Traefik, sécurité, limites connues.
- [Journal des versions](CHANGELOG.md).

## Contribuer

Bugs, idées et pull requests sont les bienvenus, en français ou en anglais : voir [CONTRIBUTING.md](CONTRIBUTING.md). Les failles se
signalent [en privé](SECURITY.md).

## Licence

[MIT](LICENSE). dockbump est un projet indépendant, ni affilié à Docker, Inc., ni approuvé ou financé par elle. Docker est une marque de
Docker, Inc.
