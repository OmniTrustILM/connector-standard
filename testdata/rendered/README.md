# Rendered charts

`example-v2-connector.yaml` is a hand-made sample of the output of `helm template` for a connector chart
with default values.

`no-resources.yaml` is a hand-written Deployment without `resources`.
`statefulset.yaml` is a hand-written StatefulSet.
`native-sidecar.yaml` is a hand-written StatefulSet with a native sidecar in `initContainers`.

`../manifests/example-v2-connector.yaml` is a hand-made sample of an operator Connector manifest.
