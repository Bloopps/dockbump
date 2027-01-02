# Journal des versions

Le format suit [Keep a Changelog](https://keepachangelog.com/fr/1.1.0/), les numéros suivent le
[versionnage sémantique](https://semver.org/lang/fr/). Avant la version 1.0, une version mineure peut changer la configuration.

## Non publié

### Ajouté

- Bases de données : elles sont maintenant suivies quand leur version est écrite dans le compose (`postgres:17`, `mysql:8.4`, `redis:8`…), donc
  sans jamais changer de version majeure. Dans une pile déjà suivie, elles commencent à être annoncées. Elles ne s'installent seules que si
  vous le choisissez pour elles : `auto` sur l'application ne suffit pas. Avec `latest` ou sans tag, elles restent écartées.
- Beaucoup plus de bases sont reconnues (InfluxDB, Elasticsearch, ClickHouse, Neo4j, SQL Server…), et celles au nom inconnu le sont par le
  port que déclare leur image.
- Page web : quand une nouvelle version demande de changer le tag, la fiche montre l'ancien et le nouveau (`v1.8.1` → `v1.8.3`). Le
  nouveau n'est proposé que si le registre le connaît.
- Réglage `lecture_github` : l'intervalle entre deux lectures des failles et des notes de version sur GitHub, `1h` par défaut. Si vos applications
  demandent plus de requêtes que GitHub n'en accepte, `check` et une notification unique conseillent un intervalle, `edit` l'affiche à côté du
  réglage, et `init` le règle dès l'installation.
- Images privées : `init` les reconnaît avant la première question, les signale dans la liste des applications et propose de se connecter à leur
  registre. `add` et `edit` font de même quand on commence à suivre une application. Si le serveur est déjà connecté avec `docker login`, dockbump
  propose de reprendre cette connexion et affiche le nom du compte. Elle n'est enregistrée que si les images sont vraiment lisibles.
- Commande `sudo dockbump login REGISTRE`, pour se connecter plus tard ou remplacer un jeton expiré. `check` et la page web la donnent à la place de
  la longue commande `docker login`.

### Changé

- dockbump se limite à 50 requêtes par heure à GitHub sans jeton (GitHub en accepte 60). Avec beaucoup d'applications, il étale ses
  lectures d'une vérification à l'autre. Tant que la première lecture n'est pas finie, la page web titre « Première
  vérification en cours » au lieu de « Tout est à jour », et dit pour combien d'applications les failles n'ont pas encore été lues.
- Recherche du dépôt GitHub de chaque application : plus de deux fois moins de requêtes. Une seule lecture sert à tous les services du même dépôt
  et aux notes de version. Après l'installation, les dépôts sont revérifiés un par un au fil de la semaine, et non plus tous à la même heure.
- La vérification automatique garde le même décalage d'une heure à l'autre. Avant, il changeait à chaque fois : deux vérifications pouvaient tomber
  dans la même heure de GitHub et dépasser sa limite. Pour l'appliquer à une installation existante : `sudo dockbump migrate`. Si elle part
  quand même un peu trop tôt, elle attend la fin de cette heure, cinq minutes au plus.
- Les proxys d'accès à Docker (`socket-proxy`) sont suivis comme toute application, et `init` les propose. Avant, ils étaient écartés d'office : ni leurs
  nouvelles versions ni leurs failles n'étaient annoncées. Dans une application déjà suivie, ils prennent son mode, y compris `auto`.
- Une base jusqu'ici prise pour une application (InfluxDB, Elasticsearch, pgvector…) n'est plus installée automatiquement avec elle : elle
  prévient, ou elle est écartée si son tag ne fixe pas sa version.
- `init` refait : trois questions, les applications à suivre, le traitement des nouvelles versions et la façon de vous prévenir. D'autres s'ajoutent
  selon vos réponses, et le total s'ajuste. On répond avec les flèches et Entrée, puis viennent un récapitulatif et un seul accord. Rien n'est écrit
  ni installé avant. Le délai n'est demandé que si vous choisissez l'installation automatique, et la vérification
  toutes les heures est activée avec le reste. Pour observer seulement, sans message : `sudo dockbump init --passage check`.
- `init`, « Choisir pour chaque application » : la liste ne reprend que les applications choisies. Espace passe de « Prévenir » à « Installer », et le
  récapitulatif donne le délai de chacune. Pour ignorer une application, il suffit de la décocher dans la première liste.
- `init` : Échap revient à la question précédente, jusqu'à la première. Vos réponses sont proposées d'avance, et une réponse abandonnée ne laisse
  rien dans les réglages. Avant, il fallait quitter et tout recommencer.
- `init` accepte n'importe quel délai avant l'installation automatique : 1, 3, 7 ou 14 jours, ou « Autre délai », en heures, en jours ou en
  semaines, pour toutes les applications ou pour une seule (touche `d`). Il se règle avec les flèches, sans format à connaître, dans `edit` aussi.
- `init` demande à quel moment installer, si vous choisissez l'installation automatique : à toute heure, la nuit, ou « Autre plage », dont
  l'heure de début et celle de fin se règlent avec les flèches, dans `edit` aussi. La question montre l'heure du serveur.
- `init` rappelle que le correctif d'une faille grave ou critique attend seulement 6 heures avant de s'installer, et non le délai choisi.
- `init` avertit dans le récapitulatif, avant l'accord, si ni les notifications ni la page web ne sont configurées.
- `init` ne signale plus Watchtower que si une application s'installe automatiquement, et donne les commandes pour l'arrêter durablement. Avec
  `docker stop` seul, il pouvait redémarrer avec le serveur.
- `init` vérifie que systemd est en marche avant de poser ses questions. Avant, l'installation échouait en cours de route et laissait des fichiers.
- `init` rassemble par raison les applications qui ne peuvent pas être suivies, et donne le chemin des fichiers compose absents. S'il n'y en a aucune à
  suivre, il donne les raisons et s'arrête.
- `init` : sans accès à Internet, l'attente est annoncée et deux fois plus courte.
- Une notification qui n'a pas pu partir dit pourquoi en clair (« refusé par le serveur (HTTP 404) ») au lieu de `HTTPError`. Dans `init`, une
  adresse gardée malgré l'échec du message de test est signalée jusqu'à la fin, au lieu d'être annoncée comme configurée.
- `init` hors terminal (réponses envoyées par un tube) : l'ordre des questions a changé, et on répond par numéro. `--yes` ne change pas.
- Nouvel habillage dans le terminal pour `init`, `check`, `run`, `edit` et `uninstall` : des cadres, l'avancement des questions, la ligne choisie
  surlignée, les touches utiles en bas, et des couleurs plus douces. `NO_COLOR` retire les couleurs et garde les cadres. Hors terminal (tube,
  journal), rien ne change.
- `init` : dès la première question, → ouvre une application de plusieurs services pour en laisser de côté.
- `init` au terminal : une question répondue tient en une ligne, et l'accord final se donne sous le récapitulatif.
- Aide refaite : `dockbump help` montre les commandes de tous les jours, `help --all` toutes les commandes, et `help COMMANDE` (ou `COMMANDE --help`)
  le détail et les options d'une seule.
- Textes de `init`, `edit`, `add` et `delete` réécrits : des phrases courtes et les mêmes mots partout. Les trois modes s'appellent « Prévenir »,
  « Installer automatiquement » et « Ignorer » ; dans le fichier de réglages, ils restent `notify`, `auto` et `manual`. `add` et `delete` disent
  en une phrase ce qui change au lieu de montrer les lignes du fichier.
- `list` tient en une ligne par application. `list --details` montre chaque service, son image et son dépôt GitHub ; `list --all` ajoute les
  applications non suivies. `list --json` ne change pas.
- Textes de `check`, `now`, `hold`, `revert`, `validate`, `update`, `migrate`, `uninstall` et `init --check` réécrits. En simulation (`--dry-run`),
  ils disent clairement que rien n'a été modifié. `notify-test` renvoie maintenant une erreur quand le message n'est pas parti.
- Notifications réécrites : une faille de sécurité, une nouvelle version ou un échec se lit en une phrase, suivie de la commande utile. La page web et la
  documentation emploient les mêmes mots que les commandes : application, vérification, non suivi, « Prévenir », « Installer automatiquement », « Ignorer ».
  Dans le journal, le préfixe `écartés d'office :` devient `non suivis :`.
- Messages d'erreur refaits, tous de la même forme : ce qui s'est passé, puis la commande qui corrige. Une faute de frappe dans une commande, une
  option, un réglage ou un nom d'application propose le nom le plus proche au lieu d'une longue liste.
- Page web : « Non suivis » devient une section comme les autres, avec le nom de chaque application ou service puis la raison. Les réglages
  restent seuls en bas de page.
- Page web : les services d'une application tiennent en une ligne chacun, décalée sous son nom, et le détail s'ouvre au toucher. Le tag d'une application à jour se lit à
  côté de sa version, sans ouvrir de fiche.
- Page web : les commandes pour installer, mettre en pause et reprendre n'y sont plus (`sudo dockbump check` donne celle pour installer). Celles qui
  réparent, débloquent ou complètent le suivi restent, en une simple ligne au lieu d'un grand cadre. Il n'y a plus de bouton « copier » : un clic
  sélectionne toute la commande.
- Page web : toucher « 5 failles graves » sur la ligne d'une application ouvre un volet avec toutes ses failles, les plus graves d'abord. Les
  deux numéros de chaque faille, CVE et GHSA, sont des liens. La page garde sa taille, même avec 40 failles.
- Page web : la fiche sépare les failles « Corrigées » par la nouvelle version et les « Restantes ». S'il n'y en a qu'une, elle se lit
  directement dans la fiche.
- Page web, plus facile à lire : le tag est toujours la première ligne d'une fiche. Le texte est un peu plus grand sur un grand écran, et une
  commande n'est plus coupée au milieu d'un mot.
- Page web : quand un seul service d'une application a des failles, la ligne le nomme (« Corrige 5 failles graves dans redis »). Dans « Suivi
  incomplet », les applications qui ont des failles à confirmer passent en premier, en orange ; les autres sont en gris.
- Page web : « Installations prévues » devient une liste. Chaque vérification qui installera quelque chose y a sa ligne : l'heure, les applications et
  le temps restant. Un bouclier rouge marque un correctif de sécurité. Avant, les points d'un axe de 24 heures pouvaient se cacher l'un l'autre, et
  rien ne les reliait aux noms.
- Le délai avant une installation automatique se compte d'une vérification à l'autre : avec 5 heures, une version vue à 2 h 12 s'installe à 7 h 12.
  Avant, il manquait parfois quelques secondes, et l'installation attendait une heure de plus.
- « Étiquette » devient « tag » quand il s'agit du tag d'une image, dans la page, les commandes, les notifications et la documentation.
- `uninstall` demande maintenant s'il faut tout supprimer ou garder les réglages et l'historique. « Annuler » est choisi d'avance. Avant, il
  fallait connaître l'option `--keep-data`, qui existe toujours. Avec `--yes` ou hors terminal, rien ne change.
- `uninstall` supprime aussi les anciennes copies du programme (`/usr/local/sbin/dockbump.bak-…`), après les avoir montrées dans sa liste.
- Au terminal, les adresses affichées sont de vrais liens : un clic, ou Ctrl + clic selon le terminal, les ouvre.
- Au terminal, toutes les commandes écrivent dans la même colonne : les messages « ✓ », « ✗ » et « ⚠ », les questions et les cadres sont alignés.
- `check` lancé pendant une autre vérification attend qu'elle finisse, puis vérifie. Avant, il s'arrêtait sur « rien à faire ».

### Corrigé

- Avec Docker 29, une image construite sur le serveur pouvait être prise pour une image privée : `check` et la page web conseillaient de se connecter
  à Docker Hub. Elle est maintenant rangée dans « Non suivis ».
- Page web : pendant la toute première vérification, elle dit « Vérification en cours » et se remplit toute seule en quelques secondes. Avant, elle
  disait « Aucun passage enregistré » et proposait d'en lancer un.
- Page web : quand la nouvelle version d'un plugin Traefik ne corrigeait pas une de ses failles, la ligne de Traefik ne disait rien. Elle le dit
  maintenant.
- Page web : quand seules les notes d'une version annonçaient un correctif, une autre faille connue pouvait passer pour corrigée. Elle est
  maintenant marquée « Restante ».
- Page web : l'heure annoncée d'une installation est celle de la vérification qui la fera. Avant, c'était la fin du délai, et l'installation arrivait
  jusqu'à une heure plus tard.
- Page web : quand seul un service d'une application s'installe, « Installations prévues » le nomme. Avant, toute l'application semblait concernée.
- Page web et `check` : avec `securite = "alerte"`, ou quand le dépôt GitHub n'est pas confirmé, le correctif d'une faille grave était annoncé au bout
  de 6 heures alors qu'il attend le délai normal.
- Failles : un avis qui couvre plusieurs branches (« 9.0.2, 8.1.6, 8.0.7 ») est lu branche par branche. Avant, la page pouvait garder comme
  « Restante » une faille déjà corrigée dans votre version. À l'inverse, une version touchée pouvait ne pas être signalée quand l'avis
  donnait une limite par branche (« <= 9.0.4, <= 8.1.8 »).
- `check` et notifications : quand le correctif existe dans une version que votre tag ne donnera jamais, ils le disent et donnent cette version.
  Avant, ils disaient qu'aucune image corrigée n'était disponible.
- `check` et notifications : quand le dépôt GitHub d'une application n'est pas confirmé, ses failles sont annoncées « à vérifier », et non plus
  comme certaines.
- Dépôt GitHub : quand deux dépôts d'un même propriétaire ont publié la version installée (un agent et son serveur, par exemple), celui qui
  porte le nom de l'image est choisi. Avant, dockbump vous demandait de choisir et montrait les failles de l'autre.
- Dépôt GitHub : les images jointes et les liens de parrainage d'une description Docker Hub ne sont plus pris pour des dépôts.
- Notes de version : quand elles sont très longues, dockbump lit les dix dernières. Avant, il croyait que GitHub ne répondait plus.
- Limite de GitHub atteinte : `check` le dit en une seule ligne, au lieu d'une par dépôt. La lecture est vraiment reprise à la vérification suivante ;
  avant, elle pouvait attendre une heure de plus. Un dépôt qui refuse l'accès n'empêche plus de lire les autres.
- `edit` : l'explication d'un réglage avancé n'est plus écrite deux fois.
- `edit` : un changement est marqué d'un « ● » avec l'ancienne valeur, et une ligne rappelle dans tous les écrans qu'il n'est pas enregistré. Avant, on
  pouvait croire que revenir en arrière avec Échap l'avait enregistré. En quittant, on peut aussi enregistrer directement avec `s`.
- `edit` et `init` : le délai et les heures d'installation ne s'affichent que pour les applications installées automatiquement. Ailleurs, ils n'ont aucun
  effet et prêtaient à confusion.
- `edit` : la ligne « Toutes les applications » s'appelle « Réglages communs », comme dans le reste du menu.

## 0.2.1 (23/12/2026)

### Ajouté

- La page de suivi montre les nouvelles versions de dockbump lui-même : disponible (avec la commande), installation prévue, échec, ou
  mise à jour faite.
- `init` demande l'adresse des alertes (Entrée : plus tard) et propose de vérifier toutes les heures : plus rien à taper ensuite. `--yes` ne
  pose pas ces questions et n'active rien.
- `init` propose d'activer la page de suivi et donne son adresse. Relancé, il repose les questions laissées pour plus tard.
- `init` signale un Watchtower en marche : deux outils ne doivent pas mettre à jour les mêmes conteneurs.

### Corrigé

- Page de suivi : point parasite entre les noms des applications à jour.

### Changé

- `uninstall` prévient que le programme lui-même est supprimé et comment le réinstaller, cite le certificat de la page dans son aperçu, et sa
  question dit si les réglages sont gardés.
- Le fichier à télécharger s'appelle `dockbump` (`dockbump-arm64` pour une machine ARM). La 0.2.0 cherche l'ancien nom : pour la
  quitter, `sudo dockbump uninstall --keep-data` puis l'installation du README, une seule fois.
- README en français par défaut (anglais dans `README.en.md`), réécrit plus court et plus simple ; installation en deux étapes, guide raccourci.

## 0.2.0 (23/12/2026)

Première version sous le nom **dockbump** (avant : docker-update). Le passage depuis l'ancien nom est décrit dans
[`docs/REFERENCE.md`](docs/REFERENCE.md#depuis-docker-update).

### Ajouté

- Configuration réduite à des choix : piles, services, ordre, dépôts GitHub, versions et configuration de Traefik sont détectés.
- `edit` : un menu pour changer tous les réglages. `init` propose les piles trouvées dans une liste à cocher.
- `revert` : revenir à la version d'avant la dernière mise à jour.
- Page de suivi facultative : lecture seule, réseau local, https, sans aucun droit.
- Plugins Traefik : veille, et installation automatique si elle est demandée, avec contrôles, vérification et retour arrière.
- Vérification après mise à jour par la santé Docker et les ports, sans rien à configurer.
- `maj_dockbump` : dockbump annonce ses propres nouvelles versions ; en `"auto"`, il installe seul les corrections, après le délai.
- `uninstall` : retire tout ce que l'outil a installé, après en avoir montré la liste ; `--keep-data` garde les réglages et l'historique.
- Attestation d'origine des binaires publiés.

### Corrigé

- `init` sur des réglages déjà présents mais sans unités `systemd` (réinstallation, passage depuis docker-update) reprend ces réglages et
  dit ce qui reste à faire, au lieu de s'arrêter sur « rien n'est changé ».

### Changé

- `update` essaie le programme téléchargé avant de remplacer l'ancien, et relance la page de suivi.
- Unités `systemd` en version 4 : `migrate` les met à jour.
- La commande, les dossiers (`/etc`, `/var/lib`) et les unités `systemd` s'appellent `dockbump`.
- `updates.toml` devient `config.toml` ; `init` reprend l'ancien fichier et le montre avant d'écrire.
- En mode `notify`, une nouvelle version est annoncée tout de suite ; le délai ne joue plus qu'en `auto`.

## 0.1.1 et 0.1.0 (19/10/2026)

Premières versions, sous le nom docker-update.
