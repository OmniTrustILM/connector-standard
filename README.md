# connector-check

`connector-check` checks a connector repository against the ILM connector standard. It reads `connector.yaml` and the repository around it, and reports every place where the repository breaks a rule.

The standard is language-neutral and does not depend on a Git host or CI system: a connector repository needs no Go toolchain, and runs the check as a container image locally or in any CI.

## Run

From the root of a connector repository:

```sh
docker run --rm -v "$PWD:/repo" hub.omnitrustregistry.com/ilm/connector-check check /repo
```

The image includes `helm`, which the check uses to render the chart the descriptor declares. It runs as the non-root user with uid 65532, so `init` and `project --write` through a bind mount need `--user "$(id -u):$(id -g)"` to be able to write into the repository.

The image is published from release 1.0.0 on. Before that, build it from this repository with `docker build -t connector-check .` and run `connector-check` in place of the image name.

## Commands

```text
connector-check check   [--rules <version>] [--format text|json] [--url <base url>] [--no-render] <dir>
connector-check project  --url <base url> [--write] [<dir>]
connector-check rules   [--format text|json]
connector-check init     --id <id> [--name <display name>] <dir>
connector-check release-manifest [--ref <commit|tag>] [--repository <https url>] [--publisher <name>]
                [--version <semver>] [--visibility public|internal|private] [--notes-file <md>]
                [--key <pub.pem>]... [--image-tag <tag>] [--chart-version <v>]
                [--chart-repository oci://<registry>/<path>] [--out <file>] [<dir>]
connector-check catalog index  [--check] [--base <index.json>] <dir>
connector-check catalog resolve [--base <index.json>] <dir>
connector-check catalog verify --key <pem>... <dir|OCI ref>
```

- `check` applies the rules to a repository. `--url` also compares the descriptor with a running connector. `--no-render` skips rendering the chart.
- `project` prints the `capabilities` block of a running connector, or with `--write` writes it into `<dir>/connector.yaml`.
- `rules` lists every rule with the version that introduced it.
- `init` writes the skeleton of a new connector repository into `<dir>`, with a chart built on [`chart-lib`](https://github.com/OmniTrustILM/helm-common). It passes `check` as written, with a warning for each placeholder to replace. It never overwrites a file: when one exists it writes nothing and exits 2.
- `release-manifest` builds the catalog release manifest of one release, after the same check as `check`, and verifies the image and chart signatures. Exit 1 means the repository at the release commit does not pass `check`.
- `catalog index` writes a catalog's `index.json`, or with `--check` fails when it is out of date; `--base` compares it with the protected base index. `catalog resolve` checks in the registry that every artifact of a release exists at its digest and is signed by a key of the publisher. `catalog verify` checks a catalog's signatures and files. See [catalog.md](docs/catalog.md).

Flags go before `<dir>`.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | No rule reported an error (warnings do not count) |
| 1 | At least one rule reported an error |
| 2 | Usage error, or the check could not run, for example `helm` is missing when a chart must be rendered (use the image, or `--no-render`), or the root `connector.yaml` is a symlink or not a regular file |

## Documents

- [The connector standard](docs/standard.md): layout, descriptor, deploy folder, documentation.
- [Rules](docs/rules.md): every rule, what it checks and how to fix it.
- [Capability projection](docs/projection.md): how `capabilities` is derived from a running connector.
- [The connector catalog](docs/catalog.md): release manifests, advisories, submitting a release, keys.

## Development

```sh
make lint test
go test -tags integration ./...   # needs helm on PATH and access to the registry of chart-lib
docker build -t connector-check:dev .
```

The image builds with Docker BuildKit for `linux/amd64` and `linux/arm64`, and builds `helm` v4.3.3 from its pinned release commit.
