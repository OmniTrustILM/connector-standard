# The connector standard

This page describes what a connector repository holds and how to describe the connector in `connector.yaml`. `connector-check` checks the parts of it that can be verified from the repository, and [rules.md](rules.md) lists every check with its id. Text marked "Not checked by connector-check" is guidance the tool does not verify; it is still part of the standard.

This page covers how a connector repository is packaged and described, not how to write the connector. The API a connector implements is in the [API reference](https://api.otilm.com/). Its definitions and common objects are in the [interfaces](https://github.com/OmniTrustILM/interfaces) library for Java, and the [Go SDK](https://github.com/OmniTrustILM/go-sdk) provides them for Go. Platform concepts are on the [documentation site](https://docs.otilm.com/).

Checked at the repository layout: LAYOUT-001 to LAYOUT-003 (single root `connector.yaml`, `README.md`, `Dockerfile` for Kubernetes, no placeholder left). The source layout and the CI configuration are not checked.

## Starting a new connector

Create the skeleton of a new repository with `connector-check init`, from the directory that will hold it:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/repo" hub.omnitrustregistry.com/ilm/connector-check init --id <id> --name "<display name>" /repo
```

It writes the descriptor, the README, a `Dockerfile`, the three documentation pages, a Helm chart and an operator manifest, and it never overwrites a file. Then:

1. Replace every `<placeholder>` and the registry `registry.example.com`, and review the defaults. `check` warns about what is left (LAYOUT-003), except in the operator manifest, where the placeholders are for the person who deploys the connector. Run `helm dependency update` on the chart and commit its `Chart.lock`.
2. Write the connector, make the `Dockerfile` build its image, and run the image.
3. Write the capabilities from the running connector into `connector.yaml`. The probe runs in the container, so give it a URL the container can reach, for example `http://host.docker.internal:8080` for a connector published on port 8080 of the host (on Linux, add `--add-host=host.docker.internal:host-gateway`):

   ```sh
   docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/repo" hub.omnitrustregistry.com/ilm/connector-check project --url <base url> --write /repo
   ```

4. Check the repository:

   ```sh
   docker run --rm -v "$PWD:/repo:ro" hub.omnitrustregistry.com/ilm/connector-check check /repo
   ```

## Repository layout

```text
<connector>/
├── connector.yaml                 # the descriptor, single source of truth
├── README.md                      # what it is, build, run, link to docs
├── docs/
│   ├── site/                      # the connector's documentation pages
│   │   ├── overview.md            # required (a file, or a folder with index.md)
│   │   ├── deployment.md          # required
│   │   ├── integration-guide.md   # required
│   │   └── ...
│   └── postman/                   # recommended: manual test collection
├── deploy/
│   ├── charts/<chart-name>/       # the Helm chart
│   └── operator/<id>.connector.yaml
└── Dockerfile
```

- The layout of the source code is up to the language. The standard does not look at source code and assumes no build system.
- The repository can live on any Git host, and CI is the publisher's choice. Run `connector-check` as a container image in whatever CI you use; see [Checking in CI](#checking-in-ci).
- One repository holds exactly one connector: exactly one `connector.yaml`, at the root. If a product ships as several connectors, each one gets its own repository.
- `Dockerfile` is required when the connector deploys to Kubernetes. A connector installed outside Kubernetes does not need it.

## The descriptor

`connector.yaml` describes the product, not a release. Version, image digests and chart version are stamped by the release process into the release manifest ([catalog.md](catalog.md)) and do not belong in it.

```yaml
apiVersion: catalog.otilm.com/v1
kind: Connector
metadata:
  id: example-authority-connector
  name: Example Authority Connector
  description: Certificate management and discovery for an example certificate authority.
  vendor: Example Vendor
  license: Apache-2.0
  owner: { team: example/connectors }
  support: partner
  icon: docs/site/img/icon.svg
  keywords: [example, authority, discovery]
  lifecycle: active
  replacedBy: null
  repository: https://git.example.com/example/example-authority-connector
spec:
  capabilities:
    v1:
      functionGroups:
        - code: authorityProvider
          kinds: [EXAMPLE_CA]
    v2:
      interfaces:
        - { code: info, version: v2 }
        - { code: health, version: v2 }
        - { code: authority, version: v3, features: [certificateRegistration] }
  compatibility:
    platform: "^2.20.0"
    operator: "^1.1.0"
    kubernetes: ">=1.29.0"
    architectures: [amd64, arm64]
    targets:
      - name: Example CA
        versions: "1.x, 2.x"
        editions: [Enterprise]
        testedWith: ["1.2.0", "2.1.0"]
        notes: "REST API must be enabled."
  registration:
    defaultName: Example-Authority-Connector
    authTypes: [none]
  requirements:
    database: true
    egress: "HTTPS to the certificate authority API"
  operations:
    multipleReplicas: true
    rollout: rolling
    upgrade: unattended
    durableSecrets: []
  sizing:
    basis: measured
    replicas: { minimum: 1, highAvailability: 2 }
    containers:
      - name: connector
        requests: { cpu: 100m, memory: 256Mi }
        limits: { memory: 512Mi }
    storage: { ephemeral: 128Mi, persistent: null }
    database: { initial: 1Gi }
    scalesWith: "Concurrent requests; memory grows with the size of one discovery."
    notes: ""
  docs:
    path: docs/site
    visibility: public
  deployment:
    kubernetes:
      image: hub.omnitrustregistry.com/ilm/example-authority-connector
      companionImages: []
      chart: { name: example-authority-connector, path: deploy/charts/example-authority-connector }
      operator: { manifest: deploy/operator/example-authority-connector.connector.yaml }
      port: 8080
      parameters:
        - name: JAVA_OPTS
          title: JVM options
          description: Extra options passed to the Java runtime.
          type: string
          default: ""
          required: false
          secret: false
          advanced: true
          group: Runtime
          bind: { env: JAVA_OPTS }
    external:
      description: Installed on a host that can reach the target service.
      port: 8443
      parameters:
        - name: TargetUrl
          title: Target URL
          type: string
          required: true
          bind: { configKey: { key: "Target:Url", file: settings.json } }
        - name: TargetPassword
          type: string
          secret: true
          bind: { secretStore: { name: example-authority-connector/target-password } }
      requirements:
        - The host can reach the certificate authority API.
      artifacts:
        - name: installer
          type: msi
          os: windows
          arch: amd64
          url: https://downloads.example.com/example-authority-connector/installer.msi
          sha256: 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
          signed: true
      docs: deployment.md
```

The machine-readable definition is `schema/connector.v1.schema.json`; DESC-001 validates against it. Required fields and blocks are marked below. Beyond the schema, DESC-002 to DESC-007 check version ranges, the successor of a deprecated connector, secret bindings, the icon and sizing; LAYOUT-003 warns about placeholders; PROJ-001 and PROJ-002 compare the descriptor with a running connector when you pass `--url`.

### Format rules

- `apiVersion` identifies the format. Within `v1` the format only grows: tools ignore unknown fields, and keep unknown capability codes for display.
- Rules are versioned separately from the format. A repository pins the rules version it is checked against with `--rules`; a newer, stricter rule does not apply to it until it moves to the newer version.
- `metadata.id` never changes once published. It equals the product id the connector reports at `/v2/info`, so an existing id is adopted as it is, even when it differs from the repository name. A connector may change the id it reports once, before it is first published in the catalog, for example to replace a package name with a product id. A connector that serves only the v1 API reports no id and picks a short one, usually its repository name.

### `metadata`

| Field | Meaning |
|---|---|
| `id` (required) | Product id: lower-case letters, digits, `.` and `-`. Equals `connector.id` reported at `/v2/info`. |
| `name` (required) | Display name. It can differ from the name the connector reports at `/v2/info`; no rule compares them. |
| `description` (required) | One sentence on what the connector does. |
| `vendor` | Who publishes the connector. |
| `license` (required) | SPDX license identifier of the connector. |
| `owner.team` (required) | The team responsible for the connector, as the publisher names it, for example a group on its Git host. |
| `support` (required) | `official`, `partner` or `community`. |
| `icon` | Path of one image in the repository; see below. |
| `keywords` | Search terms. |
| `lifecycle` (required) | `preview`, `active`, `maintenance`, `deprecated` or `retired`. |
| `replacedBy` | Id of the successor. Name it when the connector is deprecated or retired. |
| `repository` | URL of the source repository, on any Git host. |

**Icon.** `metadata.icon` is optional. It is shown for the connector in the catalog, the platform and the documentation site.

- SVG is preferred, PNG is accepted. The image is square and at most 64 KB (65536 bytes).
- An SVG holds no script, no event attributes and no external references; it is shown as an image and never inlined.
- It must be readable on a light and on a dark background.
- Use the logo of an integrated technology only where its owner's trademark rules allow it; otherwise use a neutral icon.
- Without an icon the platform shows a default one.

### `spec.capabilities` (required)

What the connector does, readable without running it. It is a defined projection of what the connector reports, not a copy of the response; [projection.md](projection.md) defines it. It lists every interface the connector reports, the common ones such as `info`, `health` and `metrics` included.

`connector-check check --url <base url>` compares the block with the running image, and `connector-check project --url <base url> --write .` writes it from the running image. Writing replaces the whole block, comments inside it included; the rest of the file stays as it is. Keep what the publisher states (name, description, requirements) apart from this block, which holds observed facts only.

`GET /v1` and `GET /v2/info` answer the same under every valid configuration and without credentials: they describe the connector, not an installation. Start the connector with any configuration it starts with to probe it. The probe trusts the system's certificate authorities and presents no client certificate, so a connector that serves these endpoints only over mutual TLS or with a private certificate authority cannot be probed.

### `spec.compatibility` (required)

| Field | Meaning |
|---|---|
| `platform` (required) | Range of ILM platform versions the connector supports. |
| `operator` | Range of operator versions. |
| `kubernetes` | Range of Kubernetes versions. |
| `architectures` | CPU architectures of the image, for example `amd64`, `arm64`. |
| `targets` | The technology the connector integrates with: `name` (required), `versions` as the vendor names them (text, not a range), `editions`, `testedWith` (exact versions), `notes`. Information for people; the platform does not evaluate it. |

Ranges are semantic version ranges in the Masterminds grammar that Helm uses; `^2.20.0` stops below 3.0.0. A pre-release platform build is compared by its release version, so `2.21.0-rc.1` satisfies `^2.20.0`. The repository holds the shared test vectors in `testdata/compat-vectors.json`.

State what you tested separately from what you support: `testedWith` lists versions you ran the connector against, not versions you expect to work.

### `spec.registration`, `requirements` and `operations`

| Field | Meaning |
|---|---|
| `registration.defaultName` | Name the connector registers with by default. |
| `registration.authTypes` | Authentication types it accepts, for example `none`. |
| `requirements.database` | The connector needs a database. |
| `requirements.egress` | Outbound access it needs, in words. |
| `operations.multipleReplicas` | It is safe to run more than one replica. |
| `operations.rollout` | `rolling` or `recreate`. |
| `operations.upgrade` | `unattended`, `migration` or `guided`. |
| `operations.durableSecrets` | Keys that must survive removal of the connector, such as data encryption keys. |

### `spec.sizing`

What the connector needs to run, so the sizing calculator can include it. State figures honestly: `basis` is `measured` when you measured them under a described load and `estimated` otherwise, and the calculator shows an estimate as an estimate.

| Field | Meaning |
|---|---|
| `basis` (required) | `measured` or `estimated`. |
| `replicas` | `minimum`, at least 1, and `highAvailability`, the count recommended for high availability. |
| `containers` | Requests and limits of one replica, one entry per container of the pod, sidecars and init containers included. Names are non-empty and distinct. |
| `host` | For the installation outside Kubernetes (`deployment.external`): `cpu`, `memory`, `disk` and the operating system. `containers` sizes the Kubernetes deployment; a connector offered both ways sets both. |
| `storage` | `ephemeral` and `persistent` disk needs. The sizing calculator reads the ephemeral need only here, so state it also when a container has an `ephemeral-storage` request or limit. |
| `database` | `initial` database size; only with `requirements.database: true`. |
| `scalesWith` | What makes the need grow. |
| `profiles` | Optional named load tiers that replace the figures above. Add one only when you measured it. |
| `notes` | Instructions the calculator shows with its result. |

Rules: `highAvailability` is null or at least 2 and at least `minimum`. A connector that must not run more than one replica (`operations.multipleReplicas: false`) has `minimum` of at most 1 and `highAvailability: null`; say in `notes` how availability is reached instead. All quantities are non-negative Kubernetes quantities (`100m`, `256Mi`, `1Gi`).

How the requests and limits of the chart and the operator manifest are compared with these figures is stated in [DEPLOY-004](rules.md#deploy-004).

### `spec.docs` (required)

`path` (required) is the directory with the documentation, `docs/site` by convention. `visibility` is `public` (the default) or `private`; with `private` the [documentation site](#import-into-the-documentation-site) shows nothing about the connector.

### `spec.deployment` (required)

At least one of `kubernetes` and `external`.

`kubernetes`:

| Field | Meaning |
|---|---|
| `image` | Image repository, without tag or digest. |
| `companionImages` | Further images the deployment needs. |
| `chart` | `name` and `path` of the Helm chart. |
| `operator` | `manifest`: path of a working `Connector` resource. |
| `port` | Port the connector serves on. |
| `parameters` | The settings a user can change; see below. |

`image` and `port` are required when `chart` or `operator` is given: DEPLOY-002 and DEPLOY-003 compare the chart and the manifest with them.

`external` describes a connector installed outside Kubernetes, for example as a service on a host from a signed installer:

| Field | Meaning |
|---|---|
| `description` | How and where the connector is installed, in words. |
| `port` | Port the installed connector serves on. |
| `parameters` | The settings a user can change, with the host binds below. |
| `requirements` | What the host needs, in words, for example joining a domain or running as a managed service account. |
| `artifacts` | What is installed: `name`, `type` (for example `msi`), `os`, `arch`, `url` to download it, `sha256` (lower-case hex) of the file, and `signed` when the file carries a code signature. Leave out `url`, `sha256` and `signed` when they are known only after the build; the release manifest then takes them [from the release](catalog.md#building-a-release-manifest). |
| `docs` | The page that explains the installation. |

A host parameter has the same fields as a Kubernetes parameter, but its `bind` places the value in exactly one of these places:

- `env`: an environment variable of the service.
- `configKey`: a key (`key`) in the configuration file (`file`, optional) that the deployment page names.
- `secretStore`: an entry (`name`) in the operating system's secret store.
- `secretFile`: a file (`path`) on the host that holds the value.

**Parameters.** A parameter has `name`, `type` (`string`, `integer`, `boolean`, `enum` or `image`) and `bind`, and optionally `title`, `description`, `default`, `required`, `secret`, `advanced` and `group`. `bind` places the value in exactly one place:

- `env`: an environment variable.
- `secretRef`: a key (`name`, `key`) of a Secret.
- `secretFile`: a file (`path`) the Secret is mounted at.
- `image`: the image of a named sidecar or init container (`container`); for type `image`.

A parameter cannot place a value anywhere else.

These four Kubernetes binds are all of v1. A ConfigMap or CA-bundle bind, a Secret name taken from a chart value, the values of an `enum`, and parameters or sizing for one of several sidecars are not part of v1. They can be added later as optional fields, which keeps existing descriptors valid.

### Sensitive information

Checked by connector-check: DESC-004 (a `secret: true` parameter binds to a usable `secretRef` or `secretFile`, or for a host parameter `secretStore` or `secretFile`, and has no `default`). Not checked by connector-check: the other points below.

Sensitive values never appear in Helm values, operator manifests, the descriptor or the catalog. A deployment refers to a Secret that exists outside it (`existingSecret` in the charts, `secretRefs` in the `Connector` resource). The Secret can be created by hand, by the platform or synchronized from a vault.

- Every Kubernetes parameter marked `secret: true` binds to `secretRef` (`name` and `key`) or `secretFile` (`path`), never to `env`, and has no `default`.
- Every host parameter marked `secret: true` binds to `secretStore` (`name`) or `secretFile` (`path`), never to `env` or `configKey`, and has no `default`.
- The image runs with its default command and arguments; no deployment changes the entrypoint.
- Never log a secret, return it from the info, health or metrics endpoints, or write it to the descriptor.
- Reading a secret from a file (a `<NAME>_FILE` variable that holds a path) is welcome but not required.

## The deploy folder

Checked by connector-check: DEPLOY-001 to DEPLOY-005 (chart name, operator manifest, rendered chart, resources against `spec.sizing`, and no replaced template of `chart-lib`). Not checked by connector-check: the chart version, the table of configurable areas and the note on what a chart cannot do; they are requirements on how you build the chart and the manifest. DEPLOY-004 compares only the resources the chart sets: the rules do not require resource requests, and do not read secret defaults in the chart's values.

A connector release ships its Helm chart and its operator manifest together. The operator is the recommended way to deploy; the chart stays available. The chart is versioned with the connector as the organization's [Helm chart versioning](https://github.com/OmniTrustILM/.github/blob/main/CONTRIBUTING.md#helm-chart-versioning) describes: `X.Y.Z-develop` until the release, `X.Y.Z` at the release, and `X.Y.Z-N` for a change to the chart alone.

- `deploy/charts/<chart-name>/` holds a chart whose `Chart.yaml` `name` equals `chart.name` in the descriptor. A chart that declares dependencies is built with `helm dependency build` when checked; a local (`file://`) dependency must be inside the repository. The chart renders with its default values into a workload whose connector container uses the declared image and port.
- The library chart [`chart-lib`](https://github.com/OmniTrustILM/helm-common#connector-charts) renders the objects of a connector chart and covers the table below; `init` writes a chart that uses it. It is recommended, not required. A chart that uses it may keep its own templates, for example for a StatefulSet, but does not define a template with a name of the library (DEPLOY-005).
- `deploy/operator/<id>.connector.yaml` is a `Connector` resource of `otilm.com/v1alpha1` with the same defaults as the chart, using the declared image repository and service port. Prerequisites that are not part of it, such as a ConfigMap or a volume claim, are named in the descriptor and the docs.
- The connector container is the main container (not one under `initContainers`) named like `metadata.id`, else like the chart, else the first.

Every connector deployment makes these configurable, in the chart values and, as far as the `Connector` resource offers them, in the operator manifest:

| Area | Must be configurable |
|---|---|
| Labels and annotations | In the chart: extra labels and annotations on every resource it creates, plus the standard `app.kubernetes.io/*` labels and `otilm.com/connector` and `otilm.com/installation`. In the operator manifest: pod labels and annotations; the operator sets the labels of the resources it creates |
| Pod | Security context for pod and container, resources, node selector, tolerations, affinity, service account, image pull secrets |
| Extension | Additional volumes and mounts, init containers, sidecars, extra environment variables, secret and config map references |
| Health | Probes with overridable paths and timings |
| Network | Service type and ports, network policy, outbound proxy variables, trusted certificates |
| Availability | Replicas, rollout strategy, disruption budget |

Document what a chart cannot do that the operator does, such as rolling pods when a referenced Secret changes, in the deployment page.

## Documentation

Checked by connector-check: DOCS-001 (the three required pages exist). Not checked by connector-check: the content of the pages, the rules of the import, the rule on internal material and the test collection.

Write the documentation in the directory named by `spec.docs.path`, `docs/site` by convention. Three pages are required, each as a file or as a folder with `index.md`; further pages and folders are free.

| Page | Holds |
|---|---|
| `overview` | What the connector connects to, its functions, requirements, limitations |
| `deployment` | Operator, Helm, configuration, upgrade notes |
| `integration-guide` | The target system, platform configuration, verification, troubleshooting |

Write each page completely, title included: the parameters, compatibility and sizing that the descriptor declares belong in the deployment and overview pages. A table can be written by hand or generated by the documentation site from a marker.

### Import into the documentation site

The [documentation site](https://docs.otilm.com/) imports the pages of a connector when its maintainers pin a release of it, at the docs commit of that release. The pin is a released version that is not yanked, never a pre-release; the changelog lists the released versions up to it. It adds a header to the overview with the version, lifecycle, support level, platform range, image and chart, and a warning to every page of a deprecated or retired connector. Not checked by connector-check: the rules below. The import refuses a connector that breaks one, names the file and the reason, and keeps the pages it imported before.

**Files.** Only `.md` pages and `.svg`, `.png` and `.jpg` images, each image at most 1 MB. File and folder names start with a letter or a digit and hold only letters, digits, spaces, dots, hyphens and underscores. Agent instruction files such as `CLAUDE.md`, `AGENTS.md` and `GEMINI.md` are refused. Two pages must not get the same address on the site: `index.md`, `README.md` and `<folder>/<folder>.md` take the address of their folder, so none of them may sit next to `<folder>.md`. At the top of the documentation directory, `index.md`, `README.md` and a page named after the connector id share the address of the connector. Symbolic links and submodules are refused. An SVG holds no script, no `foreignObject` or HTML element, no event attribute, no `ping` or `xml:base`, no document type declaration or stylesheet instruction, and no reference other than to a `#` fragment or to a raster image or font embedded as a `data:` URI.

**Front matter.** Only `sidebar_position` (a number), `sidebar_label`, `title` and `description`. All are optional.

**Links.** A link or image target is an existing file inside the documentation directory, an anchor, or an `http`, `https` or `mailto` URL. An anchor, alone or after a page, names a heading of that page: the slug of its text, as the site makes it, or the id it sets with `{#id}`. A path that starts with `/`, leaves the directory or holds a `!` is refused.

**Content.** Pages are plain Markdown, not MDX. Raw HTML outside code is refused, except comments and `<br>`. A `mdx-code-block` and a `plantuml` diagram are refused; use an image for a diagram. A heading holds only text, emphasis, code and links written as `[text](target)`, no image.

**Markers.** A marker is a comment at the top level of a page, not inside a line of text, a list, a quote or a table. An unknown `ilm:` marker is refused.

| Marker | Generated table |
|---|---|
| `<!-- ilm:parameters -->` | Configuration parameters of the descriptor |
| `<!-- ilm:compatibility -->` | Platform, operator and Kubernetes ranges, architectures, target systems |
| `<!-- ilm:sizing -->` | Replicas, requests and limits, storage, database |
| `<!-- ilm:changelog -->` | Each released version in the catalog up to the pinned one, with its structured changes |

A single marker, or an empty pair, is replaced by the generated table. A pair with content keeps that content, so a table written by hand stays as it is:

```markdown
<!-- ilm:parameters -->
| Name | Description |
|---|---|
| `LOG_LEVEL` | Level of the log output |
<!-- /ilm:parameters -->
```

**Visibility.** With `spec.docs.visibility: private` the import publishes nothing about the connector. The pages of a connector in the private catalog are public and marked as available on request. The site does not link the source repository of such a connector, or one that is not public, and a page or SVG image that holds the address of a repository that is not public, of any release of any connector in the catalogs, anywhere, as a URL or as an SSH address such as `git@host:owner/name`, front matter and the structured changes of its releases included, is refused. The site does not show the release notes of any connector, only the structured changes. Do not send readers to files in a repository they cannot open; put what they need on the page.

Do not put QA use cases, test scenarios or videos in the documentation; they are internal material.

### Test collection (recommended)

A connector should ship a manual test collection for its own HTTP interface, so a developer can exercise a locally running connector by hand. It is not required, and nothing in the platform reads it.

- Keep it outside the documentation pages, in `docs/postman/`: `<id>.postman_collection.json` and the environment `<id>.postman_environment.json`.
- The committed environment holds no secrets, private keys or customer data; leave such variables empty for whoever runs the collection.
- A `README.md` next to them says how to start the connector locally and which variables to fill in.

## Checking locally

Run the check from the repository root with the container image, which includes `helm` for rendering the chart:

```sh
docker run --rm -v "$PWD:/repo" hub.omnitrustregistry.com/ilm/connector-check check /repo
```

Exit codes are listed in the [README](../README.md#exit-codes). Pass `--no-render` to skip DEPLOY-003 where `helm` is not available. Add `--format json` for machine-readable output, `--rules <version>` to check against a particular rules version, and `--url <base url>` to also compare the descriptor with a running connector (the container must reach it). `connector-check rules` lists every rule; [rules.md](rules.md) explains each one and how to fix it.

## Checking in CI

Run the same image as a step in whatever CI you use. Exit code 1 fails the step when a rule reports an error. Pin the image tag and the rules version, so that a newer release of the checker does not change the result of an unchanged repository. The image is public; pulling it needs no login.

The image has no shell. It runs as a container with the repository mounted, not as a job image that executes script lines.

GitHub Actions:

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
- uses: docker://hub.omnitrustregistry.com/ilm/connector-check:1.0.0
  with:
    args: check --rules 1.0.0 .
```

GitLab CI with Docker-in-Docker over TLS. The runner uses the Docker executor with `privileged = true` and mounts `/certs/client` as a volume, so the job and the `docker:dind` service share the client certificates; the project directory is shared with the service as well:

```yaml
connector-check:
  image: docker:29
  services: [docker:29-dind]
  variables:
    DOCKER_HOST: tcp://docker:2376
    DOCKER_TLS_CERTDIR: "/certs"
    DOCKER_TLS_VERIFY: "1"
    DOCKER_CERT_PATH: "/certs/client"
  script:
    - docker run --rm -v "$CI_PROJECT_DIR:/repo:ro" hub.omnitrustregistry.com/ilm/connector-check:1.0.0 check --rules 1.0.0 /repo
```

Any other CI or a plain shell:

```sh
docker run --rm -v "$PWD:/repo" hub.omnitrustregistry.com/ilm/connector-check:1.0.0 check --rules 1.0.0 /repo
```

Add `--format json` to keep the findings as a build artifact.

### Comparing with the running connector

PROJ-001 and PROJ-002 run only with `--url`. In CI, start the image you built, wait until it answers, and run the check in the same network:

```sh
docker build -t connector:ci .
docker run --detach --name connector --publish 127.0.0.1:8080:8080 connector:ci
curl --silent --fail --retry 30 --retry-delay 2 --retry-all-errors --max-time 5 --output /dev/null http://127.0.0.1:8080/v2/info
docker run --rm --network host -v "$PWD:/repo:ro" hub.omnitrustregistry.com/ilm/connector-check:1.0.0 check --rules 1.0.0 --url http://127.0.0.1:8080 /repo
```

Give the connector any configuration it starts with, and start what it needs for that, such as a database. A connector that serves only v1 answers at `/v1` instead of `/v2/info`. The check stops with exit code 2 when the connector does not answer. A connector that cannot run on the CI host can be checked against saved answers of `/v1` and `/v2/info` served by any web server.

## Releasing into a catalog

A release reaches the platform through a catalog. `connector-check release-manifest` builds the release manifest from the repository at the release tag, and a pull request adds it to the catalog. [catalog.md](catalog.md) describes the records, the `ilm:changes` block in release notes, how to submit a release from inside or outside the organisation, publishers and support levels, keys, and advisories.
