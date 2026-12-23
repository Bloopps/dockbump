<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/logo-sombre.svg">
    <img src="docs/logo/logo-clair.svg" alt="dockbump" height="72">
  </picture>
</h1>

<p align="center">
  Careful updates for your <strong>Docker Compose</strong> stacks: it waits, checks, installs, verifies, and tells you.<br>
  <strong>English</strong> · <a href="README.fr.md">Français</a>
</p>

<p align="center">
  <a href="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Bloopps/dockbump/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/Bloopps/dockbump/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/Bloopps/dockbump"></a>
  <a href="LICENSE"><img alt="MIT license" src="https://img.shields.io/github/license/Bloopps/dockbump"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/page-sombre.png">
    <img src="docs/images/page-claire.png" alt="The status page: what needs attention first, then planned installations and new versions" width="640">
  </picture>
</p>

> [!NOTE]
> The program, its messages and the detailed documentation are **in French**. This page is the only one in English for now.

## Why

Installing an image the minute it is published means being the first to meet its bugs, or a compromised release. Never updating means
keeping known vulnerabilities. dockbump sits in between:

- **It waits.** A new image is installed only after staying unchanged for 3 days (your choice), or 6 hours when it fixes a serious
  security advisory that affects the version you run.
- **You decide.** Every stack starts in `notify` mode: dockbump tells you, you install. `auto` is always an explicit choice.
- **It verifies.** After an update it checks the container, its Docker health, the ports that answered before, and a URL if you give one.
- **It stays out of the way.** One static binary, started by a `systemd` timer. No container holds the Docker socket, and there is no
  third-party dependency.
- **You configure choices, not facts.** Compose files, services, update order, GitHub repositories and versions are detected at every run.

```toml
# /etc/dockbump/config.toml
delai   = "3d"             # delay
fenetre = "02:00-05:00"    # installation window

[traefik]                  # one table per Compose stack to follow; all its services are followed

[immich]

[blog]
delai = "1d"
```

## Installation

You need Linux (amd64 or arm64) with `systemd`, and Docker with its `compose` and `buildx` plugins.

```sh
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
url=https://github.com/Bloopps/dockbump/releases/latest/download
curl -fsSLO "$url/dockbump-linux-$arch" && curl -fsSLO "$url/SHA256SUMS"
sha256sum -c SHA256SUMS --ignore-missing      # must say OK
chmod +x "dockbump-linux-$arch" && sudo "./dockbump-linux-$arch" init
```

With the GitHub CLI you can also check that the binary was built by this repository:
`gh attestation verify "dockbump-linux-$arch" -R Bloopps/dockbump`.

`init` checks the server, installs the binary and its `systemd` units, lists the stacks it found and asks which ones to follow. It
asks before every change and updates none of your services. Two commands are left, and it prints them at the end:

```sh
sudo dockbump set-webhook                     # where to send messages (Discord, ntfy or JSON)
sudo systemctl enable --now dockbump.timer    # the automatic run, every hour
```

Coming from Watchtower? Stop it first: the two must not update the same services.
The [deployment guide](docs/DEPLOIEMENT.md) (French) goes step by step.

## Everyday use

```sh
sudo dockbump check                  # what has an update; installs nothing
sudo dockbump now blog --yes         # install now (a stack, or a service: blog/web)
sudo dockbump revert blog/web        # back to the version before the last update made by dockbump
sudo dockbump hold blog              # pause; unhold to resume
sudo dockbump edit                   # change every setting in a menu
sudo dockbump list                   # what is followed, and everything that was detected
sudo dockbump validate               # run every detection again and report what is wrong
sudo dockbump update                 # update dockbump itself (checksums verified)
```

## Updates of dockbump itself

dockbump tells you once when a new version of itself is out; `sudo dockbump update` installs it. To let it install fixes alone, write
this at the top of `config.toml` (or use `sudo dockbump edit`):

```toml
maj_dockbump = "auto"      # default: "notify"; "manual": never look
```

It then waits for the same delay as your images. Only versions that need nothing from you are installed this way (0.2.1 → 0.2.2);
the others are announced. The downloaded program is checked and started once before it replaces the old one.

## Uninstall

```sh
sudo dockbump uninstall              # shows the list of what will be removed, then asks
```

It stops the automatic run and the status page, then removes the program itself (the `dockbump` command is gone), its `systemd`
units, settings, history and stored credentials. Your containers, images and compose files are not touched. Files that dockbump
did not create are left in place and listed. Add `--keep-data` to keep settings and history for a later `init`.

## Also included

- **Status page** (optional): read-only, for your local network, without any privilege. It has no login: anyone on that network can see
  your applications, their versions and their known vulnerabilities.
- **Security watch**: GitHub advisories and release notes of the projects you run.
- **Traefik plugins**: compared with their releases. Installed only if you write `plugins = "auto"`, and put back if Traefik no
  longer works as before.

## Good to know

- **Back up your data.** dockbump updates images, it does not back anything up. An application that migrated its database may refuse
  to start on the previous image.
- When an update fails, dockbump alerts you and **does not roll back by itself**: `revert` is one command, and the decision is yours.
- Databases, images built on the host and images pinned by digest are never followed.
- Podman and the separate `docker-compose` binary are not supported.

Every setting, the threat model and the known limits are in [`docs/REFERENCE.md`](docs/REFERENCE.md) (French).

## Contributing

Bug reports, ideas and pull requests are welcome, in English or in French: see [CONTRIBUTING.md](CONTRIBUTING.md). Report
vulnerabilities [privately](SECURITY.md). Changes are listed in [CHANGELOG.md](CHANGELOG.md).

## License

[MIT](LICENSE). dockbump is an independent project, not affiliated with, endorsed or sponsored by Docker, Inc. Docker is a trademark
of Docker, Inc.
