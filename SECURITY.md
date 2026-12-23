# Security policy

dockbump runs as root on Docker hosts, so security reports are taken seriously.

**Please do not open a public issue.** Report the problem privately: on GitHub, **Security** tab → **Report a vulnerability**
([direct link](https://github.com/Bloopps/dockbump/security/advisories/new)). Include the version (`dockbump version`), what an
attacker can do, and the steps to reproduce. Never include a webhook URL, a token or your real configuration.

Only the [latest release](https://github.com/Bloopps/dockbump/releases/latest) receives security fixes. This is a project
maintained in spare time: there is no guaranteed response time.

The threat model (what the tool protects against, and what it does not) is in
[`docs/REFERENCE.md`](docs/REFERENCE.md#modèle-de-menace-en-bref) (in French).

## En français

dockbump tourne en root sur des hôtes Docker : les signalements de sécurité sont pris au sérieux.

**N'ouvrez pas d'issue publique.** Signalez le problème en privé, sur GitHub : onglet **Security** → **Report a vulnerability**
([lien direct](https://github.com/Bloopps/dockbump/security/advisories/new)). Donnez la version (`dockbump version`), ce qu'un
attaquant peut faire et comment le reproduire. Jamais d'URL de webhook, de jeton ni de vraie configuration.

Seule la [dernière version](https://github.com/Bloopps/dockbump/releases/latest) reçoit les correctifs. Le projet est maintenu
sur du temps libre : aucun délai de réponse n'est garanti.
