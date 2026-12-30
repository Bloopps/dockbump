<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/logo-sombre.svg">
    <img src="docs/logo/logo-clair.svg" alt="dockbump" height="72">
  </picture>
</h1>

<p align="center">
  Your <strong>Docker Compose</strong> applications up to date, without bad surprises.<br>
  <a href="README.md">Français</a> · <strong>English</strong>
</p>

<p align="center">
  <a href="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/Bloopps/dockbump/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/Bloopps/dockbump"></a>
  <a href="LICENSE"><img alt="MIT license" src="https://img.shields.io/github/license/Bloopps/dockbump"></a>
</p>

dockbump watches the Docker applications on your server and tells you when a new version is out. You install it with one command, or let
dockbump do it after a few days, once the first bugs have been fixed.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/page-sombre.png">
    <img src="docs/images/page-claire.png" alt="The status page: two applications to update, one of them for security, and four up to date" width="640">
  </picture>
</p>

> [!NOTE]
> The program, its messages and the detailed documentation are **in French**. This page is the only one in English for now.

## What it does

- **It tells you** on Discord, ntfy or another webhook. Nothing is installed without your consent.
- **It spots vulnerabilities** published on GitHub: if your version has one, it says so, with the version that fixes it.
- **It checks after every update** that the application still works. If not, it alerts you.
- **It goes back** with one command, if you do not like the new version.
- **It finds everything by itself**, your applications and their settings: no label to add to your compose files.

It is a single program, installed on the server. It does not run in a container.

## Installation

You need a Linux server with `systemd`, and Docker with its `compose` and `buildx` plugins.

```sh
sudo curl -fsSL -o /usr/local/sbin/dockbump https://github.com/Bloopps/dockbump/releases/latest/download/dockbump
sudo chmod +x /usr/local/sbin/dockbump
sudo dockbump init
```

`init` asks you three questions: the applications to follow, how to handle new versions, and how to notify you (with a message, on a status
page, or both). It shows a summary before installing, and updates nothing. Notifications and the page can be set up later: run
`sudo dockbump init` again. If an application you chose uses private images, it also offers to log in to their registry.

> [!IMPORTANT]
> If another tool already updates your containers, stop it: two tools must not manage the same applications.

Every question is explained in the [installation guide](docs/DEPLOIEMENT.md) (in French).

## Use

| To | Command |
| --- | --- |
| see what has an update | `sudo dockbump check` |
| update the "blog" application | `sudo dockbump now blog --yes` |
| put back the previous version of the "web" service of "blog" | `sudo dockbump revert blog/web` |
| pause, then resume | `sudo dockbump hold blog`, `sudo dockbump unhold blog` |
| change the settings, in a menu | `sudo dockbump edit` |

## Notify me or install automatically

At first, every application is in "Prévenir" (notify me) mode. With `sudo dockbump edit`, you choose for each one:

| Mode | New version | Fix for a serious vulnerability |
| --- | --- | --- |
| **Prévenir** (notify me) | a message, you install | a message, you install |
| **Installer automatiquement** (install automatically) | installed after 3 days | installed after 6 hours |
| **Ignorer** (ignore) | nothing | nothing |

The 3 days can be changed, and you can limit installations to certain hours, at night for example.

## Good to know

- **Back up your data.** dockbump updates applications, it does not back anything up. If the new version converted its database, the old one
  may refuse to start.
- **A failed update is not undone by itself.** You get a notification, and `revert` puts the old version back.
- **A database never moves to another major version**: dockbump follows it only if its version is written in the compose file
  (`postgres:17`, not `postgres:latest`). It notifies you, and installs on its own only if you choose so for that database.
- **Not followed**: images built on your server and images pinned by digest (`@sha256:…`).
- **The status page has no password.** It is optional and cannot change anything, but your whole local network can see it.
- Podman and the old `docker-compose` command are not supported.

## Update or remove dockbump

```sh
sudo dockbump update       # install the latest version of dockbump
sudo dockbump uninstall    # remove dockbump: shows the list, then asks
```

dockbump tells you about its own new versions. `uninstall` removes the `dockbump` command and lets you choose:
keep your settings and the history, or remove everything. Your containers and compose files are not touched.

## Learn more

- [Installation guide](docs/DEPLOIEMENT.md): private images, automatic installation, status page, troubleshooting (in French).
- [Reference](docs/REFERENCE.md): every setting and command, Traefik plugins, security, known limits (in French).
- [Changelog](CHANGELOG.md) (in French).

## Contributing

Bug reports, ideas and pull requests are welcome, in English or in French: see [CONTRIBUTING.md](CONTRIBUTING.md). Report
vulnerabilities [privately](SECURITY.md).

## License

[MIT](LICENSE). dockbump is an independent project, not affiliated with, endorsed or sponsored by Docker, Inc. Docker is a trademark
of Docker, Inc.
