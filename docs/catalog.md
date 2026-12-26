# The connector catalog

A catalog lists connector products and their releases. The platform reads it to offer connectors for installation, and the documentation site reads it to publish their pages. This page describes what a catalog holds, how a release gets into one, and how a reader checks it. The records are defined by the schemas in `schema/`; `connector-check` builds and checks them.

There are two catalogs: a public one, `OmniTrustILM/connector-catalog`, and an internal one, `OmniTrustILM/connector-catalog-private`, for connectors that are not public. Both have the same layout and rules.

## Records

Every record is a YAML file with `apiVersion: catalog.otilm.com/v1` and a `kind`. Within `v1` the format only grows: readers ignore fields they do not know.

**Release manifest** (`kind: ReleaseManifest`, `schema/release-manifest.v1.schema.json`). One per product release, and never changed after it is merged. It holds everything needed to install that release without looking at the repository again:

- `publisher`, `id` and `version`: the product and the release. The version carries no build metadata (`+...`).
- `source`: repository URL, commit, tag, commit time and visibility (`public`, `internal` or `private`).
- `descriptor`: the released `connector.yaml`, as it was at the commit. Its `metadata.id` is the manifest's `id`, and its `spec.compatibility` ranges follow the descriptor's version range rules.
- `icon`: the icon as base64, at most 64 KB, whose content passes the icon checks of DESC-005 for its media type.
- `artifacts`: the image with its index digest and one digest per platform, companion images, the chart reference, version and digest, the operator manifest with its content and sha256, and the installers of an external deployment with their sha256. Every image, companion image, chart and operator manifest the descriptor's Kubernetes deployment declares must be here: an image or companion image from the declared repository (the tag may differ), a chart named as declared (the registry may differ), the operator manifest at the declared path, and its `sha256` must be the sha256 of its `content`. Every installer the descriptor's external deployment declares must be here under its name, with the `url`, `sha256` and `signed` it declares. A value the descriptor leaves out is known only at the release; the manifest carries it all the same.
- `signatures`: the id of the key that verified each image and the chart, one for every image, companion image and chart in `artifacts`. A key id is `sha256:` and the sha256 of the public key in PKIX DER form. `catalog index` checks that it names a key of the publisher's record; `catalog resolve` verifies each signature in the registry with the recorded key.
- `docs`: the commit and path of the documentation pages.
- `releaseNotes` and `changes`: the release notes, and the structured entries taken from them (see [Structured changes](#structured-changes-in-release-notes)).
- `createdBy`: the `connector-check` version that built it.

**Advisory** (`kind: Advisory`, `schema/advisory.v1.schema.json`). What may change after a release. An advisory has a `number` per product and a `revision`; a correction is a new revision of the same number. It names the releases it `affects` as a version range that at least one version satisfies, pre-releases included, the `action`, a `reason`, what a `reader` must do, and when it was `published`. See [Lifecycle and advisories](#lifecycle-and-advisories).

**Index** (`index.json`, `kind: CatalogIndex`, `schema/index.v1.schema.json`). Generated, never written by hand. It lists the catalog keys, the publisher records and every product with its releases and advisories, and gives the sha256 of each file it lists. A product's `name`, `lifecycle` and `replacedBy` come from its newest release unless a lifecycle advisory changes them (see [Lifecycle and advisories](#lifecycle-and-advisories)), and `support` comes from the publisher record. The index holds no generation time: the same files and the same previous index give the same bytes.

The catalog also holds a publisher record per publisher (`kind: Publisher`), its keys (`kind: KeyList`), its name and visibility (`kind: Catalog`), and in the public catalog a consent list (`kind: ConsentList`).

## Catalog layout

```text
catalog.yaml                                    name and visibility (public or private)
consent.yaml                                    public catalog only: non-public repositories allowed in
keys/keys.yaml                                  catalog keys with their validity and revocation
keys/<key-id>.pub                               PEM public key
publishers/<publisher>.yaml                     publisher records
products/<publisher>/<id>/releases/<version>.yaml
products/<publisher>/<id>/advisories/<number>.yaml
<listed file>.sigstore.json                     signature bundle of that file
index.json
index.json.sigstore.json
```

The path of a release or advisory matches the `publisher`, `id`, `version` or `number` inside it.

## Building a release manifest

`connector-check release-manifest` builds the manifest of one release from the connector repository:

```text
connector-check release-manifest [--ref <commit|tag>] [--repository <https url>]
                [--publisher <name>] [--version <semver>] [--visibility public|internal|private]
                [--notes-file <md>] [--key <pub.pem>]... [--image-tag <tag>]
                [--chart-version <v>] [--chart-repository oci://<registry>/<path>]
                [--installers-file <file>]
                [--out <file>] [<dir>]
```

It reads the repository with `git`, so the repository can be on any Git host:

- `<dir>` is a full local clone: missing objects of a partial clone are not fetched. Without it, `--repository` names an https URL, which is cloned into a temporary directory.
- `--ref` is the commit or tag to release, `HEAD` by default. The files are read at that commit, not from the working tree.
- `--version` is the release version. It defaults to the tag that `--ref` names, without a leading `v`; a ref that is not a semantic version tag needs `--version`.
- `--repository` is also the `source.repository` of the manifest. Without it, the URL of the `origin` remote is used, with an SSH form turned into https. A URL with credentials in it is refused.
- `--publisher` is the catalog publisher, `omnitrust` by default. The catalog decides which publisher a repository belongs to; see [Publishers and support levels](#publishers-and-support-levels).
- `--visibility` is the visibility of the source repository, `public` by default.
- `--notes-file` is the markdown release notes.
- `--image-tag` defaults to the version. `--chart-version` defaults to `version` in the chart's `Chart.yaml`. `--chart-repository` is where the chart is published, `oci://hub.omnitrustregistry.com/ilm-helm` by default; the descriptor names the chart, not its registry.
- `--key` is a PEM public key (ECDSA) that may sign the image and the chart, repeatable. The default is the organisation's signing key, built into `connector-check`.
- `--installers-file` is a YAML or JSON list of the released installers of an external deployment, for values that exist only after the build. Each entry holds `name`, `url`, `sha256` and `signed`, and fills the installer the descriptor declares under that name. A value the descriptor declares must be the same.
- `--out` writes the manifest to a file instead of standard output.

It then:

1. Runs the same check as `connector-check check` without `--url`, with the latest rules and with chart rendering, on the files at the commit. Any error finding refuses the release.
2. Resolves the image, each companion image and the chart in their registries and records their digests. Every architecture in `spec.compatibility.architectures` needs a `linux/<arch>` manifest in the image and in each companion image.
3. Verifies the signature of each image and of the chart with the given keys. A signature is a cosign Sigstore bundle attached to the digest as an OCI referrer; no transparency log is used.
4. Reads the icon and the operator manifest, takes the structured changes out of the release notes, and writes the manifest. The manifest must validate against its schema and be at most 4 MiB.

It refuses a commit whose tree holds paths that differ only in case or a symlink that resolves outside the tree (following the other symlinks in it) or through more than 40 symlinks, a chart reference that is not a Helm chart, a manifest served with a Content-Type other than its `mediaType`, an image index that has no runnable manifest or lacks one for a declared architecture, and it refuses when an artifact or a signature is missing, when a signature does not verify with any given key, when a path in the descriptor leaves the repository, and when the release notes hold an invalid or a second `ilm:changes` block, or an `ilm:changes` fence that does not open with ```` ```yaml ilm:changes ```` at the start of a line. Registry credentials come from the Docker configuration, never from flags.

Exit codes: 0 the manifest was written, 1 the repository at the commit does not pass `check`, a commit without a root `connector.yaml` included (the findings go to standard error), 2 any other refusal or usage error.

### Structured changes in release notes

Release notes are free markdown. A change a consumer must act on also gets a structured entry: a breaking change, a migration step or a security fix. Put the entries in one fenced block with the info string `yaml ilm:changes`. Each entry has a `type` (`breaking`, `migration` or `security`), a `summary` and optionally a `reference` URL:

````markdown
# Example Authority Connector 1.2.0

- Adds certificate renewal.

```yaml ilm:changes
- type: breaking
  summary: The renewal endpoint moved.
  reference: https://git.example.com/example/example-authority-connector/issues/1
- type: security
  summary: Updates a vulnerable library.
```

See the documentation for details.
````

`release-manifest` stores the entries in `changes` and removes the block from `releaseNotes`. The block is optional, at most one block is allowed, and an entry with an unknown field is an error. A block shown inside another code block, as in the example above, is part of the notes. A block inside a quote or a list item is refused.

## Releasing into a catalog

### Inside the organisation

A connector repository in the OmniTrustILM organisation calls the organisation's reusable connector release workflow. When a release is published, the workflow runs `release-manifest` on the release tag with the release notes, and opens a pull request in the target catalog with the manifest and the regenerated index. The target catalog is an input of the workflow. Running it again for the same release opens no second pull request. The code owners of the catalog review and merge it.

### From anywhere else

A connector outside the organisation can be listed too. Submission is reviewed by the catalog maintainers; it is not self-service.

1. Publish the release: tag it, push the image and the chart to a registry, and sign both with cosign.
2. Build the manifest with the public `connector-check` image, on the repository wherever it is hosted. When the registry needs a login, mount your Docker configuration read-only at `/tmp/.docker/config.json` and run as your own user and group, so that the container can read the file; a credential helper on the host is not available in the container.

   ```sh
   docker run --rm --user "$(id -u):$(id -g)" \
     -v "$HOME/.docker/config.json:/tmp/.docker/config.json:ro" \
     -v "$PWD:/repo" \
     -v "$PWD/cosign.pub:/keys/cosign.pub:ro" \
     -v "$PWD/release-notes.md:/notes.md:ro" \
     hub.omnitrustregistry.com/ilm/connector-check:1.1.0 \
     release-manifest --ref v1.2.0 --publisher example --repository https://git.example.com/example/example-authority-connector \
       --chart-repository oci://registry.example.com/charts --key /keys/cosign.pub --notes-file /notes.md /repo \
     > 1.2.0.yaml
   ```

3. Fork the public catalog, add the manifest as `products/<publisher>/<id>/releases/<version>.yaml`, run `connector-check catalog index .` in the catalog, and open a pull request with the manifest and the regenerated `index.json`. A first submission also proposes the publisher record (see below).

The catalog's CI builds the index again, checks the manifest against the publisher record, runs `catalog resolve --base` to verify the new release's artifacts and signatures in the registry, and the maintainers review the pull request.

### Publishers and support levels

A publisher record, `publishers/<publisher>.yaml`, binds a publisher name to its source repositories and keys:

```yaml
apiVersion: catalog.otilm.com/v1
kind: Publisher
publisher: example
name: Example Connectors
repositories:
  - https://git.example.com/example/example-authority-connector
keys:
  - |
    -----BEGIN PUBLIC KEY-----
    ...
    -----END PUBLIC KEY-----
support: community
approvedBy: catalog-maintainer
approved: "2026-11-01T00:00:00Z"
```

- `publisher` is a lower-case DNS label. The catalog assigns it: the first-party publisher is `omnitrust`, and a maintainer picks the name for any other publisher.
- `repositories` are https URLs on any Git host, without credentials (no `user@` or `user:password@`), a query or a fragment. A manifest whose `source.repository` is not listed for its publisher is refused.
- `keys` are the PEM public keys (ECDSA) that sign the publisher's images and charts. `catalog index` refuses a manifest whose recorded key id is not one of them, and `catalog resolve` refuses one whose artifacts are not signed by one of them. A reader checks a signed external installer against these keys too.
- `retiredKeys` and `retiredRepositories` (optional) list the key ids and repositories a publisher no longer uses, each with the time it was `retired`. A release the previous index already lists may name a retired key or repository; a new one may not. This lets a compromised key or an abandoned repository leave `keys` and `repositories` without breaking the releases already published. A key or repository may not be both current and retired.
- `support` is set by the catalog, not by the descriptor, and the index shows it for every product of the publisher:
  - `official`: built and supported by OmniTrustILM.
  - `partner`: built by a partner under an agreement. `agreement` names it, and is required.
  - `community`: built by someone else. It is listed with a label after a maintainer review, without a support commitment.
- `approvedBy` and `approved` record who approved the publisher and when. A maintainer sets them; times are RFC 3339 in UTC.

A product is its publisher and id together. Two publishers with the same id are two products.

### Which catalog a release goes to

A release from a public repository can go to either catalog. A release from a repository that is not public (`source.visibility` is `internal` or `private`) goes to the private catalog, unless the public catalog's `consent.yaml` lists that repository with who approved it and when:

```yaml
apiVersion: catalog.otilm.com/v1
kind: ConsentList
entries:
  - repository: https://git.example.com/example/example-internal-connector
    approvedBy: catalog-maintainer
    date: "2026-11-15T09:30:00Z"
```

The release workflow refuses a public target without consent before it opens a pull request, and `catalog index` refuses the manifest again in the public catalog, so the catalog's own CI enforces the rule. `catalog index` trusts `source.visibility` as the manifest states it; the catalog's CI checks the repository's identity and visibility independently.

## Keys and signatures

Each catalog has its own signing key pair, separate from the keys that sign images and charts.

- Every listed file has its own signature bundle, `<file>.sigstore.json`, made with `cosign sign-blob --use-signing-config=false --tlog-upload=false --bundle` (cosign v3 uploads to the transparency log unless both flags are given). The index is signed the same way, and carries the sha256 of every file it lists.
- The private key is held only by the catalog repository and used when a pull request is merged. The public keys are in `keys/`, and the index lists each with `validFrom` and, once set, `validUntil`.
- A reader gets the catalog public key from a trusted channel and passes it to `catalog verify`.
- Rotation is by overlap: the new public key first goes out to readers, who add it to the keys they pass as `--key`; then it is added to the catalog, every file is signed again with it before the old key's `validUntil`, and the old key is retired. A reader with only the old key cannot verify the files once they are signed again.
- Revocation is an entry under `revoked` in `keys/keys.yaml` with a date and a reason, followed by signing every file again with a current key. A file signed only by a revoked or expired key fails verification.
- Validity and revocation come from the index that the key itself authenticates. They retire a key in an orderly way, but cannot stop the holder of a compromised key, who can sign an index without the revocation. A reader stops trusting a compromised key by removing it from its trust anchors, the keys it passes as `--key`.
- A mirror can serve an older, validly signed index. The reader keeps the last serial it accepted for each catalog and refuses an index with a lower one.
- A key appears in the index once: two ids for the same key are refused.

How keys are generated, stored, rotated and revoked, and who may do each, is in the catalog's [key handling](https://github.com/OmniTrustILM/connector-catalog/blob/main/docs/keys.md).

## Lifecycle and advisories

A product's lifecycle state comes from its descriptor and can be changed later by an advisory.

| State | Meaning | In the catalog and the platform |
|---|---|---|
| `preview` | Not yet supported for production | Listed with a label |
| `active` | Supported | Listed |
| `maintenance` | Fixes only | Listed with a label |
| `deprecated` | Will be retired; names its successor in `replacedBy` | Warning and link to the successor |
| `retired` | Out of support | Not offered; existing installations keep working with a warning |

A retired product stays in the index as a tombstone (`tombstone: true`) with its releases and its successor, so existing installations still get the notice.

An advisory's `action` is one of:

- `yank`: the affected releases are withdrawn. Its `reader` must hold both `notOffered` and `warn`.
- `compatibility`: a corrected `compatibility` block, in the descriptor's form and with the same version range rules, for the affected releases.
- `testedWith`: further tested versions of a `target`.
- `lifecycle`: a new lifecycle state, with `replacedBy` when it names a successor. An `affects` range contains a pre-release whose version is in it, such as `2.0.0-rc.1` for `>=1.0.0`. The highest-numbered lifecycle advisory whose `affects` range contains the newest release sets the product's state and `replacedBy` in the index, clearing `replacedBy` when it names no successor; one that affects only older releases applies to those releases alone.

`reader` says what a reader must do with the affected releases; an empty list means the advisory is information only:

- `notOffered`: do not offer them for new installations.
- `warn`: warn the installations that run them.

```yaml
apiVersion: catalog.otilm.com/v1
kind: Advisory
publisher: example
id: example-authority-connector
number: 1
revision: 1
affects: "1.1.0"
action: { type: yank }
reason: The release writes certificates to the wrong location.
reader: [notOffered, warn]
published: "2026-12-01T08:00:00Z"
```

Read the newest revision of every advisory the index lists, and apply it to every release in its `affects` range. A release manifest itself never changes.

## Catalog commands

```text
connector-check catalog index  [--check] [--base <index.json>] <dir>
connector-check catalog resolve [--base <index.json>] <dir>
connector-check catalog verify --key <pem>... <dir|OCI ref>
```

`catalog index` reads the catalog in `<dir>`, validates every record and the index it builds, and writes `index.json` through a temporary file in the same directory, so an interrupted run leaves the old index whole. With `--check` it writes nothing and exits 1 when `index.json` differs from what it would write.

The previous index is `--base`, or the `index.json` in `<dir>` without it. The serial is the previous serial, increased by one when anything else changed. The catalog's CI runs `catalog index --check --base <index.json of the base branch>` on every pull request, so a pull request cannot pick its own serial or rewrite history together with its own `index.json`. It refuses:

- a record that does not validate, named with its path and the JSON pointer of the problem;
- a file under `products/` in the wrong place, or whose `publisher`, `id`, `version` or `number` does not match its path;
- a signature bundle under `products/` or `publishers/` whose file is missing, is not a regular file, or is itself a signature bundle;
- a manifest whose publisher has no record, or whose `source.repository` is not in that record, or is retired there and the previous index does not list the release;
- in the public catalog, a manifest from a non-public repository that `consent.yaml` does not list. Repository URLs are compared without a trailing `/` or `.git`, as `release-manifest` records them;
- a manifest whose image or companion image `platforms` lack `linux/<arch>` for an architecture in the descriptor's `spec.compatibility.architectures`;
- a manifest whose recorded signature key id is not a key of its publisher's record, or is a retired key there and the previous index does not list the release. `catalog index` does not read the registry, so this does not show who signed the artifacts; `catalog resolve` does;
- the same catalog key under two ids;
- a previous index that does not validate;
- against the previous index: a `catalog.yaml` visibility other than the index's, a release that changed or was removed, and an advisory that was removed, has a lower revision, or changed without a new revision;
- an `index.json` larger than 4 MiB, which `catalog verify` would not read.

`catalog resolve` checks every release manifest under `products/` against the registry, or with `--base` only the releases that index does not list, using the keys of the publisher's record:

- the image and every companion image resolve at their index digest, their platforms are the manifest's `platforms` (os, arch, variant and digest) as the registry reports them, and their cosign signature (an OCI referrer) verifies with the publisher's key whose id the manifest records in `signatures`;
- the chart resolves at `artifacts.chart.ref` and `digest`, is a Helm chart whose configuration records `artifacts.chart.version` as its version, and its signature verifies the same way.

An artifact whose recorded key is in the publisher's `retiredKeys` is not verified: `catalog resolve` notes it on stderr and does not count it as a problem.

It reads registry credentials from the Docker configuration. Exit codes: 0 passes, 1 a release is refused (every problem listed as `path: reason`), 2 usage error or unreadable catalog or base index. The catalog's CI runs `catalog resolve --base <index.json of the base branch>` on every pull request.

`catalog verify` checks a catalog as a reader does, either a directory or the catalog's OCI artifact (each file a layer named by its path), at the current time. An argument is pulled as an OCI artifact only when no such path exists and it is a reference that names its registry host (one with a `.` or `:`, or `localhost`):

- The index signature verifies with one of the `--key` keys before anything the index lists is read, and that key is listed in the index, inside its validity and not revoked.
- Every file the index lists exists, is at most 4 MiB, has the listed sha256, and its bundle verifies with a key the index lists that is valid and not revoked. A bundle holds a message signature and no other content.
- Every publisher record is at `publishers/<publisher>.yaml` of its index entry and holds that publisher, and every release and advisory is at the path of its index entry's publisher, id and version or number, and holds that record (an advisory also its revision).
- Every product has the `support` of its publisher's record.
- No file under `products/`, `keys/` or `publishers/` is missing from the index, apart from the signature bundles of listed files and `keys/keys.yaml`, whose content the index carries.

Exit codes: 0 passes, 1 the catalog is refused (every problem listed as `path: reason`), 2 usage error, unreadable key or failed pull.

The public catalog is also published as an OCI artifact, `hub.omnitrustregistry.com/ilm/connector-catalog`, tagged with the index serial and `latest`. A nightly job in each catalog runs `catalog resolve` and `catalog verify`, so every listed digest and signature is checked to still resolve.
