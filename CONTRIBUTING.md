# Contributing

Issues and pull requests are welcome, in English or in French. The program, its messages and its detailed documentation are in
French; the README exists in both languages.

- **Bug**: open an issue with the version, the command and its output. Remove domains, addresses, tokens and webhook URLs first.
- **Vulnerability**: never in a public issue, see [SECURITY.md](SECURITY.md).
- **New feature**: open an issue before writing code, so that we agree on the need.

## Building and testing

Linux and Go 1.27 or later. No other dependency, and no real Docker needed: the tests use a fake `docker`.

```sh
CGO_ENABLED=0 go build -trimpath -o dockbump ./cmd/dockbump
gofmt -l .                          # must print nothing
go vet ./... && go test -race -count=1 ./...
golangci-lint run                   # version pinned in .github/workflows/ci.yml
```

## Rules

1. **Standard library only**: no third-party dependency.
2. **No shell**: commands are always lists of arguments.
3. **External text is untrusted** (GitHub, registries, image labels): validate it, clean it, bound its length.
4. **Never log a secret**: webhook URL, token, output of `docker compose config`.
5. **Nothing is guessed**: a detection that fails says so. Never fix one by naming an image or a repository in the code.
6. **Whatever can install or speed up an update needs a test that fails when you break it.** Break the code on purpose, check that
   the suite notices, and say so in the pull request.
7. A change visible to users gets a line in [CHANGELOG.md](CHANGELOG.md), under « Non publié ».

## Releases

Servers with `maj_dockbump = "auto"` install **patch** versions by themselves. A change that needs an action from the user (configuration,
state that cannot be read by the previous version, `systemd` units) must therefore be a **minor** version, never a patch.

Merging into `main` publishes nothing. When a version is ready, the maintainer renames the « Non publié » section of the changelog
to its number, then pushes the tag from `main`: `git tag vX.Y.Z && git push origin vX.Y.Z`. The workflow tests, builds and publishes it;
a tag that is not on `main` is refused. Group small fixes: each release notifies every user, and restarts the delay of those in `auto`.

By contributing, you agree that your contribution is published under the [MIT license](LICENSE).

## En français

Issues et pull requests sont les bienvenues, en français ou en anglais. Pour un bug : la version, la commande et sa sortie, sans
domaine, adresse, jeton ni URL de webhook. Pour une faille : jamais d'issue publique, voir [SECURITY.md](SECURITY.md). Pour une
nouveauté : ouvrez d'abord une issue. Les commandes et les règles ci-dessus s'appliquent ; l'essentiel est : bibliothèque standard
seulement, aucun shell, aucun secret journalisé, rien de deviné, et un test qui échoue quand on casse ce qui installe.
