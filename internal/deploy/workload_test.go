package deploy

import (
	"os"
	"reflect"
	"testing"
)

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFromRenderedReadsImagePortResources(t *testing.T) {
	got, err := FromRendered(readFixture(t, "../../testdata/rendered/example-v2-connector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want one container of the Deployment, got %+v", got)
	}
	c := got[0]
	if c.Name != "example-v2-connector" || c.ImageRepository != "hub.omnitrustregistry.com/ilm/example-v2-connector" {
		t.Errorf("name or image: %+v", c)
	}
	if !reflect.DeepEqual(c.Ports, []int32{8080}) {
		t.Errorf("ports: %v", c.Ports)
	}
	if c.Requests["cpu"] != "100m" || c.Requests["memory"] != "128Mi" || c.Limits["memory"] != "256Mi" {
		t.Errorf("resources: %+v %+v", c.Requests, c.Limits)
	}
}

func TestFromRenderedStatefulSet(t *testing.T) {
	got, err := FromRendered(readFixture(t, "../../testdata/rendered/statefulset.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Name != "store" {
		t.Fatalf("containers: %+v", got)
	}
	if got[1].ImageRepository != "example.com/ilm/store" {
		t.Errorf("digest not stripped: %q", got[1].ImageRepository)
	}
	if !reflect.DeepEqual(got[1].Ports, []int32{8443, 9443}) {
		t.Errorf("ports: %v", got[1].Ports)
	}
}

func TestFromRenderedImageReferences(t *testing.T) {
	got, err := FromRendered(readFixture(t, "../../testdata/rendered/no-resources.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ImageRepository != "registry.example.com:5000/ilm/bare" {
		t.Errorf("registry port or tag handled wrongly: %q", got[0].ImageRepository)
	}
	if got[0].Requests != nil || got[0].Limits != nil {
		t.Errorf("resources should be unset: %+v", got[0])
	}
}

func TestImageRepository(t *testing.T) {
	for in, want := range map[string]string{
		"nginx":                           "nginx",
		"nginx:1.2":                       "nginx",
		"host:5000/img":                   "host:5000/img",
		"host:5000/img:tag":               "host:5000/img",
		"host:5000/img:tag@sha256:abcdef": "host:5000/img",
		"host/img@sha256:abcdef":          "host/img",
	} {
		if got := imageRepository(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestFromRenderedWithoutWorkload(t *testing.T) {
	if _, err := FromRendered([]byte("apiVersion: v1\nkind: Service\nmetadata:\n  name: x\n")); err == nil {
		t.Error("want an error when there is no Deployment or StatefulSet")
	}
	if _, err := FromRendered([]byte("kind: [")); err == nil {
		t.Error("want an error for invalid YAML")
	}
}

func TestFromConnectorManifest(t *testing.T) {
	got, err := FromConnectorManifest(readFixture(t, "../../testdata/manifests/example-v2-connector.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want one container, got %+v", got)
	}
	c := got[0]
	if c.Name != "connector" || c.ImageRepository != "hub.omnitrustregistry.com/ilm/example-v2-connector" {
		t.Errorf("name or image: %+v", c)
	}
	if !reflect.DeepEqual(c.Ports, []int32{8080}) {
		t.Errorf("ports: %v", c.Ports)
	}
}

func TestFromConnectorManifestResources(t *testing.T) {
	manifest := `apiVersion: otilm.com/v1alpha1
kind: Connector
spec:
  image: {repository: example.com/x}
  service: {port: 9000}
  resources:
    requests: {cpu: 250m}
    limits: {memory: 1Gi}
`
	got, err := FromConnectorManifest([]byte(manifest))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Requests["cpu"] != "250m" || got[0].Limits["memory"] != "1Gi" {
		t.Errorf("resources: %+v", got[0])
	}
}

func TestFromConnectorManifestRejectsOtherKinds(t *testing.T) {
	for _, m := range []string{
		"apiVersion: v1\nkind: ConfigMap\n",
		"apiVersion: otilm.com/v1beta1\nkind: Connector\n",
		"kind: [",
	} {
		if _, err := FromConnectorManifest([]byte(m)); err == nil {
			t.Errorf("want an error for %q", m)
		}
	}
}

func TestFromRenderedIncludesInitContainersAfterMain(t *testing.T) {
	got, err := FromRendered(readFixture(t, "../../testdata/rendered/native-sidecar.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "example-v2-connector" || got[0].Init || got[1].Name != "broker" || !got[1].Init {
		t.Fatalf("containers: %+v", got)
	}
	if got[1].Requests["cpu"] != "250m" || got[1].ImageRepository != "example.com/ilm/broker" {
		t.Errorf("init container: %+v", got[1])
	}
}

func TestFromRenderedReadsEveryWorkload(t *testing.T) {
	rendered := []byte(`kind: Deployment
spec:
  template:
    spec:
      containers:
        - name: cache
          image: redis:7
---
kind: StatefulSet
spec:
  template:
    spec:
      containers:
        - name: app
          image: example.com/app:1
`)
	got, err := FromRendered(rendered)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "cache" || got[1].Name != "app" {
		t.Fatalf("containers: %+v", got)
	}
}

func TestFromConnectorManifestJoinsImageSegments(t *testing.T) {
	for image, want := range map[string]string{
		"{registry: hub.example.com, repository: ilm, name: example-connector, tag: 1.0.0}": "hub.example.com/ilm/example-connector",
		"{registry: hub.example.com, repository: ilm/example-connector, tag: 1.0.0}":        "hub.example.com/ilm/example-connector",
		"{repository: hub.example.com/ilm/example-connector, tag: 1.0.0}":                   "hub.example.com/ilm/example-connector",
	} {
		manifest := "apiVersion: otilm.com/v1alpha1\nkind: Connector\nspec:\n  image: " + image + "\n  service: {port: 8080}\n"
		got, err := FromConnectorManifest([]byte(manifest))
		if err != nil {
			t.Fatal(err)
		}
		if got[0].ImageRepository != want {
			t.Errorf("%s: got %q, want %q", image, got[0].ImageRepository, want)
		}
	}
}

func TestFromConnectorManifestDefaultsTheServicePort(t *testing.T) {
	for service, want := range map[string][]int32{
		"  service: {type: ClusterIP}\n": {8080},
		"  service: {port: 9000}\n":      {9000},
		"":                               nil,
	} {
		manifest := "apiVersion: otilm.com/v1alpha1\nkind: Connector\nspec:\n  image: {repository: example.com/x}\n" + service
		got, err := FromConnectorManifest([]byte(manifest))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got[0].Ports, want) {
			t.Errorf("%q: ports %v, want %v", service, got[0].Ports, want)
		}
	}
}

func TestFromConnectorManifestReadsTheWholeStream(t *testing.T) {
	manifest := "apiVersion: otilm.com/v1alpha1\nkind: Connector\nspec:\n  image: {repository: example.com/x}\n  service: {port: 8080}\n---\nkind: [\n"
	if _, err := FromConnectorManifest([]byte(manifest)); err == nil {
		t.Error("want an error for a malformed later document")
	}
}
