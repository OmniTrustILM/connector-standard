# Rules

`connector-check` applies the rules below. A rule has an id, the rules version that introduced it (`since`), and a severity: every rule reports an error unless this page says it reports a warning. `connector-check check --rules <version>` runs the rules introduced up to that version, which must lie between 1.0.0, the first rules version, and the latest; `connector-check rules` lists them.

Every finding names the rule and, where it concerns a descriptor field, a JSON pointer (RFC 6901) into `connector.yaml`; a `/` or `~` inside a key is escaped as `~1` or `~0`.

## LAYOUT-001

Since: 1.0.0

**Checks.** The repository holds exactly one `connector.yaml`, at the root. Directories named `.git`, `node_modules` and `vendor` are not searched. This rule also reports a missing descriptor; the descriptor rules stay silent when the file is absent.

**Fix.** Create `connector.yaml` at the repository root. Move any further descriptor out of the repository: one repository describes one connector.

## LAYOUT-002

Since: 1.0.0

**Checks.** `README.md` exists at the root. `Dockerfile` exists at the root when the descriptor declares `spec.deployment.kubernetes`.

**Fix.** Add the missing file. A connector that is installed outside Kubernetes (`spec.deployment.external` only) needs no `Dockerfile`.

## LAYOUT-003

Since: 1.1.0

**Checks.** Nothing that `connector-check init` leaves for you to fill in is left. This rule reports a warning, not an error, for:

- a value in `connector.yaml` that is one placeholder, such as `<Who publishes the connector>`;
- a `spec.deployment.kubernetes.image` in a registry on a host reserved for examples, such as `registry.example.com`;
- a line of `README.md` or of a `.md` page under `spec.docs.path` that is one placeholder of several words, the first with a capital letter. A placeholder inside a line of text or in a fenced code block is not reported.

The operator manifest is not checked: its placeholders, such as `<NAMESPACE>`, are for the person who deploys the connector.

**Fix.** Replace each placeholder, and name your own registry in the descriptor, the chart values, the operator manifest and the README.

## DOCS-001

Since: 1.0.0

**Checks.** The pages `overview`, `deployment` and `integration-guide` exist under `spec.docs.path`, each as `<name>.md` or as `<name>/index.md`, and each is a regular file inside the repository (a symlink that leaves the repository does not count). A `spec.docs.path` that does not exist, is absolute, or leaves the repository is also reported.

**Fix.** Add the missing pages, or point `spec.docs.path` at the directory that holds them (`docs/site` by convention).

## DESC-001

Since: 1.0.0

**Checks.** `connector.yaml` is valid YAML holding exactly one document, and validates against the descriptor schema (`schema/connector.v1.schema.json`): required fields are present, values have the right type, enumerations hold a listed value, and `deployment` declares `kubernetes`, `external` or both. An empty file is a finding. A descriptor that passes the schema but whose known fields do not read as their types is a finding too.

**Fix.** Read the finding's path and message and correct that field. The other descriptor rules report nothing while this one fails, so fix it first.

## DESC-002

Since: 1.0.0

**Checks.** `compatibility.platform`, `compatibility.operator` and `compatibility.kubernetes` parse as semantic version ranges in the Masterminds grammar that Helm uses, for example `^2.20.0` or `>=1.29.0`. Rules 1.1.0 add DESC-007, which also refuses a range no version satisfies.

**Fix.** Write the range in that grammar. `latest`, `2.x.y.z` and free text do not parse. Mind the comparison rules in [standard.md](standard.md#speccompatibility-required).

## DESC-003

Since: 1.0.0

**Checks.** A connector whose `metadata.lifecycle` is `deprecated` or `retired` names its successor in `metadata.replacedBy`. This rule reports a warning, not an error.

**Fix.** Set `metadata.replacedBy` to the id of the connector that replaces this one.

## DESC-004

Since: 1.0.0

**Checks.** A Kubernetes parameter (`spec.deployment.kubernetes.parameters`) with `secret: true` is bound to `secretRef` with a non-empty `name` and `key`, or to `secretFile` with a non-empty `path`, never to `env` or `image`, and has no `default`. A host parameter (`spec.deployment.external.parameters`) with `secret: true` is bound to `secretStore` with a non-empty `name`, or to `secretFile` with a non-empty `path`, never to `env` or `configKey`, and has no `default`. A value in an environment variable, a configuration file or a default is written into the workload, the host configuration or the descriptor; a reference to a secret is not.

**Fix.** For a Kubernetes parameter, change `bind` to `secretRef` (`name` and `key` of a Secret that exists outside the deployment) or to `secretFile` (a path the Secret is mounted at). For a host parameter, change `bind` to `secretStore` (the name of an entry in the operating system's secret store) or to `secretFile` (a file on the host that holds the value). Remove its `default`. If the value is not sensitive, remove `secret: true`.

## DESC-005

Since: 1.0.0

**Checks.** When `metadata.icon` is set, the file is a regular file inside the repository, is an `.svg` or `.png`, is at most 65536 bytes, and is square with a positive size. A PNG is at most 2048 pixels per side and must decode in full; the SVG must have a `svg` root, a `viewBox` (or numeric `width` and `height`) that is square, no `script`, `foreignObject`, `iframe`, `object` or `embed` element, no event attribute (`onclick` and the like), no entity declaration, no DOCTYPE naming an external DTD (`SYSTEM` or `PUBLIC`), no `xml-stylesheet` processing instruction, no `href` or `src` other than a `#` fragment (also as the value an animation sets on `href`), no `@import` in `<style>` elements and `style` attributes, and no `url()` or `image-set()` target other than a `#` fragment in styles or attribute values. CSS escapes are decoded before these checks.

**Fix.** Provide a square image of at most 64 KB. Remove scripts, event attributes, stylesheets and external references from an SVG; embed what it needs.

## DESC-006

Since: 1.0.0

**Checks.** The `spec.sizing` block is consistent and stays readable by the sizing calculator. The schema (DESC-001) already requires `basis`, a `replicas.minimum`, when given, of at least 1 and a non-empty name for each container; this rule adds:

- `highAvailability` is null or at least 2, and at least `replicas.minimum`.
- With `operations.multipleReplicas: false`, `replicas.minimum` is at most 1 and `highAvailability` is null.
- `database` is set only when `requirements.database` is true.
- Container names are distinct; `connector` and `metadata.id` both name the connector container, so they count as the same name.
- Every quantity that is present (requests, limits, storage, database, host), an empty one included, is a Kubernetes quantity such as `100m`, `256Mi` or `1Gi`, and is not negative.

`host` and `containers` may both be set: `host` sizes the installation outside Kubernetes and `containers` the Kubernetes deployment. The rule reports nothing when `spec.sizing` is absent.

**Fix.** Correct the field named in the finding.

## DESC-007

Since: 1.1.0

**Checks.** Each of `compatibility.platform`, `compatibility.operator` and `compatibility.kubernetes` that parses (DESC-002) names at most 32 versions, and some version satisfies it: `>=2.0.0 <1.0.0` is refused. A pre-release satisfies a range only when the range names a pre-release.

**Fix.** Correct the bounds so that the range admits the versions you support, and write it with fewer versions, for example `>=1.29.0 <2` rather than a list of `||` alternatives.

## DEPLOY-001

Since: 1.0.0

**Checks.** `spec.deployment.kubernetes.chart.path` holds a readable `Chart.yaml` inside the repository, and its `name` equals `chart.name`. The rule is skipped when the descriptor declares no chart path.

**Fix.** Point `chart.path` at the chart directory and make `chart.name` and the `name` in `Chart.yaml` the same.

## DEPLOY-002

Since: 1.0.0

**Checks.** `spec.deployment.kubernetes.operator.manifest` is a readable `Connector` resource of `otilm.com/v1alpha1` inside the repository, whose image repository equals `deployment.kubernetes.image` and whose service port equals `port`. Every YAML document in the file must parse; the first is the `Connector`. The image repository is the non-empty `spec.image` `registry`, `repository` and `name` joined with `/`, as the operator builds it, and a `spec.service` without `port` has the operator's default port, 8080. The rule is skipped when the descriptor declares no operator manifest.

**Fix.** Make the manifest and the descriptor agree on the image repository (without tag or digest) and on the port, and keep the manifest a `Connector` of `otilm.com/v1alpha1`.

## DEPLOY-003

Since: 1.0.0

**Checks.** The chart, rendered with `helm template`, has a connector container that uses the declared image repository and exposes the declared port. The connector container is the main container (not one under `initContainers`) named like `metadata.id`, else like the chart, else the first. A chart that `helm` cannot render is a finding of this rule too; a chart that declares dependencies is built with `helm dependency build` first, with the HTTP(S) repositories its dependencies name registered in a Helm configuration of their own, so the repositories configured on the machine do not change the result. The chart is rendered in a temporary copy of the repository (without `.git`, `node_modules` and `vendor`) at the same relative path, so a `file://` dependency on another chart in the repository resolves. A chart with the legacy `requirements.yaml` or `requirements.lock` is a finding: declare its dependencies in `Chart.yaml` and `Chart.lock`. A `file://` dependency outside the repository, or a symlink in the chart or in a `file://` dependency that resolves outside the repository, is a finding; such a symlink elsewhere in the repository, for example in a virtual environment, is left out of the copy. Helm's error output is reported without URL credentials and query values. The rule is skipped when the descriptor declares no chart, or when you pass `--no-render`.

**Fix.** Make the chart's default values render a workload whose connector container uses `deployment.kubernetes.image` and the declared port. If the chart does not render, run `helm template` on it and fix the error it reports. Keep local dependencies, and the symlinks in the chart and its local dependencies, inside the repository.

## DEPLOY-004

Since: 1.0.0

**Checks.** Where the chart or the operator manifest sets requests or limits for a container, they equal the quantities `spec.sizing.containers` declares for that container. Only quantities that both sides set are compared: a chart or manifest that sets nothing is accepted, and so is a quantity sizing does not declare. The sizing container named `connector`, or like `metadata.id`, stands for the connector container. Other sizing containers match by name among the containers of the connector container's pod, init containers and native sidecars under `initContainers` included; containers of other workloads the chart renders are not compared. The operator manifest is compared only for the connector container.

**Fix.** Change the chart values, the manifest or the sizing block so that the numbers match, or remove the value from the chart or manifest.

## DEPLOY-005

Since: 1.1.0

**Checks.** A chart with the dependency `chart-lib` in its `Chart.yaml` defines no template whose name starts with `chart-lib.`. Helm keeps one definition of a name, so such a template replaces the one of the library without a message, and the chart no longer gets the library's fixes. The rule reads every file under the chart's `templates` directory, ignores template comments, and reports a warning, not an error. A chart that does not use `chart-lib`, or that keeps its own templates beside it, for example for a StatefulSet, has no finding.

**Fix.** Rename or remove the template. Use a setting or a value of [`chart-lib`](https://github.com/OmniTrustILM/helm-common#connector-charts) for the difference, or an own template with a name of the chart.

## PROJ-001

Since: 1.0.0

**Checks.** Only with `--url`. `spec.capabilities` equals the projection of what the running connector reports at `GET /v1` and `GET /v2/info`. See [projection.md](projection.md).

**Fix.** Run `connector-check project --url <base url> --write <dir>` to write the observed capabilities into `connector.yaml`, then review the change. If the connector reports something wrong, fix the connector.

## PROJ-002

Since: 1.0.0

**Checks.** Only with `--url`, and only for a connector that serves v2. The product id the connector reports at `GET /v2/info` equals `metadata.id`. A `GET /v2/info` answer without `connector.id` stops the check (exit 2).

**Fix.** Change `metadata.id` to the reported id. An id never changes once published, so adopt the id the connector already reports rather than changing the connector.
