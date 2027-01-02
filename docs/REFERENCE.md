# dockbump : référence complète

Document détaillé (fonctionnement, commandes, configuration, détections, veilles, limites). Pour démarrer, voir le
[README](../README.md).

Mises à jour automatiques d'images **Docker Compose**, sans conteneur qui détienne le droit de créer d'autres conteneurs.

Un outil en Go (bibliothèque standard seulement), livré en **un seul binaire statique**, qui tourne **sur l'hôte**, lancé par un
minuteur `systemd`. Pensé comme une alternative plus sûre à Watchtower pour un serveur personnel.

**Principe : le fichier de configuration ne contient que des choix, jamais des faits.** Choix : quelles applications suivre, en quel
mode, avec quel délai, à quelle heure, et les exceptions. Faits : chemins, fichiers compose, services, ordre, dépôts GitHub,
versions, emplacement de la configuration Traefik, fichiers de dockbump. Les faits sont **détectés** à chaque vérification et
**affichés avec leur source** (`list`, `validate`). Une détection qui échoue est dite, jamais devinée. dockbump fonctionne sur
n'importe quel hôte Docker (amd64 ou arm64) sans qu'on lui donne un seul chemin.

## Installation

Le binaire est statique (aucune dépendance) pour Linux **amd64** et **arm64**. Il lui faut seulement `docker` avec le plugin
`compose` (le binaire séparé `docker-compose` n'est pas géré), et `docker buildx` ou `regctl` pour lire les registres (détecté : `buildx` s'il répond, sinon
`regctl`). Paquets : `docker-compose-plugin` et `docker-buildx-plugin` (dépôt de Docker), `docker-compose-v2` et `docker-buildx` (Ubuntu). Chaque release GitHub contient `dockbump`, `dockbump-arm64` (machines ARM), `SHA256SUMS`, une
attestation d'origine (`gh attestation verify`) et des notes, les changements qui demandent une migration en tête. Sinon on compile (`CGO_ENABLED=0 go build -trimpath -o dockbump ./cmd/dockbump`, Go 1.27 ou plus récent).

**`sudo ./dockbump init`** installe et configure tout. Il pose d'abord toutes ses questions, montre un récapitulatif, puis demande un seul
accord : rien n'est écrit, installé ni activé avant. `q`, Ctrl-C ou une réponse absente annule tout. Au terminal, chaque question se répond
avec ↑ ↓ et Entrée, qui prend la réponse déjà sélectionnée ; hors terminal (entrée par un tube), avec le numéro de la réponse.

1. **Contrôles** (lecture seule) : Docker et `compose`, `buildx` ou `regctl`, systemd, binaire, dossiers et droits, fichiers du webhook et
   du jeton, unités et minuteur, accès au registre et à GitHub. Une seule ligne si tout va bien ; sinon chaque point ✗ (bloquant :
   `init` s'arrête) ou ⚠ (n'empêche pas), avec la commande qui le corrige. `init --check` rejoue ces contrôles seuls, en détail, à tout
   moment (code 0 si tout est ✓, 1 sinon) ; `init --skip-checks` ne passe que les contrôles non bloquants. Sans systemd en
   marche, seul `--no-install` convient : il enregistre les réglages, sans la vérification de chaque heure. Sans root, `init` s'arrête
   aussitôt et donne la commande à relancer.
2. **Applications à suivre.** Les applications détectées (jamais leur environnement), dans une liste à cocher : Espace pour cocher, `a`
   pour tout cocher ou décocher. Il en faut au moins une pour valider. Celles qui ont un service à suivre sont cochées d'avance ; chaque ligne dit ce qui n'est pas suivi et
   pourquoi, et les erreurs de détection sont écrites en entier dessous (fichier compose absent : son nom et son dossier). Celles qui ne
   peuvent pas être suivies viennent après la liste, rassemblées par raison. Si aucune application ne peut être suivie, `init` donne les raisons et s'arrête. Une application de plusieurs services s'ouvre avec → (← la referme) : une sous-ligne par service, ou par
   groupe de services liés (même image : mis à jour ensemble) ; Espace le suit ou non (`ignorer`). Hors terminal : les numéros (`1,3`).
   Avant la question, `init` demande à chaque registre si ces images peuvent être lues (leur existence seulement, 10 secondes au plus). Une
   application dont des images ne peuvent pas l'être porte la mention « connexion à ghcr.io nécessaire » ; si elle est choisie, cette
   connexion est demandée à la fin (étape 5).
3. **Quand une nouvelle version sort.** Prévenir (`notify`, sélectionné d'avance), installer automatiquement (`auto`), ou choisir
   application par application. `auto` ne vient que d'un choix ; `init` demande alors le **délai** commun, sauf avec `--delai` :
   1, 3 (sélectionné d'avance), 7 ou 14 jours, ou « Autre délai » : un nombre d'heures, de jours ou de semaines, réglé avec les
   flèches ou les chiffres (un an au plus). La question et le récapitulatif rappellent que le correctif confirmé d'une faille grave ou critique attend seulement
   `delai_securite` (6 h).
   Vient ensuite l'**heure des installations** (`fenetre`) : à toute heure (sélectionné d'avance), la nuit, de 2 h à 5 h, ou « Autre plage » : l'heure de
   début et celle de fin, réglées de la même façon (les minutes par pas de 5 avec les flèches). La plage dure au moins une heure, car la
   vérification, qui installe, passe une fois par heure : l'installation a lieu à la première de la plage. Hors terminal, ces deux réponses
   s'écrivent : `5 jours`, `22h30-5h`. La question montre l'heure du serveur ; seul le correctif d'une faille critique n'attend pas la plage. Rien de cela n'est demandé si aucune application n'est en `auto`.
   Application par application, au terminal : la liste reprend les applications choisies ; Espace passe de « Prévenir » à « Installer », et `d` ouvre
   la question du délai pour ce qui s'installe, avec les mêmes réponses (revenu au délai du dessus, plus de réglage à part). Sur un service (→), les mêmes touches lui
   donnent un mode ou un délai à part (table `[application.service]`). Hors terminal : `2=auto, 5=auto` ; `manual` (ignorer) y est accepté aussi.
4. **Comment vous prévenir ?** Par un message (sélectionné d'avance), sur une page web, les deux, ou plus tard.
   Pour un message, `init` demande ensuite l'adresse du webhook, en saisie masquée (format détecté). Un message de test est envoyé ; en cas d'échec,
   ou si l'adresse est refusée, la question est reposée avec la raison. Une adresse gardée malgré un échec est signalée jusqu'à l'écran de fin.
   L'adresse n'est enregistrée qu'avec le reste. Entrée : configurer plus tard.
   La page n'a pas de mot de passe : seul un choix explicite l'active. Elle n'est pas proposée si le serveur n'a pas d'adresse IPv4 privée, car elle
   refuserait de démarrer.
   Ce qui est déjà en place n'est pas redemandé : s'il ne manque que l'adresse, ou que la page, la question ne porte que sur elle. Si la vérification
   observe seulement, aucun message ne part : l'adresse n'est pas demandée.
5. **Connexion à un registre**, si des images choisies sont privées : une fois par registre (voir « Images privées »), et jamais pour une application
   ignorée. Un compte que le serveur connaît déjà est sélectionné d'avance ; sinon, c'est « Plus tard », qui ne bloque rien. Un compte ou un jeton
   refusé se corrige sur place ; Échap revient du jeton au nom du compte.
6. **Récapitulatif**, puis « Installer » ou « Annuler » (Entrée : installer). Il reprend vos réponses dans l'ordre des questions, avec le délai qui
   s'applique à chaque application. Si vos applications demandent trop de requêtes à GitHub pour une lecture par heure, `init` règle `lecture_github`
   et le récapitulatif donne l'intervalle (voir « Limite de GitHub »). Il avertit si ni les notifications ni la page web ne sont
   configurées, car rien ne signalera alors les nouvelles versions, et si Watchtower est en marche alors qu'une application s'installe
   automatiquement. `init` fait ensuite, dans l'ordre :
   - il crée les dossiers de dockbump (section « Fichiers de dockbump »), copie le binaire en cours dans `/usr/local/sbin/dockbump`
     (remplacé s'il diffère), écrit ses unités dans `/etc/systemd/system`, puis `systemctl daemon-reload`. Une unité déjà présente n'est
     remplacée que si elle est d'une version plus ancienne (marqueur `dockbump-unit-version`), après sauvegarde (`.bak-DATE`) ; une unité
     à la version courante, même adaptée, n'est pas touchée. `--no-install` saute cette étape ;
   - il écrit `config.toml` (droits 644), commenté, avec le `mode` de chaque application, même `notify` ;
   - il enregistre les connexions aux registres et l'adresse des alertes, active la vérification de chaque heure, qui suit alors les choix du fichier (voir ci-dessous), et la
     page si vous l'avez voulue. Sans historique, la première vérification part aussitôt : elle ne peut rien installer, le délai commence.

Au terminal, chaque question porte son numéro. Le total suit vos réponses : l'installation automatique, par exemple, ajoute deux questions.

**Revenir en arrière.** Au terminal, Échap ramène à la question précédente, du récapitulatif jusqu'à la première question. La réponse déjà donnée est
sélectionnée d'avance : une adresse, une connexion ou des réglages par application ne sont pas à refaire. Une réponse abandonnée ne laisse rien dans
le fichier de choix. Après « Installer », il n'y a plus de retour : les réglages se changent avec `edit`.

L'écran de fin donne l'adresse de la page et seulement les commandes qui servent encore : notifications non configurées, minuteur arrêté.
Il rappelle les connexions laissées pour plus tard et un message de test qui n'est pas parti. Si une application s'installe automatiquement, il
signale aussi un Watchtower en marche, sans l'arrêter, et donne les commandes pour qu'il ne redémarre pas avec le serveur.

Avec `--dry-run`, `init` pose les mêmes questions et s'arrête au récapitulatif : rien n'est écrit, aucun message n'est envoyé.

Relancé sur une installation déjà faite, `init` complète le programme et ses unités s'il le faut (après accord), puis pose seulement les
questions encore sans réponse : la vérification automatique, comment vous prévenir, la connexion à un registre. Le fichier de choix ne change pas.

**`init` ne lance aucune mise à jour et ne touche à aucun conteneur.** Version non interactive, qui n'active ni le minuteur ni la page :
`init --yes [--mode notify|manual|auto] [--delai 3d] [--passage run|check] [--include application,…] [--exclude application,…]` (sans `--include`, toutes les applications
détectées ; `--delai` prend toute durée valide, `1d`, `12h`…, et remplace la question). Elle ne reprend jamais une connexion à un registre :
elle donne la commande `sudo dockbump login`. Un
fichier existant n'est jamais écrasé : `init --force` le remplace après sauvegarde.

### La vérification automatique : `run` ou `check`

Le minuteur lance chaque heure la commande écrite dans `dockbump.service` :

| Commande | Ce que fait la vérification |
| --- | --- |
| `run` | suit les choix du fichier : prévient (`notify`), installe après le délai (`auto`) |
| `check` | observe seulement : ni message, ni installation ; le résultat se lit avec `journalctl -u dockbump` et sur la page |

Une unité que `init` vient d'installer est en `run`. `sudo dockbump init --passage check` ou `--passage run` la change, sans toucher au fichier
de choix. Une unité déjà là en `check` n'est changée que par cette option ou par un accord donné à `init`, jamais par `init --yes`. Une surcharge systemd (`systemctl edit dockbump.service`) qui donne sa propre commande l'emporte :
dockbump la lit, le dit, et ne la modifie jamais. Après `edit` ou `add`, dockbump avertit si la vérification automatique ne suivra pas
les choix (observation seulement, ou minuteur arrêté).

### Depuis docker-update

dockbump s'appelait docker-update jusqu'à la version 0.1.1. `docker-update update` ne trouve pas dockbump : le changement se fait une fois
à la main. Les réglages et l'historique sont gardés :

```sh
sudo systemctl disable --now docker-update.timer
sudo systemctl disable --now docker-update-page.service   # seulement si vous aviez la page web
sudo mv /etc/docker-update /etc/dockbump
sudo mv /var/lib/docker-update /var/lib/dockbump
sudo dockbump init                                        # pose les nouvelles unités (dockbump déjà téléchargé : voir le README)
sudo dockbump validate
sudo systemctl enable --now dockbump.timer                # et dockbump-page.service si vous aviez la page
```

Une surcharge écrite avec `systemctl edit docker-update.service` n'est pas reprise : `init` règle la vérification
automatique sur vos choix. Une fois `validate` sans erreur, supprimez `/usr/local/sbin/docker-update` et les unités `docker-update*` de
`/etc/systemd/system`.

La configuration de la version 0.1 (`updates.toml`, une table `[[service]]` par service) n'est plus lue. `init` en reprend les applications,
les modes, les délais, les fenêtres et l'adresse de notification (`discord_webhook`), et cite les réglages qu'il ne reprend pas ;
l'ancien fichier reste en place. Les applications sont reconnues par leur dossier compose.

**Configuration absente ou invalide.** Une vérification automatique qui ne peut pas la lire s'arrête (code 2) et envoie **une**
notification par erreur, pas une par heure (l'erreur annoncée est retenue dans `config-error`, dossier d'état).

L'installation pas à pas, le dépannage et l'arrêt complet sont dans [`DEPLOIEMENT.md`](DEPLOIEMENT.md).

## Ce qu'il fait

- **Délai de sécurité mesuré par dockbump.** Une image n'est appliquée que si son *digest* est resté le même pendant `delai`
  (3 jours par défaut), compté depuis la première fois que dockbump l'a **vu**. Une date écrite dans l'image, qu'un éditeur peut
  fausser, n'entre pas en jeu. Si le tag bouge avant la fin, le compteur repart. Le délai ne joue qu'en `auto` : en `notify`, une
  nouvelle version est annoncée à la vérification qui la voit, et reste « disponible » jusqu'à ce que vous l'installiez.
  Il se compte d'une vérification à l'autre : avec `5h`, une version vue à la vérification de 2 h 12 s'installe à celle de 7 h 12, même
  si son tour y vient quelques secondes plus tôt (marge d'un douzième du délai, 5 minutes au plus).
- **Veille de sécurité.** Il lit les avis de sécurité publiés par les dépôts GitHub des projets suivis. Si un avis touche la
  version **en cours** et que l'image candidate n'est **plus** touchée, le délai est ramené à `delai_securite` (6 h par défaut).
  Tout cas ambigu devient une **alerte**, jamais une accélération.
- **Veille des notes de version** (active dès qu'un dépôt est connu). Beaucoup de projets corrigent des failles sans publier
  d'avis : dockbump lit les notes des releases plus récentes que la version en cours et **alerte** s'il y trouve un motif de
  sécurité. Jamais d'accélération.
- **Plugins Traefik** : configuration statique de Traefik trouvée toute seule ; dockbump prévient des nouvelles versions, et ne les
  installe que si `plugins = "auto"` est écrit. Voir « Plugins Traefik ».
- **Application exacte.** Il tire le digest évalué (pas le tag, qui a pu bouger), retague localement, puis recrée le
  service avec `docker compose -p PROJET --project-directory DOSSIER -f … --env-file … up -d --no-deps --pull never --wait`,
  avec exactement ce que Compose a utilisé pour créer le conteneur (ses étiquettes).
- **Vérification après mise à jour, sans retour arrière automatique.** Voir « Vérification après mise à jour ». Si le service
  ne repart pas, dockbump **alerte et s'arrête** : une base ou une application a pu migrer, remettre l'ancienne image à l'aveugle
  est pire. L'alerte nomme l'image précédente (et sa version), qui reste sur le disque, et la commande pour y revenir : `sudo dockbump revert`.
  Le digest en échec n'est pas retenté ; un digest plus récent l'est.
- **Nettoyage.** Une fois la mise à jour **réussie**, l'image précédente est supprimée (`docker image rm`, comme le nettoyage de
  Watchtower). Jamais forcé : docker refuse si un conteneur utilise encore l'image ou si elle porte un autre nom, et ce n'est
  alors qu'une ligne de journal. Rien n'est supprimé après un échec. `garder_ancienne_image = true` la garde toujours.
- **Conteneurs arrêtés laissés tels quels.** Un service dont le conteneur est arrêté (`exited`, `created`, `paused`, `dead`…)
  n'est touché en rien : ni registre, ni mise à jour, ni démarrage, ni veille, ni nettoyage, ni compteur de délai. Seuls
  `running` et `restarting` sont suivis. Démarrez-le vous-même ; il est repris à la vérification suivante.
- **Nouveau service dans une application suivie** : suivi automatiquement, dans le mode de l'application, avec **une alerte unique**
  « Nouveau service suivi : application/service » (qui dit comment ne plus le suivre). Pendant la phase `check`, l'annonce attend la première
  vérification `run` : elle n'est jamais avalée en silence.
- **Service ou application disparus = erreur.** Un service déclaré dans le compose sans aucun conteneur, même arrêté (`down`
  partiel), ou une application suivie dont aucun conteneur ne reste, est une **ERREUR** signalée une fois (code de sortie 1). Pour une
  application disparue, le message cite son dernier emplacement connu et la commande `docker compose … up -d` qui la relance.
  `hold NOM` suspend cette erreur si l'arrêt est voulu.
- **Tags flottants** (`latest`, `main`, `master`, `dev`, `edge`, `nightly`, `stable`) : un service en `auto` qui en suit
  une reçoit un avertissement à chaque vérification (préférer un tag de version mineure).
- **Fenêtre horaire** (`02:00-05:00`) : on observe tout le temps, on n'applique que dans la fenêtre. Un avis *critique* l'ignore.
- **Groupes détectés** : les services d'une même application qui ont la même image cible **et le même emplacement** (dossier,
  fichiers) sont mis à jour ensemble, dans l'ordre de l'application.
- **Modes** : `auto` (applique après le délai), `notify` (prévient tout de suite, vous appliquez), `manual` (ignorer : ni
  message, même de sécurité, ni installation ; `check` et la page le montrent toujours). À l'écran : « Installer automatiquement », « Prévenir », « Ignorer ».
- **Un seul rapport par vérification** (Discord, ntfy ou JSON) : sections par importance, tableau des versions disponibles, silence s'il
  n'y a rien de nouveau. Sans mention possible, sans doublons, sans jamais journaliser l'URL. Voir « Notifications ».
- **Pause** (`hold`), **voie rapide** (`now`), **simulation** (`--dry-run`), verrou contre deux vérifications simultanées.

## Sous-commandes

Un **NOM** est une application (`boutique` : tous ses services suivis) ou un service (`boutique/web`).

| Commande | Effet |
| --- | --- |
| `validate [--online]` | refait toutes les détections (applications, services, emplacements, configuration Traefik, outils) et signale ce qui n'est pas détectable ; ne modifie rien. `--online` : vérifie aussi sur GitHub chaque `depot` écrit à la main (introuvable = erreur ; réseau ou limite de débit = avertissement) |
| `check [NOM…] [--notify]` | vérification de tout, ou de la sélection (voir « Ce qu'affichent check et run ») ; n'applique **rien**, n'envoie **rien**, ne télécharge **rien**. `--notify` : le tableau d'état de la sélection part en notification (📋, un message) |
| `run [NOM…]` | observe, applique ce qui est prêt en mode `auto`, notifie ; tout, ou la sélection |
| `now NOM… --yes` | applique tout de suite (sans délai ni fenêtre) ; sans `--yes`, simule |
| `hold NOM…` / `unhold NOM…` | met en pause / reprend (une application entière ou un service) |
| `revert SERVICE… [--yes]` | remet la version d'avant la dernière mise à jour **faite par dockbump** (voir « Journal et retour à la version précédente ») |
| `revert SERVICE --plugin NOM [--yes]` | remet la version d'avant la dernière installation automatique d'un plugin Traefik (voir « Plugins Traefik ») |
| `ignore-issue DÉPÔT#N` / `unignore-issue DÉPÔT#N` | ignore / reprend une issue GitHub d'un plugin Traefik suivi : ignorée, elle ne bloque plus aucune version et n'est plus signalée |
| `list [--details] [--all] [--json]` | les applications suivies, une par ligne, avec leur mode et leurs erreurs ; `--details` : chaque service, son mode, délai, fenêtre, groupe, image, dépôt et sa source, configuration Traefik, et les services non suivis avec la raison ; `--all` : aussi les applications non suivies ; `--json` : la même chose pour des scripts. Lecture seule |
| `add APPLICATION… [--mode M] [--yes]` | suit une application de plus (bloc `[APPLICATION]`, mode `notify` par défaut) ; refusé si l'application n'existe pas sur l'hôte ou est déjà suivie |
| `delete APPLICATION… [--keep-state] [--yes]` | ne suit plus ces applications : retire leur table et leurs tables `[application.service]`, nettoie l'état ; **aucun conteneur ni image n'est modifié** |
| `edit [APPLICATION] [--yes]` | **menu de réglage** au terminal (voir « Le menu de `edit` ») ; avec un nom d'application, ouvre directement ses réglages. Sans terminal, comme `--fichier` |
| `edit --fichier [--yes]` | pour modifier le fichier à la main : ouvre une copie de la configuration dans `$VISUAL` / `$EDITOR` (à défaut `nano`, sinon `editor` ou `vi`) ; si le résultat est invalide, propose de rouvrir ; sinon aperçu, confirmation, sauvegarde, écriture. Refuse d'écrire si le fichier a changé pendant l'édition |
| `login REGISTRE` | connecte dockbump à un registre d'images privées, par exemple `ghcr.io` (voir « Images privées ») |
| `set-webhook` | enregistre l'URL de notification (saisie masquée ou première ligne de l'entrée standard, jamais en argument), **détecte son format** (Discord ; sinon ntfy si `/v1/health` répond ; sinon JSON) et envoie un message de test |
| `notify-test` | renvoie un message de test |
| `init [--yes] [--check] [--force] [--skip-checks] [--no-install] [--mode M] [--delai D] [--passage run\|check] [--include …] [--exclude …]` | voir « Installation » |
| `update [--check]` | se met à jour depuis la dernière release GitHub (voir ci-dessous) |
| `migrate [--yes]` | met les unités systemd installées au format de cette version et propose la page web si elle est absente (voir « Migrations ») |
| `uninstall [--keep-data] [--yes]` | arrête et supprime tout ce que dockbump a installé (voir « Désinstallation : `uninstall` ») |
| `page [--port N]` | sert la page web, en lecture seule, sur le réseau local (voir « Page web ») ; port 8095 par défaut |
| `version` | affiche la version |
| `help [--all]`, `help COMMANDE` (ou `COMMANDE --help`) | l'aide : les commandes courantes, toutes, ou une seule en détail |

Les commandes lisent l'état de dockbump (dossier réservé à root) : elles se lancent avec `sudo`. Sans lui, dockbump s'arrête et donne
la commande à relancer.

Options globales, **avant** la commande : `--dry-run` (aucune commande qui modifie quoi que ce soit, état non écrit),
`--config FICHIER` (autre fichier de choix, pour le développement), `--allow-untrusted-config` (tests uniquement).

`add`, `delete` et `edit` éditent le fichier **par son texte**, sans toucher aux commentaires ni à la mise en forme. À chaque
écriture : aperçu (diff), confirmation (`--yes` pour passer ; `--dry-run` pour ne rien écrire), sauvegarde de l'ancien fichier en
`config.toml.bak-AAAAMMJJ-HHMMSS` (mêmes droits), écriture atomique avec le même propriétaire et les mêmes droits, relecture et
validation du résultat (l'ancien fichier est remis en place si elle échoue), sous le verrou des vérifications. Le reste des réglages
d'une application (délai, exceptions…) se change avec `edit`, qui montre un résumé à la place du diff.

### Le menu de `edit`

`sudo dockbump edit` montre toutes les applications suivies ; aucun texte TOML à taper. La première ligne, « Réglages communs », vaut pour toutes :
une application ou un service qui n'a pas sa propre valeur la suit.

| Touche | Effet |
| --- | --- |
| ↑ ↓ | se déplacer |
| ← → | changer la valeur |
| Entrée | ouvrir une ligne, ou saisir une autre valeur (un délai et une plage horaire se règlent avec les flèches, comme dans `init` ; une adresse s'écrit) |
| `m` | mode suivant (Prévenir, Installer automatiquement, Ignorer) |
| `x` ou Espace | ne plus suivre, ou suivre de nouveau, une application ou un service |
| `r` | remettre un réglage à sa valeur par défaut |
| `s` | résumé, puis « Enregistrer ? » |
| Échap, `q` | revenir à l'écran précédent ; sur le premier écran, quitter. Un changement en cours n'est ni enregistré ni annulé, et rien ne se perd sans une question |

- **Rien n'est écrit avant le « o » final.** D'ici là, chaque changement est marqué d'un « ● » avec l'ancienne valeur, et une ligne en bas de l'écran
  rappelle qu'il n'est pas enregistré. Le résumé dit ce qui change et, à part, ce qui **s'installera désormais seul**.
- Le délai et les heures d'installation n'apparaissent que là où quelque chose s'installe automatiquement : ailleurs, ils n'ont aucun effet. Une valeur
  écrite dans le fichier y reste, et revient à l'écran avec l'installation automatique. De même pour les réglages des correctifs de sécurité, que les
  contrôles des plugins Traefik suivent aussi.
- Une valeur saisie est vérifiée par les mêmes règles que le fichier ; une valeur refusée ne peut pas être enregistrée.
- Seules les clés changées bougent dans le fichier : commentaires et mise en forme restent. Revenir à la valeur d'origine ne laisse
  aucun changement.
- `plugins = "auto"` ne peut pas être choisi tant que l'API de Traefik n'est pas lisible ; le menu dit pourquoi.
- Les services qui partagent une image se règlent ensemble ; seule l'adresse à tester reste propre à chacun.
- Le dernier service suivi d'une application ne peut pas être retiré : retirer l'application avec `x`.
- Si le fichier a changé pendant l'édition, rien n'est écrit. Si une vérification est en cours, les changements restent dans le menu.
- Un fichier invalide n'ouvre pas le menu : le corriger avec `edit --fichier`.

### Ce qu'affichent `check` et `run`

Une seule vue, complète, sans option de détail : seul ce qui demande une action a une ligne, rangée par rubrique, puis une
ligne pour les services à jour et une pour les non suivis.

| Rubrique | Contenu |
|---|---|
| Mises à jour (`run`) | ✓ mise à jour réussie (`avant → après`, vérification, nettoyage) · ✗ échec (raison, images conservées, comment revenir) |
| Nouvelles versions | en `auto` : ⏳ en attente (`dans 10 h (délai 1 j)`, ou délai de sécurité), puis ✓ prête (quand elle sera prise) · en `notify` : ✓ disponible, avec la commande `now` · ⚠ déjà tentée sans succès |
| À lire | 🔒 avis de sécurité et notes de version qui annoncent des failles corrigées (une ligne par service, identifiants, liens) · 🧩 plugin Traefik en retard, avec le résultat des contrôles, et surveillance d'un plugin installé · · signal faible (« security » sans faille nommée) |
| À vérifier | ✗ rien n'est surveillé (image privée sans identifiants : avec la commande `sudo dockbump login`, erreur) · ⚠ surveillance incomplète (version introuvable, aucun dépôt GitHub, GitHub injoignable, tag flottant en auto, `verifier_url` inattendu) · ? à confirmer (dépôt deviné, ambigu ou changé, avec la ligne à écrire par `edit`) · · pour information (arrêté, en pause, nouveau service) |
| À jour | `nom version`, tous |
| Non suivis | par raison (base de données, image construite sur ce serveur, épinglée par digest…) |

Les lignes identiques de plusieurs services d'une application n'en font qu'une (`boutique (5 services)`, puis leur liste). Au terminal,
la vue est en bandeau et repliée à sa largeur, sauf les commandes et les liens, jamais coupés. Ailleurs (journal systemd, tube),
la même vue en clair : un en-tête avec les comptes, puis une ligne par fait commençant par sa rubrique (`nouvelle version :`,
`à lire :`, `à vérifier :`, `fait :`, `échec :`, `à jour :`, `non suivis :`), pour `journalctl -u dockbump | grep`.
Les autres commandes (`now`, `hold`, `pending`…) gardent leur journal ligne à ligne.

### Mise à jour de dockbump : `update`

`dockbump update` lit la dernière release de `Bloopps/dockbump`, télécharge le programme de cette machine et `SHA256SUMS` (https
seulement), refuse tout fichier dont la somme SHA256 diffère ou qui n'est pas un ELF de la bonne architecture, essaie le programme
téléchargé (`version`), puis remplace le binaire en cours par un renommage atomique (en cas d'échec, l'ancien reste en place). Il
demande les droits d'écriture sur le dossier du binaire (en général `sudo`), et relance la page web si elle tourne. Il ne lit
ni ne modifie la configuration, l'état ou les conteneurs, et n'installe jamais une version plus ancienne. `--check` (ou
`--dry-run`) dit seulement s'il existe mieux. Une compilation locale (`dev`) est remplacée par la dernière release. Limite : la
somme et les binaires viennent de la même release ; elle protège d'un téléchargement corrompu, pas d'une release malveillante
(c'est la confiance accordée au dépôt GitHub). L'attestation d'origine se vérifie à la main avec `gh`.

### Nouvelles versions de dockbump : `maj_dockbump`

Chaque vérification complète compare la version en cours à la dernière release de `Bloopps/dockbump` (une lecture de GitHub toutes les
6 heures au plus). Une compilation locale (`dev`) n'est jamais comparée.

| Valeur | Effet |
|---|---|
| `notify` (défaut) | la nouvelle version est annoncée une fois (⬆️), avec la commande à lancer |
| `auto` | elle est installée par la vérification automatique, puis dite dans ✅ |
| `manual` | rien n'est lu, rien n'est annoncé |

En `auto`, une version est installée seulement si :

- elle est de la **même lignée** : même version majeure et, avant la 1.0, même version mineure (0.2.1 → 0.2.2). Les autres peuvent
  demander une action : elles sont annoncées, à installer avec `sudo dockbump update` après lecture des notes ;
- ses fichiers n'ont pas bougé depuis `delai` (celui de la racine, 3 jours par défaut). Un fichier remplacé après la publication
  fait repartir le délai. La release est relue juste avant l'installation : retirée ou modifiée, elle attend ;
- l'heure est dans la `fenetre` de la racine ;
- la vérification est lancée par le programme installé (`/usr/local/sbin/dockbump`), en `run` et non en `check`.

La page web montre la nouvelle version sur une ligne « dockbump », avec le lien des notes : disponible, prévue (et
placée dans « Installations prévues »), ou refusée. Une installation automatique y est dite pendant 24 h.

Les contrôles sont ceux de `update`. Une panne de réseau est réessayée sans message. Un refus (somme différente, programme qui ne démarre
pas…) est annoncé une fois, et l'ancienne version reste en place. La page web est relancée si elle tourne. Il n'y a pas de retour
automatique : pour revenir, passez en `notify`, puis posez le binaire d'une ancienne release avec `sudo install -m 755`.

L'unité `dockbump.service` (version 4) ouvre `/usr/local/sbin` en écriture pour cela. Avec une unité plus ancienne, l'installation
automatique échoue sans rien changer : `sudo dockbump migrate`.

### Désinstallation : `uninstall`

`sudo dockbump uninstall` montre la liste exacte de ce qui part, puis demande : « Tout supprimer », « Garder les réglages et l'historique » ou
« Annuler ». « Annuler » est choisi d'avance. `--yes` supprime tout sans question ; `dockbump --dry-run uninstall` montre la liste sans rien supprimer.
Hors terminal (réponse envoyée par un tube), la question attend seulement oui ou non.

| Supprimé | Conservé |
|---|---|
| le minuteur et la page, arrêtés d'abord ; leurs unités, surcharges (`systemctl edit`) et copies `.bak-*` | conteneurs, images, volumes, fichiers compose |
| le programme (`/usr/local/sbin/dockbump`) et ses anciennes copies, si vous en avez fait (`dockbump.bak-*`, dans le même dossier) | configuration de Traefik, plugins installés compris |
| `/etc/dockbump` : réglages et copies, adresse de notification, jeton GitHub | les fichiers que dockbump n'a pas écrits, même dans ses dossiers : ils sont cités |
| `/var/lib/dockbump` : historique, identifiants de registre, copies de la configuration de Traefik | le journal de systemd (`journalctl`), qui s'efface selon ses propres règles |
| le certificat de la page (`/var/cache/dockbump-page`) | le fichier téléchargé pour l'installation, s'il est encore là |

- **« Garder les réglages et l'historique »**, ou l'option `--keep-data`, laisse `/etc/dockbump` et `/var/lib/dockbump` en place, avec l'adresse de
  notification et les jetons. Un prochain `init` reprend ces réglages tels quels et propose de réactiver le minuteur.
- Sans l'historique, `revert` n'est plus possible pour les mises à jour passées.
- Si une vérification est en cours, rien n'est supprimé : relancez quelques minutes plus tard. Si une unité refuse de s'arrêter, rien n'est
  supprimé non plus. Si un fichier résiste, le programme reste, pour pouvoir relancer la commande.
- À défaire à la main si vous l'aviez ajouté pour dockbump : l'entrée locale de l'API de Traefik (voir « Plugins Traefik »).
- Révoquez aussi, chez GitHub, le registre ou Discord, les jetons et le webhook créés pour dockbump : seule leur copie locale est effacée.

### Migrations

- **Configuration.** L'ancien format (`[settings]`, `[[service]]`, chemins écrits à la main) est **refusé** avec un message qui
  renvoie vers `init`, qui en reprend l'essentiel (voir [Depuis docker-update](#depuis-docker-update)).
- **État** (clé `schema`, actuellement 6). Un état plus ancien est migré en mémoire ; à sa première écriture, l'ancien fichier
  est copié en `state.json.vN.bak`. Du schéma 1 au 2, ce qui était rangé par nom de service (pauses, erreurs, alertes, dépôts
  détectés) est oublié, car les services s'appellent désormais `application/service` ; ce qui est rangé par image ou par dépôt (première
  observation des images, avis, releases, versions) est gardé. Du schéma 2 au 3, les listes d'avis en cache sont
  relues en entier à la vérification suivante (elles gardent désormais la version qui corrige chaque avis) ; de même du schéma 3 au 4
  (la forme « >= 0.20.0 » de la version corrigée, courante dans les avis d'un dépôt, n'était pas lue). Du schéma 4 au 5, les
  releases en cache sont relues en entier (elles gardent désormais la ligne qui annonce une rupture). Du schéma 5 au 6, les listes
  d'avis sont de nouveau relues (elles sont désormais découpées par branche). Un état plus récent que dockbump est refusé (code 1).
- **Unités systemd** : chaque unité fournie porte une ligne `# dockbump-unit-version: N` (actuellement 5). Si l'unité
  installée est plus ancienne et différente de la fournie, `validate` avertit et `migrate` montre les différences, demande
  confirmation unité par unité (`--yes` : sans demander), sauvegarde l'ancienne (`.bak-DATE`), écrit la nouvelle puis lance
  `systemctl daemon-reload` (rien n'est redémarré). Pour garder des réglages, préférer un fichier de surcharge
  (`systemctl edit dockbump.service`) plutôt que de modifier l'unité. L'unité de la page web
  (`dockbump-page.service`) suit la même règle ; un autre port écrit dans son `ExecStart` (`page --port 9000`) est gardé.
  Absente, elle est **proposée** par `migrate` (aperçu, confirmation) et par `init` ; elle est écrite sans être activée.
- Pour le développeur : un changement du format d'état ajoute une entrée à la fin de `migrations` (`internal/state/state.go`) ;
  pour une unité, modifier le fichier de `deploy/` et incrémenter `deploy.UnitVersion` avec un test ; ne jamais modifier une
  migration déjà publiée.

## Configuration

Fichier `config.toml`, voir [`examples/config.example.toml`](../examples/config.example.toml). Il doit appartenir à `root` et ne
pas être modifiable par d'autres (il décide de ce que dockbump pilote en root) : dockbump **refuse de démarrer** sinon.

```toml
delai   = "3d"
fenetre = "02:00-05:00"

[traefik]
mode = "auto"

[boutique]
delai = "1d"
garder_ancienne_image = true

[boutique.web]
verifier_url   = "https://boutique.example/health"
codes_attendus = [200]
```

- Une table `[nom]` désigne une **application Compose** par son nom de projet (celui de `docker compose ls`). Une application non listée n'est
  **jamais** touchée.
- Une table `[application.service]` règle un seul service ; elle hérite de l'application, qui hérite de la racine.
- Clé inconnue, faute de frappe, valeur invalide, table d'un service absent de l'application : **erreur** (code 2).

| Clé | Où | Défaut | Rôle |
|---|---|---|---|
| `delai` | racine, application, service | `3d` | durée pendant laquelle une image doit rester identique avant d'être appliquée (`90m`, `6h`, `3d`…) ; sans effet hors `auto` |
| `fenetre` | racine, application, service | `""` (à toute heure) | plage horaire où l'on applique (on observe toujours) |
| `maj_dockbump` | racine | `notify` | nouvelles versions de dockbump lui-même : `notify`, `auto` ou `manual` (voir « Nouvelles versions de dockbump ») |
| `lecture_github` | racine | `1h` | intervalle entre deux lectures de GitHub (failles, notes de version), de `1h` à `7d` ; voir « Limite de GitHub » |
| `mode` | application, service | `notify` | `auto` (applique ; pour une base de données, seulement écrit à son nom), `notify` (prévient), `manual` (ignorer : jamais annoncé) |
| `plugins` | application, service | `notify` (`manual` si le `mode` l'est ; jamais `auto` sans l'écrire) | mode des plugins Traefik de l'application (`auto`, `notify`, `manual`) ; voir « Plugins Traefik ». `auto` : `validate` exige l'API de Traefik |
| `garder_ancienne_image` | racine, application, service | `false` | ne pas supprimer l'image précédente après une mise à jour réussie |
| `ignorer` | application | `[]` | services de l'application à ne pas suivre (en plus des exclusions d'office) |
| `depot` | application, service | détecté | dépôt(s) GitHub `propriétaire/nom`, seulement si la détection échoue ou se trompe |
| `notes` | racine, application, service | `true` | veille des notes de version (active dès qu'un dépôt est connu) |
| `notes_ignorer` | application, service | `[]` | expressions régulières qui écartent des extraits bruyants des notes |
| `verifier_url` + `codes_attendus` | service | aucun | URL testée après mise à jour, en plus des vérifications automatiques |

Réglages avancés : `delai_securite` (`6h` : délai quand un avis de sécurité est corrigé par la candidate), `severite_min`
(`high` ; `low`, `medium`, `high`, `critical`), `securite` (`rapide` : correctif confirmé appliqué après `delai_securite` ;
`alerte` : prévenir seulement), `attente_sante` (`180s` : durée maximale de la vérification après mise à jour).

Les services d'un **groupe** (même image, même emplacement) sont mis à jour ensemble avec un seul jeu de réglages : si des tables
`[application.service]` leur donnent des `mode`, `delai`, `fenetre`, `depot`, `garder_ancienne_image` ou réglages de sécurité différents,
aucun n'est mis à jour et l'erreur dit d'écrire ces réglages dans `[application]`.

## Détections

| Fait | Source, dans l'ordre | Si rien n'est trouvé |
|---|---|---|
| Services d'une application suivie | conteneurs du projet Compose (étiquette `com.docker.compose.project`), y compris arrêtés ; conteneurs ponctuels (`run`) ignorés | ERREUR « application introuvable » |
| Dossier, fichiers `-f`, `--env-file`, `-p` | étiquettes Compose **du conteneur lui-même** (`project.working_dir`, `project.config_files`, `project.environment_file`, `project`) | ERREUR pour ce service |
| Image cible | `docker compose config` (ce que `up` appliquera ; jamais journalisé) | ERREUR |
| Ordre dans une application | `depends_on` du compose, à défaut étiquette `com.docker.compose.depends_on` ; dépendances d'abord, à égalité ordre alphabétique ; cycle signalé | ordre alphabétique |
| Groupes | même application, même image cible, même emplacement | — |
| Version en cours | étiquette `org.opencontainers.image.version` ; sinon le tag, s'il est une version complète (`v1.8.1`) et que l'image en cours est à jour ; sinon correspondance d'empreinte sur le registre | « version illisible » (alerte unique) |
| Version candidate | le tag, s'il est une version complète, sinon empreinte sur le registre, **sans télécharger l'image** | téléchargement (sans exécution) pour lire son étiquette `org.opencontainers.image.version` |
| Dépôt GitHub | voir « Dépôt GitHub détecté » | pas de veille, dit par `list` |
| Configuration Traefik | conteneur dont l'image est `traefik` : argument `--configFile`, sinon emplacements par défaut de Traefik (`/etc/traefik/traefik.{toml,yaml,yml}`, dossier de travail), traduits en chemin hôte par le montage le plus précis ; plugins aussi lus dans les arguments `--experimental.plugins.*` (jamais journalisés) | « configuration Traefik introuvable » (journal) |
| Outils | `docker compose` (plugin) ; `buildx` ou `regctl` | ERREUR claire à `validate` et `init` |

**Exclus d'office**, avec la raison affichée par `list`, `check` et `init` :

- base de données dont le tag ne fixe pas la série, ou dont le compose a changé (voir « Bases de données ») ;
- Watchtower, qui met déjà à jour des conteneurs ;
- images construites localement (`build` dans le compose, ou image sans empreinte de registre) ; avec le stockage d'images
  containerd, une image construite sur l'hôte porte aussi une empreinte : si le registre ne la connaît pas, Docker dit si elle a été construite
  ici (Docker 29 et plus). Sinon, elle est « image introuvable », avec la commande de connexion : « Service non vérifié », dit une fois, pas une
  erreur à chaque vérification ;
- image épinglée : sa version est figée dans le fichier compose ;
- services listés dans `ignorer`.

**Images privées.** Une image privée n'est lisible que si dockbump est connecté à son registre. `init`, `add` et `edit` le proposent quand une
application que l'on commence à suivre en a besoin ; `check` et la page donnent la commande `sudo dockbump login REGISTRE`. Un registre fait la même
réponse pour une image privée et pour une image inexistante : seule la vérification qui suit la connexion les distingue.

- Rien n'est proposé pour une image construite sur le serveur (Docker 29 et plus le dit), ni pour une image absente du serveur dont le nom ne cite
  aucun registre.
- Choix proposés : reprendre une connexion déjà faite avec `docker login` par l'utilisateur qui a lancé `sudo`, ou par root (le nom du compte est affiché) ; saisir un compte et un
  jeton (saisie masquée) ; plus tard. Hors terminal, `login` lit le compte puis le jeton sur l'entrée standard, un par ligne, jamais en argument.
- La connexion est essayée aussitôt sur les images des applications suivies. Elle est refusée, et rien n'est enregistré, si elle ne donne accès à
  aucune image de plus (sauf pour renouveler le jeton du même compte) ou si elle en fait perdre une déjà lisible. dockbump, comme Docker, ne garde qu'un compte par registre.
- Elle est rangée dans le `config.json` de `DOCKER_CONFIG` (section « Fichiers de dockbump »), section `auths`, avec les droits `600`. Les commandes
  `docker` de dockbump l'utilisent aussi. C'est une copie : quand le jeton d'origine change, il faut relancer `login`.
- Un gestionnaire d'identifiants externe (`credsStore`, `credHelpers`) n'est pas appelé. S'il est réglé dans ce fichier, `login` n'y écrit rien.

**Bases de données.** Une base ne relit ses fichiers que dans la même série de versions ; passer à la suivante demande une migration, à
faire à la main. dockbump n'installe jamais autre chose que le tag du compose : une base est donc suivie quand ce tag fixe
sa série.

L'image est reconnue à son nom (une soixantaine de bases connues), sinon aux **ports qu'elle déclare** : un moteur garde le port de son
protocole quel que soit le nom de l'image (`5432` pour tout ce qui parle PostgreSQL). Un outil autour d'une base (sauvegarde, `pgbouncer`,
administration) n'en est pas une.

| Base | Suivie | Écartée |
|---|---|---|
| PostgreSQL et ses variantes (PostGIS, pgvector, TimescaleDB…) | `17`, `17.5`, `17-alpine`, `0.8.0-pg17` (avant la 10 : `9.6`) | `latest`, `alpine`, sans tag |
| Redis, Valkey, KeyDB, Dragonfly, Memcached, InfluxDB, Elasticsearch, OpenSearch, Neo4j, CouchDB, Couchbase, Solr, VictoriaMetrics, Firebird, Oracle | `8`, `7.4-alpine` | `alpine`, `latest` |
| MySQL, MariaDB, Percona, MongoDB, Cassandra, ClickHouse, CockroachDB, ArangoDB, Meilisearch, Qdrant et les autres | `8.4`, `11.4.7` : le deuxième nombre peut changer le format | `8`, `11`, `lts`, `latest` |
| SQL Server | `2022-latest` | `latest` |

Une base sous un nom inconnu, dont l'image ne déclare pas de port ou un port inhabituel, passe pour une application : laissez-la en `notify`.

- **Mode** : `auto` écrit pour l'application ne vaut pas pour ses bases, qui préviennent. Pour en installer une seule :
  `[application.service]` avec `mode = "auto"`, ou `edit`, « Services ».
- Le conteneur doit avoir été créé avec l'image que demande le compose. Sinon (par exemple `postgres:17` changé en `postgres:18` sans
  relancer), elle est écartée : ce changement se fait à la main.
- La plupart n'ont pas de releases sur GitHub : leurs nouvelles versions sont annoncées, mais pas leurs avis de sécurité.
- dockbump ne sauvegarde rien. Remettre l'ancienne version (`revert`) peut échouer si la nouvelle a déjà changé les fichiers, même dans la
  série (MySQL ne sait pas revenir en arrière) : gardez une sauvegarde récente.
- Un tag comme `17` peut changer de système de base (Debian 12 vers 13), et avec lui l'ordre de tri des textes : PostgreSQL le signale
  dans son journal et demande un `REINDEX`. Un tag qui fixe le système, `17-bookworm`, l'évite.

**Version par correspondance d'empreinte.** Pour un tag flottant (`latest`, `1`, `main`…), dockbump compare l'empreinte de
l'image (digest d'index) à celles des tags versionnés du même dépôt d'images : Docker Hub par son API de tags puis
confirmation par une requête `HEAD` sur le registre ; autres registres par l'API standard (tags de même forme et même
variante, du plus récent au plus ancien, 30 requêtes `HEAD` au plus). Aucune image téléchargée. Plusieurs versions au même
digest : la plus précise. Aucune correspondance : version illisible, jamais de version approchée. Mémoire dans l'état (30 jours ;
« aucune correspondance » retentée au plus une fois par jour ; une panne n'est pas mémorisée).

## Dépôt GitHub détecté

**Aucune connaissance écrite à la main** : le code ne contient aucun nom d'image ni de dépôt. Une image mal détectée se corrige
par `depot` dans le fichier. Candidats, dans l'ordre (5 au plus) : étiquette `org.opencontainers.image.source` puis
`org.label-schema.vcs-url` de l'image, nom `ghcr.io/propriétaire/nom`, liens GitHub de la description Docker Hub (les plus cités
d'abord, 3 au plus). GitHub tranche :

- **certain** : une release porte la version en cours (`v1.2.3` ou `1.2.3`), ou `depot` écrit à la main ; avis, notes et
  raccourci du délai ;
- **probable** : version illisible ou absente des releases (premier candidat qui publie des releases), ou plusieurs dépôts
  confirmés à la fois (ambigu : le premier est gardé, les autres cités) ; **alertes seulement, jamais d'accélération**. Si l'un d'eux
  porte le nom de l'image (`acme/agent` pour l'image `acme/agent`), il est retenu et **certain** : seulement entre dépôts d'un même
  propriétaire, et si l'image n'en désigne pas un autre dans ses étiquettes ;
- **aucun** : rien n'est lu ; `list` le dit.

Le nom retenu est celui que donne GitHub (renommage suivi). Résultat mémorisé par service et par image : refait à chaque nouvelle
image, sinon chaque semaine s'il est certain, chaque jour sinon. Chaque image a son heure, pour que tout ne soit pas revérifié en même temps.
Une panne n'est pas mémorisée ; GitHub injoignable ou limite de requêtes atteinte suspend la détection jusqu'à la vérification suivante. Un
dépôt détecté qui change donne une alerte unique « Dépôt GitHub changé ».

La recherche lit les 30 dernières releases de chaque candidat. Une version plus ancienne est demandée par son tag. Rien n'est demandé deux fois
pendant une vérification : ni pour plusieurs services du même dépôt, ni pour les notes de version, qui reprennent la liste déjà lue.

## Limite de GitHub

Sans jeton, GitHub accepte 60 requêtes par heure pour toute votre adresse internet. Chaque dépôt suivi en demande deux par lecture : ses failles et
ses notes de version. dockbump compte ses requêtes et se limite à 50 par heure ; le reste est pour ce qui partage votre adresse.

GitHub compte par heure pleine, à partir de la première requête. Si la vérification automatique part un peu trop tôt, elle attend la fin de cette
heure, cinq minutes au plus : ses lectures seraient sinon reportées d'une heure. Une commande lancée à la main n'attend jamais.

- **À l'installation** : la recherche des dépôts s'ajoute à la première lecture. Avec une trentaine de services, tout est lu en deux vérifications.
- **Jusqu'à 25 dépôts environ** : tout est relu chaque heure. Il n'y a rien à régler.
- **Au-delà** : dockbump étale les lectures d'une vérification à l'autre, celles qui attendent depuis le plus longtemps d'abord. `check` et une notification unique
  conseillent un intervalle, calculé d'après vos applications ; `init` le règle dès l'installation. Pour le régler : `sudo dockbump edit`,
  « Réglages communs », « Réglages avancés », « Lecture de GitHub ».

| Requêtes par lecture | Intervalle conseillé |
|---|---|
| 50 au plus | `1h` |
| 100 au plus | `2h` |
| 150 au plus | `3h` |
| 200 au plus | `4h` |
| au-delà | `6h`, `8h`, `12h` ou `1d` |

La recherche des nouvelles versions ne dépend pas de ce réglage : elle interroge le registre des images, toutes les heures. Les issues des plugins
Traefik en installation automatique ne sont jamais reportées, même au-delà de 50 requêtes : elles peuvent bloquer une installation. Avec un jeton
GitHub (`/etc/dockbump/github_token`), il n'y a ni étalement ni conseil.

Si GitHub refuse une requête ou ne répond plus, dockbump arrête de l'interroger pour cette vérification, garde ce qu'il a déjà lu, le dit en
une ligne et reprend à la vérification suivante.

## Comment la veille de sécurité décide

1. Pour chaque dépôt (`depot`, à défaut le dépôt détecté **certain**), dockbump lit `GET /repos/{dépôt}/security-advisories`
   (avis **publiés**, ETag, une requête par intervalle `lecture_github`). Un échec de l'API n'empêche jamais les mises à jour normales.
2. Il garde les avis récents (30 jours), non retirés, de sévérité ≥ `severite_min`.
3. Il lit la version de l'image **en cours** (voir « Détections »). Illisible → alerte.
4. Si cette version est dans une plage vulnérable de l'avis et qu'une image candidate existe, il lit la version de la candidate
   (tag ou empreinte confirmée sur le registre ; à défaut, téléchargement **sans exécution**). Si elle est **sortie** de toutes
   les plages : correctif confirmé. Sinon : alerte, délai normal.

   Une plage qui se contredit s'arrête à la version corrigée que l'avis donne : elle contient à la fois cette version
   corrigée et la plus haute release stable déjà lue du dépôt, alors que la version corrigée est déjà sortie (cas réel :
   « >= 0.9.0, <= 1.19.0 », corrigé en 0.20.0, pour un logiciel en 0.21.2). Dans tout autre désaccord (aucune release
   lue, version corrigée pas encore sortie, plage qui ne la contient pas), la plage écrite fait foi. La page web
   applique la même règle.

   Un avis qui donne une valeur par branche en une seule ligne est lu branche par branche (`X.Y`) : « <= 9.0.1 », corrigé en
   « 9.0.2, 8.1.6 », ne touche plus une 8.1.10 ; « <= 9.0.4, <= 8.1.8 » touche bien une 9.0.2. Une branche absente de la liste
   reste touchée jusqu'au correctif suivant. Une seule version corrigée illisible dans la liste, et la liste n'est pas lue.
5. Correctif confirmé, `securite = "rapide"` et mode `auto` → prêt après `delai_securite`, compté depuis la plus tardive de la
   première observation de l'image et de la publication de l'avis. Un avis tout frais n'est donc jamais instantané.
6. Une version « à jour mais vulnérable » déclenche une alerte, une seule fois : soit aucune image corrigée n'existe encore, soit le
   correctif est dans une version que le tag du compose ne donnera jamais (« 8 » pour une 9.0.9), et le message le dit.
7. Dépôt **probable** : l'alerte dit « à vérifier », et `check` la range dans « À vérifier ». Les failles sont peut-être celles
   d'un autre projet.

Aucune accélération ne repose sur une source « probable ».

## Vérification après mise à jour

Après le `up`, dockbump vérifie, **toutes les 5 s jusqu'à `attente_sante`** (180 s) ; seul l'état à la fin compte, si bien qu'un
démarrage lent ou une erreur passagère (Traefik pendant que CrowdSec démarre) ne fait pas conclure à l'échec :

- toujours : conteneur recréé **sous le même nom** (sinon échec immédiat : application relancée avec d'autres fichiers ou un autre nom de
  projet), en marche ;
- si l'image a une **sonde de santé** Docker : état `healthy` ;
- sinon, ses **ports TCP**, comparés à l'ancien conteneur relevé juste avant la mise à jour : chaque port qui répondait doit
  répondre, et un port qui répondait en HTTP sans erreur serveur ne doit pas répondre 5xx (un `GET /`, sans suivre de
  redirection, en-têtes seulement). Un port exposé mais muet avant n'est pas exigé. Réseau de l'hôte : sondé sur `127.0.0.1` ;
  réseau d'un autre conteneur ou aucune adresse : rien à sonder, dit dans le journal ;
- `verifier_url` s'il est écrit : le code doit être dans `codes_attendus`.

Le journal dit ce qui a été vérifié (« vérifié (ports 80, 443) », « vérifié (santé Docker) »…). Les journaux des conteneurs ne sont
jamais lus. Ces requêtes apparaissent dans les journaux d'accès des services.

## Journal et retour à la version précédente

**Journal.** L'état (`state.json`, clé `journal`, omise tant qu'elle est vide) garde une entrée par événement, 30 jours et 200 au
plus : `faite` (mise à jour appliquée et vérifiée), `echec`, `retour` (voir plus bas) et `hors-outil` (l'image en cours d'un service
a changé sans que dockbump y soit pour quelque chose, par exemple Watchtower ; dockbump retient pour cela l'image en cours de chaque
service, clé `seen_images`). Chaque entrée porte l'heure, le service, les versions avant et après, **l'identifiant et l'empreinte du
registre** de l'image quittée et de l'image installée, le conteneur et ce qui a été vérifié (ou la raison de l'échec, nettoyée et
bornée). Rien n'y est écrit en simulation.

**`revert SERVICE…`** remet la version d'avant la dernière mise à jour `faite` ou `echec` de ce service, avec **le même mécanisme
qu'une mise à jour** : l'image précédente est reprise par son identifiant si elle est encore sur le disque ; sinon (le nettoyage l'a
supprimée après le succès) elle est tirée **par l'empreinte gardée dans le journal, jamais par un tag** ; puis elle reprend
en local le tag du compose, `up` du seul service (mêmes options, mêmes fichiers) et la même vérification.

- Il demande confirmation (`application/service : 3.3.0 → 3.2.0`, une ligne d'avertissement : « si 3.3.0 a migré ses données, 3.2.0 peut ne
  pas les relire », puis `[o/N]`) ; `--yes` passe la question ; `--dry-run` n'exécute rien.
- **Refusé, sans rien modifier,** quand l'entrée a plus de 30 jours, quand l'image en cours n'est plus celle que cette mise à jour a
  installée (« l'image a changé depuis le JJ/MM »), quand le compose nomme une autre image, quand le service est en pause, que son
  conteneur est arrêté, ou que l'image précédente a disparu sans empreinte connue. Un échec qui n'a rien modifié (tirage impossible)
  n'a rien à annuler.
- **Groupes** : les services d'un groupe partagent leur référence d'image ; `revert` les prend tous (`revert a b`), jamais une partie.
  Un membre que la mise à jour n'a pas touché est laissé de côté.
- **Pas de réinstallation.** L'empreinte quittée est retenue comme « déjà tentée sans succès » : même en mode `auto`, elle n'est
  plus proposée ni appliquée ; une empreinte plus récente l'est. `now` peut toujours la forcer.
- **Un retour raté** (tirage refusé, vérification ratée) alerte et s'arrête, comme une mise à jour : rien d'autre n'est essayé.
- Il ne touche jamais aux volumes ni aux bases, ni à un autre service que ceux nommés. Tant que Watchtower suit le même service, il
  peut réinstaller la version quittée : le journal le montre en `hors-outil`.

## Notifications

Une vérification `run` (ou `now`) envoie **au plus UN message**, quel que soit le nombre d'applications suivies :

| Section | Contenu |
| --- | --- |
| 🚨 Échecs de mise à jour | un service ne repart pas : aucun retour arrière, images précédentes nommées |
| ⚠️ Failles de sécurité | correctif détecté, version vulnérable, cas ambigu ; avec le lien de la release qui cite l'avis |
| 📦 Nouvelles versions disponibles | **tableau** service / version (`1.39.0 → 1.39.1`), pour les services en mode `notify`, dès que la version est vue, une seule fois |
| ⬆️ Nouvelle version de dockbump | version plus récente de dockbump, une seule fois |
| 📝 Notes de version | releases plus récentes qui mentionnent un motif de sécurité (alertes seulement) : **une entrée par service**, avec les failles corrigées et le lien de la plus récente ; les signaux faibles viennent après |
| 🔌 Plugins Traefik | plugin plus récent que la version déclarée, version bloquée par un contrôle, installation refusée, issue apparue après une installation (une installation réussie est dans ✅, un échec dans 🚨, un retour dans ↩️) |
| ⚠️ Erreurs de vérification | registre injoignable, compose illisible, application introuvable… (une fois par erreur) |
| ✅ Mises à jour réussies | `application/service : version avant → version après` (à défaut, digest court) |
| ↩️ Retours à la version précédente | `application/service : retour à 3.2.0` (une ligne par service, après un `revert` réussi ; un retour raté est un 🚨 échec) |
| ℹ️ Informations | nouveau service suivi, service non vérifié, notes de version non lues |
| 📋 État des services | **tableau** service / état / détail, uniquement sur demande : `check [NOM…] --notify` |

Le niveau du message (✅ ℹ️ ⚠️ 🚨) est celui du pire événement. Rien de nouveau : **aucun message**. Le message est borné à environ
1 650 caractères sur Discord, 3 000 ailleurs : le plus important vient en premier, le reste est compté (« … N éléments ne sont
pas affichés ») et reste dans le journal. Un service en mode `manual` n'y figure jamais, sauf pour ses plugins s'ils ont leur mode à eux. Les mentions (`@everyone`…) sont neutralisées. `check` n'envoie jamais rien (sauf `--notify`). Si l'envoi échoue, les
alertes et les versions disponibles de ce message ne sont pas marquées comme signalées : la vérification suivante les renvoie. De même tant qu'aucune adresse n'est enregistrée :
tout part à la première vérification qui suit `set-webhook`.

**Vérification d'une sélection.** `check boutique immich/immich-server` ne vérifie que ces applications et services. Une sélection ne touche ni aux
compteurs de délai ni aux erreurs connues des autres services. `run NOM…` fait de même en appliquant ce qui est prêt.

## Veille des notes de version (alertes seulement)

Active pour tout service dont le dépôt est connu (`notes = false` pour l'éteindre). Elle ne fait **qu'alerter** : une note de
release est un texte écrit par un tiers, donc non fiable. Elle ne raccourcit jamais le délai, ne rend rien éligible, ne tire aucune
image.

1. Dépôt lu : `depot`, à défaut le dépôt détecté. dockbump lit `GET /repos/{dépôt}/releases`, avec les mêmes ETag, le même jeton et
   la même fréquence que les avis. La première lecture demande les 30 dernières releases ; ensuite les 10 dernières ; 30 de
   nouveau après 7 jours sans lecture complète. Si ces 30 releases dépassent 8 Mo (des notes très longues), dockbump lit les 10
   dernières. Un échec de l'API n'est jamais une erreur.
2. Version en cours : voir « Détections ». Illisible : **une seule information « Notes de version non lues »**, aucune note lue.
3. Sont considérées les releases **strictement plus récentes** que la version en cours. Brouillons, pré-versions (drapeau GitHub
   ou tag `-rc1`) et tags illisibles sont ignorés.
4. Motifs **forts** (mots entiers, insensibles à la casse, 64 premiers Kio de chaque note) : `CVE-AAAA-NNNN+`,
   `GHSA-xxxx-xxxx-xxxx`, `security fix(es)/update(s)/release(s)/patch(es)/advisory`, `vulnerab…`, `RCE`, `XSS`, `SSRF`, `CSRF`,
   `SQL injection`, `privilege escalation`, `auth… bypass`, `path traversal`. Alerte de niveau « avertissement ». Le mot
   **`security` seul** est un signal **faible** : alerte « info », regroupée (un message par service et par vérification).
5. `notes_ignorer = ["npm audit", …]` : expressions régulières (insensibles à la casse) ; un motif dont l'extrait correspond à
   l'une d'elles est écarté.
6. **Une alerte par (service, tag de release)**, mémorisée 120 jours : service, `version en cours → release`, points relevés, extrait
   nettoyé et borné, lien de la release (reconstruit par dockbump, jamais copié de la réponse).
7. **Avis et notes se complètent.** Une note qui cite un avis déjà suivi ne donne pas de second message : l'alerte de l'avis reçoit
   « Notes de version qui en parlent : … ». L'accélération reste décidée par l'**avis** seul.
8. `check` journalise ces alertes sans rien envoyer ni mémoriser ; `run` notifie.

Limites : la comparaison est numérique sur `X.Y[.Z]` ; une release d'une autre branche de maintenance plus récente que la vôtre est
signalée aussi. Absence d'alerte ≠ absence de faille.

## Ce que le tag ne prendra jamais (alertes seulement)

Pour un service dont le **dépôt est certain** (écrit dans la configuration, ou détecté au niveau certain) et dont les notes de
release sont lues, dockbump compare le tag du compose au flux de releases (stables seulement : ni brouillons, ni pré-versions) :

- **tag complet** (`v1.8.1`, `0.21.2-alpine`) : il ne bougera jamais ; une version stable plus récente est **à choisir à
  la main** dans le compose ; la page web donne le tag à écrire (voir « Tag à changer ») ;
- **tag `N` ou `X.Y`** : il suit sa branche ; une version **majeure** plus récente est signalée, car le tag ne la
  prendra pas ;
- tag flottant (`latest`, `main`…) : rien à dire.

Rien n'est tiré ni appliqué, aucune notification n'est envoyée, le délai n'est jamais touché ; sans dépôt certain, rien n'est dit.
La veille des plugins Traefik garde aussi, pour chaque plugin, sa version déclarée et s'il est **à jour** (version lisible,
releases lues, aucune plus récente) : un plugin qu'on n'a pas pu comparer n'est pas déclaré à jour.

## Plugins Traefik

Pour chaque conteneur Traefik d'une application suivie, dockbump trouve seul sa configuration statique (section « Détections ») et en
extrait `experimental.plugins` (YAML bloc ou TOML ; casse des clés ignorée, comme Traefik), ainsi que les plugins passés en
arguments `--experimental.plugins.*`. Le délai des images n'est pas touché.

Le mode est celui de la clé `plugins` de l'application (ou du service) Traefik, indépendant du `mode` de l'image. Absente : `notify`, ou
`manual` si le service l'est ; **jamais `auto` sans l'écrire** (un changement de version peut changer le format de configuration :
geoblock v1.2 a cassé ses routeurs).

| `plugins` | Effet |
|---|---|
| `notify` | prévient, évalue et montre les contrôles ; rien n'est installé |
| `auto` | installe la version visée quand tous les contrôles passent |
| `manual` | prévient seulement, sans évaluer les contrôles |

### Veille

1. Chaque `moduleName` `github.com/propriétaire/dépôt` est comparé aux releases GitHub du dépôt (même cache, mêmes ETag, même jeton).
   Les autres modules sont journalisés ; une version illisible donne une alerte « Plugin Traefik non vérifié » unique.
2. Seule la release stable strictement plus récente la plus haute est retenue ; si une release sautée cite un motif de sécurité
   fort, l'alerte le mentionne.
3. **Une alerte par (service, plugin, version en cours, dernière version)**, mémorisée 120 jours, avec le lien de la release et ce
   que dockbump en fera.
4. Un Traefik en pause ou arrêté ne déclenche rien. Les plugins déclarés par variables d'environnement ne sont pas lus.

### Contrôles avant installation

Pour chaque plugin en retard dont le mode n'est pas `manual`, la version la plus récente est « prête », « en attente », « bloquée »
ou « à la main », sur la page et dans le rapport :

1. Une version majeure (premier nombre qui change) reste à la main.
2. Une note de version sautée ou visée qui annonce une rupture (« breaking », encadrés `[!IMPORTANT]` ou `[!WARNING]`, « ⚠ »,
   « incompatible » ; pas « no breaking changes ») bloque.
3. Une version visée touchée par un avis connu bloque.
4. Délai : 3 jours après la publication de la version visée (`delai_securite` si elle corrige une faille de la version en
   place et que `securite = "rapide"`). Aucune requête réseau pendant le délai.
5. Issues GitHub du dépôt du plugin créées depuis la publication de la première version sautée : une issue ouverte bloque,
   sauf si elle est marquée demande, question ou documentation (étiquette `enhancement`, `feature`, `question`,
   `documentation`, `docs`, ou titre `[FEATURE]`, `Feature request`, `[Question]`, `[Docs]` ; une étiquette bug l'emporte) ;
   un bug (étiquette ou titre) fermé comme fait **après** la publication de la version visée bloque aussi (le correctif n'y
   est pas). Les pull requests, les issues fermées comme non prévues ou en double, et celles écartées par `ignore-issue` ne
   comptent pas. Une liste illisible, ou pleine (100), bloque.
6. Le catalogue de Traefik (`plugins.traefik.io`, requête HEAD) doit servir la version visée et la version en place de
   chaque plugin : Traefik les retélécharge toutes à chaque démarrage.
7. En `auto` seulement : l'API de Traefik doit répondre sur l'entrée locale du conteneur (`127.0.0.1:8080`, lue par
   `docker exec … wget`) ; seuls le nom, l'état et les erreurs des routeurs et middlewares sont lus.

Un blocage durable (rupture, faille, issue, version absente du catalogue, API) est signalé une fois par plugin, version et
raison ; une panne passagère (issues illisibles, catalogue injoignable) ne l'est pas. Un contrôle impossible à faire bloque
toujours : rien n'est installé sans lui.

`sudo dockbump ignore-issue propriétaire/dépôt#N` écarte une issue jugée sans gravité, pour toutes les versions (la commande est
donnée dans l'alerte et sur la page) ; `unignore-issue` annule. Seuls les dépôts des plugins suivis sont acceptés.

### Installation (`plugins = "auto"`)

Prérequis : l'API de Traefik sur `127.0.0.1:8080` dans le conteneur ([guide](DEPLOIEMENT.md#plugins-traefik-en-auto)), et le **dossier** de la
configuration statique monté dans le conteneur (un fichier monté seul est refusé : Traefik ne verrait pas le changement). Les plugins
passés en arguments ne sont pas installés : il n'y a pas de fichier à modifier.

Dans une vérification `run` seulement, après les images, **un plugin au plus par vérification**, dans la `fenetre` du service, et jamais juste après
(ou juste avant) une mise à jour automatique de l'image de Traefik :

1. les routeurs et middlewares sont relevés par l'API (« avant ») ;
2. la configuration est copiée dans `/var/lib/dockbump/plugins/`, puis la seule valeur `version` du plugin est changée (écriture
   atomique ; commentaires, propriétaire et droits gardés ; lien symbolique ou forme inhabituelle : refus, rien n'est modifié) ;
3. Traefik est redémarré (`docker compose restart`, quelques secondes de coupure) ;
4. toutes les 5 s jusqu'à `attente_sante` : conteneur en marche, tout routeur et middleware actif avant l'est encore, aucune erreur
   nouvelle, middlewares du plugin actifs.

Si la vérification échoue, la configuration d'avant est remise, Traefik redémarré et vérifié de nouveau. La version est notée en échec
et **n'est jamais réessayée** ; une version plus récente l'est. La vérification finit avec le code 1 et une alerte 🚨. Si le retour échoue
aussi, l'alerte est marquée URGENT et donne les deux commandes à lancer.

### Après l'installation

Pendant **7 jours**, les issues ouvertes depuis la publication de la version installée suivent les mêmes règles. Celle qui aurait
bloqué donne une alerte unique avec la commande pour revenir et celle pour l'ignorer. Rien n'est défait automatiquement.

`sudo dockbump revert traefik --plugin NOM` remet la version d'avant, par le même mécanisme (vérification comprise ; si Traefik ne
marche pas comme avant, la version installée est remise). Il demande confirmation (`--yes` la passe). La version quittée n'est plus
jamais installée automatiquement. Refusé, sans rien modifier, si dockbump n'a pas installé ce plugin dans les 30 derniers jours, si la version
déclarée a changé depuis, si le service est en pause, ou si le catalogue ne sert plus l'ancienne version.

L'état garde les opérations sur les plugins à part de celles des images : `plugin_journal` (30 jours, 200 au plus),
`plugin_failed` (versions en échec ou quittées, oubliées quand la version déclarée les atteint) et `ignored_issues`.

## Fichiers de dockbump

Aucun chemin n'est écrit dans la configuration. Sous systemd, l'unité fournit `ConfigurationDirectory=` et
`StateDirectory=` ; dockbump lit `$CONFIGURATION_DIRECTORY`, `$STATE_DIRECTORY`. Lancé à la main, il prend les emplacements équivalents :

| Fichier | Emplacement | Droits |
|---|---|---|
| choix | `/etc/dockbump/config.toml` | 644, root |
| URL de notification, format détecté | `/etc/dockbump/webhook`, `webhook.format` | 600 |
| jeton GitHub (facultatif : relève la limite de débit) | `/etc/dockbump/github_token` | 600 |
| état | `/var/lib/dockbump/state.json` | 600 (dossier 700) |
| copies de la configuration de Traefik avant chaque changement de plugin (10 par service) | `/var/lib/dockbump/plugins/` | 600 (dossier 700) |
| identifiants de registre (`DOCKER_CONFIG`) | `/var/lib/dockbump/docker/config.json` | 600 (dossier 700) |
| certificats de la page et leurs clés | `/var/cache/dockbump-page/certificat.pem`, `certificat-pq.pem` | 600 (dossier 700, utilisateur éphémère) |
| instantané de la page | `/var/lib/dockbump/page/page.json` | 644 (dossier 755) |
| verrou | `/var/lib/dockbump/lock` | — |
| dernière erreur de configuration annoncée | `/var/lib/dockbump/config-error` | 600 |

### Instantané de la page (`page/page.json`)

Chaque vérification **complète** (`check` ou `run`, pas `check NOM` limité à quelques services, pas `--dry-run`) écrit à sa fin ce
que la page web montrera : la réponse en tête de page, une ligne par application avec sa phrase et sa fiche, les
installations prévues, ce qui n'est pas suivi. Le fichier est remplacé de façon atomique. Tout y est déjà composé en
français ; les heures sont des secondes epoch UTC ; les liens sont construits par dockbump à partir d'identifiants validés
(`github.com/<dépôt>/releases/tag/<tag>`, avis et issues GitHub, `cve.org`), jamais recopiés d'un texte extérieur. Le champ
`schema` donne le numéro du format (7) ; il est défini dans `internal/page/page.go`.

- **Natures** (`kind`), de la plus pressante à la moins pressante : `fail` (échec d'une mise à jour ou d'un retour), `issue` (issue
  signalée depuis une installation), `grave` (faille grave ou critique), `sec` (autre faille), `new` (version à installer soi-même),
  `auto` (version que dockbump installera), `ask` (suivi incomplet, avec des failles à confirmer : le dépôt n'est pas certain), `part` (suivi
  incomplet), `hold` (en pause), `ok`. La nature d'une application est la plus pressante de celles de ses services et de ses plugins Traefik ;
  elle donne son groupe dans la page.
- **Service concerné** : quand les failles sont dans un seul service ou plugin, la ligne de l'application le nomme.
- **Installations prévues** : seulement ce que dockbump installera lui-même (`auto`), avec l'heure de la vérification qui l'installera,
  fenêtre horaire comprise. Un service ou un plugin qui n'est pas l'application elle-même est nommé. Pendant une vérification automatique,
  systemd ne donne pas l'heure de la suivante : dockbump la compte, une heure après le départ. Si vous avez changé l'horaire du minuteur,
  l'heure annoncée est celle où finit le délai. En `notify` ou `manual`, la ligne dit « disponible depuis … ». Si le minuteur ne fait que
  vérifier (`check`), rien n'est annoncé comme installé.
- **Commandes** : la page ne donne que celles qui réparent, débloquent ou complètent le suivi : revenir à la version d'avant, réessayer, lire le
  journal ou recréer le conteneur après un échec, ignorer une issue, ajouter un accès à un registre, indiquer un dépôt. Elles n'apparaissent
  que quand dockbump les accepterait, et un groupe est toujours nommé en entier. Pour installer, `sudo dockbump check` donne la commande ;
  mettre en pause et reprendre sont dans `dockbump help`.
- **Mise à jour faite** : dite pendant 24 h sur la ligne (« 8 failles corrigées » si elle en corrigeait), puis dans l'historique.
- **dockbump lui-même** : une ligne comme celle d'une application, seulement s'il y a une nouvelle version, un échec, ou une mise à
  jour automatique de moins de 24 h. Rien avec `maj_dockbump = "manual"`. Si GitHub ne répond pas, la version déjà vue reste affichée.
- **Plugins Traefik** : un plugin bloqué donne chaque raison, et chaque issue avec la commande pour l'ignorer ; un échec reste 24 h ;
  une issue trouvée par la surveillance est un problème, avec la commande pour revenir.
- **Failles** : celles qui touchent la version en cours (avis du dépôt sans filtre de date ni de gravité, identifiants cités
  par les notes des releases plus récentes, base globale de GitHub), rangées par version qui les corrige. Les mots soulignés d'une
  ligne (`flaws` sur le morceau de texte) ouvrent un volet avec toutes les failles de l'application, les plus graves d'abord ; la page garde
  donc sa taille quel que soit leur nombre. Dans la fiche, une seule se lit directement, plusieurs sont comptées par gravité et ouvrent le même
  volet. Les deux numéros d'une faille sont des liens : CVE vers `cve.org`, GHSA vers GitHub. « Corrigée » : la nouvelle version la corrige ;
  « Restante » : elle n'en annonce pas le correctif.
- **Tag** : le tag en place est toujours la première ligne de la fiche. Celui d'une application à jour se lit sur sa ligne, à côté de la version.
- **Tag à changer** : quand la nouvelle version demande un autre tag, la fiche montre l'ancien et le nouveau. Le nouveau a la même forme que
  l'actuel (`v1.8.1` → `v1.8.3`, `8` → `9`) et n'est montré que si le registre le connaît. Pour un tag de branche comme `9`, dockbump
  vérifie aussi quelle version il donne ; trop ancienne ou illisible, il n'est pas proposé.
- **« Revenir »** n'est proposé que si `revert` accepte aujourd'hui de le faire (mêmes contrôles, rien n'est modifié).
- **Peu de réseau en plus** : la page lit les releases déjà lues par la vérification. S'y ajoutent les failles citées par les notes
  sans avis du dépôt (base globale, au plus 40 par vérification, mémorisées) et, pour un tag à changer, quelques questions au
  registre, sans télécharger d'image.
- **Minuteur** : l'état du minuteur et l'heure de sa prochaine vérification, lus par dockbump à la fin de la vérification (voir « Page web »).
- **Jamais dedans** : URL de notification, jeton GitHub, environnement des conteneurs, sortie de `docker compose config`,
  contenu de la configuration.

## Page web (`dockbump page`)

Une page web en lecture seule. En tête, une réponse : tout est à jour, rien à faire, ou ce qu'il y a à faire. Tant que la limite de GitHub
retarde la première lecture des failles, elle dit « Première vérification en cours » et pour combien d'applications. Puis les applications par
groupe : **Problèmes**, **Sécurité**, **Nouvelles versions**, **Suivi incomplet**, **À jour**. Une ligne dit quoi et quand ; un toucher ouvre
la fiche (tag, failles, issues, notes, services, historique). « Installations prévues » a une ligne par vérification qui installera quelque
chose : l'heure, les applications, le temps restant ; au-delà de demain, une ligne par jour. Un bouclier rouge marque un correctif de
sécurité. Tout ce qu'elle affiche vient de dockbump, déjà composé (voir « Instantané de la page ») ; le navigateur ne
calcule que ce qui dépend de l'heure (décomptes, « il y a … », fuseau). `?theme=dark` ou `light` force le thème, `?ouvert=nom` ouvre une fiche.

**Un second processus, sans droit.** `dockbump page` ne lit ni la configuration, ni l'état, ni le journal, ne prend pas le
verrou, n'écrit que son certificat et ne lance aucune commande (pas même `systemctl` : sous un utilisateur éphémère, D-Bus refuse la connexion sur certains
serveurs, voir ci-dessous). L'unité `dockbump-page.service` le
lance sous un utilisateur éphémère (`DynamicUser=yes`), sans capacité, avec `/var/lib` vidé : seul `/var/lib/dockbump/page`
(l'instantané, en lecture seule) y est monté, le dossier d'état (700, état, identifiants du registre) reste invisible. Le trafic
est limité au bouclage et aux réseaux privés (`IPAddressDeny=any`, `IPAddressAllow=localhost 10.0.0.0/8 172.16.0.0/12
192.168.0.0/16`). La mémoire (64 Mo), les fils (64) et les connexions ouvertes (256 fichiers) sont plafonnés : une surcharge de la page
ne ralentit pas le serveur. `AF_NETLINK` est autorisé en plus de la liste de la spécification : Go lit par netlink les adresses de
l'interface pour trouver l'adresse d'écoute.

**Écoute.** L'adresse IPv4 privée de l'interface de la route par défaut (`/proc/net/route`), lue au démarrage, sur le port 8095
(`--port N` dans l'`ExecStart` de l'unité pour un autre), et `127.0.0.1` au même port pour l'ouvrir sur le serveur lui-même. dockbump refuse `0.0.0.0`, IPv6 et toute adresse publique. L'en-tête
`Host` doit être exactement « adresse:port », ou « localhost:port » (sinon 421, avec l'adresse à ouvrir : protection contre le
rebinding DNS) ; la page n'est donc pas joignable par un nom de domaine.

**HTTPS.** Sur le réseau, la page ne répond qu'en `https://` (TLS 1.3) : un appareil du réseau ne peut ni lire ni modifier ce qui passe, donc
pas changer une commande affichée. Aucune autorité publique ne signe de certificat pour une adresse privée : la page fabrique le sien,
valable 820 jours pour cette seule adresse, gardé dans `/var/cache/dockbump-page` (lisible par elle seule) et refait 30 jours avant
son échéance, ou si l'adresse change. Il ne peut pas en signer d'autres. À la première visite, chaque navigateur avertit et demande de
l'accepter ; les deux empreintes possibles sont dans le journal (`journalctl -u dockbump-page`). **Un nouvel avertissement plus tard, sans échéance
ni changement d'adresse, n'est pas normal** : comparer l'empreinte avant d'accepter. Sur le serveur lui-même, `http://localhost:8095/` reste en
clair : rien n'y passe par le réseau.

**Post-quantique.** L'échange de clés est hybride (X25519MLKEM768) avec tout navigateur récent : ce qui serait enregistré aujourd'hui ne pourra pas
être déchiffré plus tard. Le certificat existe en deux signatures : ML-DSA-65 pour les navigateurs qui l'annoncent, ECDSA P-384 pour les
autres. Un navigateur qui apprend ML-DSA lors d'une mise à jour change donc de certificat : il avertit une fois de plus, avec l'autre empreinte
du journal. Un appareil sans échange post-quantique passe par P-384 ; les courbes de 256 bits
seules (X25519, P-256) sont refusées, comme le recommandent la NSA et Mozilla depuis décembre 2026.

**Routes.** `GET /` (la page), `GET /app.js`, `GET /app.css` (embarqués dans le binaire : aucune ressource extérieure),
`GET /etat.json` (l'instantané, l'heure du serveur, et s'il y a lieu l'écran d'attente ou l'arrêt de dockbump ; jamais mis en cache). Toute autre route : 404 ; toute autre méthode que
GET et HEAD : 405. En-têtes : `Content-Security-Policy` qui ne laisse passer que la page elle-même (pas de script ni de style en
ligne), `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`. Les délais du serveur sont bornés. Le DOM est construit
sans `innerHTML` (un test le refuse) : un texte venu d'un avis ou d'une note de version reste du texte. Les liens sortants sont en
https seulement, avec `rel="noopener noreferrer"`.

**Le minuteur est lu par dockbump, pas par la page.** À la fin de chaque vérification complète, dockbump (en root) lit son minuteur
(`systemctl show dockbump.timer`, en lecture, 5 s au plus) et écrit dans l'instantané l'état et l'heure de la **prochaine vérification
prévue** (champ `timer`, absent si systemd ne répond pas : la page n'invente rien). La page n'a donc besoin d'aucun accès à systemd.
C'est un choix de l'essai sur le serveur : l'utilisateur éphémère de l'unité ne peut pas interroger systemd par D-Bus sur ce
serveur (le bus coupe la connexion de tout utilisateur absent de `/etc/passwd`, cause non élucidée).

**« dockbump ne tourne plus »** remplace la réponse en tête de page, avec une commande (`systemctl status
dockbump.timer dockbump.service`), quand l'heure de la prochaine vérification prévue est dépassée de plus de 30 minutes sans nouvel
instantané. La page ne distingue pas la cause (minuteur arrêté, service en échec avant d'écrire l'instantané, machine éteinte) : la
commande la montre. Sans heure prévue (minuteur arrêté ou illisible à la fin de la dernière vérification), c'est l'âge de l'instantané qui
décide : plus de 2 heures. Le dernier état connu reste affiché dessous, sans aucun décompte. Le code de sortie 1 d'une vérification est un
service en erreur, dit sur sa ligne.

**Rien à montrer** : « Vérification en cours » (la première dure une minute ou deux ; la page se remplit alors toute seule), « Aucune vérification enregistrée », « Dernière vérification illisible », « dockbump a changé de version » (instantané
d'avant la mise à jour : la prochaine vérification le remplace) et « Page à redémarrer » (dockbump a été mis à jour, pas ce processus) ont
chacun leur commande.

**Rafraîchissement.** La page relit `/etat.json` toutes les minutes et au retour sur l'onglet, sans rien refermer. Après deux essais manqués
(10 s d'attente au plus chacun), un bandeau « Page déconnectée » le dit et l'essai suivant vient 5 s plus tard.

**Le point « nouveau »** se calcule dans le navigateur : la signature de chaque application est comparée à celle de la visite
précédente, gardée dans le `localStorage` de ce navigateur. Rien n'est gardé côté serveur.

**Activation** (jamais sans votre accord) : `init` la propose ; `init` ou `migrate` écrit l'unité et crée `/var/lib/dockbump/page` (755) ; à la main :
`sudo systemctl enable --now dockbump-page.service`. Arrêt complet : `sudo systemctl disable --now dockbump-page.service`
(aucun effet sur les vérifications). La page montre la dernière vérification **complète** : tant qu'aucune n'a eu lieu depuis l'installation,
elle dit « Aucune vérification enregistrée ».

**Limite acceptée** : pas d'authentification. Tout appareil du réseau local, ou relié par WireGuard, voit la liste des applications,
leurs versions et les failles connues. La page ne donne pas l'adresse des applications.

## Modèle de menace, en bref

- **Aucun droit Docker pour un conteneur.** Ni socket-proxy, ni liste de montages à maintenir. dockbump s'exécute en root
  (`systemd`, durci) et n'ouvre aucun port ; la page web, facultative, est un autre processus sans droit (voir plus haut).
- **Pas de shell.** Toutes les commandes sont des listes d'arguments ; une valeur de configuration ne devient jamais une commande.
- **L'emplacement d'une application vient des étiquettes Docker.** Un compte capable de lancer des conteneurs pourrait les falsifier, mais
  ce compte est déjà équivalent à root : pas de nouveau risque.
- **Entrées extérieures traitées comme non fiables** : étiquettes, descriptions Docker Hub, réponses de GitHub et des registres,
  résumés d'avis et notes de version sont validés (forme d'un dépôt, d'une version, d'un digest), nettoyés et bornés ; jamais
  d'accélération depuis une note ou une source « probable » ; mentions Discord désactivées.
- **Secrets** : URL du webhook, jeton GitHub et identifiants du registre sont lus dans des fichiers `600`, jamais journalisés.
  L'environnement des conteneurs n'est jamais lu ; `docker compose config` (qui le contient) et les arguments de Traefik ne sont
  jamais journalisés.
- **API de Traefik** (plugins en `auto`) : sans mot de passe, mais sur `127.0.0.1` dans le conteneur seulement. dockbump ne garde que
  le nom, l'état et les erreurs des routeurs et middlewares, et ne journalise jamais le texte de ces erreurs. La copie de la
  configuration de Traefik peut contenir des secrets : 600, dossier 700.
- **Mise à jour de dockbump en `auto`** : le programme tourne en root, donc publier une release malveillante sur son dépôt GitHub, c'est
  devenir root sur les serveurs qui sont en `auto`. Le délai laisse le temps de la retirer, il ne supprime pas ce risque. C'est
  pourquoi `auto` n'est jamais le défaut.
- **Ce que dockbump ne protège pas** : une image compromise publiée par l'éditeur *et* restée inchangée pendant le délai ; une mise
  en production par un compte root compromis. Le délai réduit le premier risque, il ne le supprime pas.

## Limites connues

- **Projet jeune.** La mise à jour, l'échec et `revert` ont été essayés avec un vrai Docker (29.10, applications d'essai à un et deux fichiers
  compose), le reste des cas avec un faux `docker`. Commencez par `check`, puis par une application sans importance
  ([guide](DEPLOIEMENT.md#essayer-sur-une-application-sans-importance)).
- Pas de retour arrière automatique pour les images (`revert` le fait à la demande) : après un échec, le service reste dans l'état où il est (éventuellement arrêté ou en boucle)
  jusqu'à votre intervention. Surveillez les alertes « Échec ».
- Le digest comparé est celui de l'index du tag ; si `check` annonce « nouvelle image » pour **tous** les services dès la
  première fois, la comparaison ne correspond pas à votre moteur : s'arrêter et ouvrir une issue.
- Le nettoyage ne supprime que l'image remplacée. Une image téléchargée seulement pour lire sa version puis jamais appliquée reste
  sur le disque : `docker image prune` à la main de temps en temps.
- La veille de sécurité ne couvre que les projets qui publient leurs avis sur GitHub.
- Docker Hub : lire un manifeste peut compter dans les limites anonymes. `regctl` n'utilise que des requêtes `HEAD`.
- L'installation d'un plugin Traefik n'a été exercée qu'avec un faux `docker`. La vérification compare l'état des routeurs et
  middlewares, pas le comportement du plugin : un plugin qui se charge mais filtre mal n'est pas détecté.
- Hors périmètre : Podman ; plugins Traefik déclarés par variables d'environnement, plugins locaux (`localPlugins`).

## Tests et qualité

```sh
go vet ./... && go test -race -count=1 ./...
```

Les tests unitaires couvrent chaque paquet. Les tests de **bout en bout** (`e2e/`) lancent le **vrai binaire** en sous-processus,
avec un faux exécutable `docker` (`testdata/fakedocker`) placé dans le `PATH` et de vrais serveurs HTTP locaux (registre, avis,
releases, webhook). Aucun test n'appelle un vrai Docker, GitHub, registre ou Discord. La CI vérifie aussi le formatage (`gofmt`),
le lint (`golangci-lint`), les failles connues (`govulncheck`), compile pour linux amd64 et arm64 et fait un fuzz court du lecteur TOML.

**Tests de mutation manuels.** Toute fonctionnalité qui peut accélérer ou appliquer une mise à jour a un test qui échoue quand on la
casse : le défaut est introduit à la main pour vérifier que la suite le voit. Ils ne sont pas rejoués par la CI.

Contribuer : [CONTRIBUTING.md](../CONTRIBUTING.md). Licence : [MIT](../LICENSE).
