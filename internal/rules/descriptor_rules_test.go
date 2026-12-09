package rules

import (
	"os"
	"strings"
	"testing"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

func check(t *testing.T, id string, ctx *Context) []Finding {
	t.Helper()
	for _, r := range All() {
		if r.ID == id {
			return r.Check(ctx)
		}
	}
	t.Fatalf("rule %s not registered", id)
	return nil
}

func ptr[T any](v T) *T { return &v }

func TestDESC002BadRange(t *testing.T) {
	ctx := load(t, "example-authority-connector")
	if got := check(t, "DESC-002", ctx); len(got) != 0 {
		t.Fatalf("valid ranges flagged: %v", got)
	}
	ctx.Descriptor.Spec.Compatibility.Platform = "latest"
	got := check(t, "DESC-002", ctx)
	if len(got) != 1 || got[0].Path != "/spec/compatibility/platform" || got[0].Severity != Error {
		t.Errorf("got %v", got)
	}
	ctx.Descriptor = nil
	if got := check(t, "DESC-002", ctx); len(got) != 0 {
		t.Errorf("nil descriptor produced %v", got)
	}
}

func TestDESC003DeprecatedWithoutSuccessorWarns(t *testing.T) {
	ctx := load(t, "example-authority-connector")
	ctx.Descriptor.Metadata.Lifecycle = "deprecated"
	ctx.Descriptor.Metadata.ReplacedBy = ""
	got := check(t, "DESC-003", ctx)
	if len(got) != 1 || got[0].Severity != Warning || got[0].Path != "/metadata/replacedBy" {
		t.Fatalf("got %v", got)
	}
	ctx.Descriptor.Metadata.ReplacedBy = "other-connector"
	if got := check(t, "DESC-003", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	ctx.Descriptor.Metadata.Lifecycle = "active"
	ctx.Descriptor.Metadata.ReplacedBy = ""
	if got := check(t, "DESC-003", ctx); len(got) != 0 {
		t.Errorf("active flagged: %v", got)
	}
}

func TestDESC004SecretBoundToEnv(t *testing.T) {
	ctx := load(t, "example-authority-connector")
	k := ctx.Descriptor.Spec.Deployment.Kubernetes
	k.Parameters = []descriptor.Parameter{
		{Name: "OK", Secret: true, Bind: descriptor.Bind{SecretRef: &descriptor.SecretRef{Name: "s", Key: "k"}}},
		{Name: "BAD", Secret: true, Bind: descriptor.Bind{Env: "BAD"}},
	}
	got := check(t, "DESC-004", ctx)
	if len(got) != 1 || got[0].Path != "/spec/deployment/kubernetes/parameters/1" {
		t.Fatalf("got %v", got)
	}
	k.Parameters[1].Bind = descriptor.Bind{SecretFile: &descriptor.SecretFile{Path: "/x"}}
	if got := check(t, "DESC-004", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDESC006Sizing(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*descriptor.Descriptor)
		want   int
		path   string
	}{
		{"valid example", func(*descriptor.Descriptor) {}, 0, ""},
		{"no sizing", func(d *descriptor.Descriptor) { d.Spec.Sizing = nil }, 0, ""},
		{"ha=1", func(d *descriptor.Descriptor) { d.Spec.Sizing.Replicas.HighAvailability = ptr(1) }, 1, "/spec/sizing/replicas/highAvailability"},
		{"ha=2 without multipleReplicas", func(d *descriptor.Descriptor) {
			d.Spec.Operations.MultipleReplicas = ptr(false)
		}, 1, "/spec/sizing/replicas/highAvailability"},
		{"minimum=2 without multipleReplicas", func(d *descriptor.Descriptor) {
			d.Spec.Operations.MultipleReplicas = ptr(false)
			d.Spec.Sizing.Replicas.Minimum = 2
			d.Spec.Sizing.Replicas.HighAvailability = nil
		}, 1, "/spec/sizing/replicas/minimum"},
		{"ha below minimum", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Replicas.Minimum = 3
			d.Spec.Sizing.Replicas.HighAvailability = ptr(2)
		}, 1, "/spec/sizing/replicas/highAvailability"},
		{"duplicate container names", func(d *descriptor.Descriptor) {
			c := d.Spec.Sizing.Containers
			d.Spec.Sizing.Containers = append(c, c[0])
		}, 1, "/spec/sizing/containers/1/name"},
		{"host with containers", func(d *descriptor.Descriptor) { d.Spec.Sizing.Host = &descriptor.Host{CPU: ptr("1")} }, 1, "/spec/sizing/host"},
		{"database without requirement", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Host = nil
			d.Spec.Requirements.Database = false
			d.Spec.Sizing.Database = &descriptor.SizingDatabase{Initial: ptr("1Gi")}
		}, 1, "/spec/sizing/database"},
		{"bad quantity", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers[0].Requests["memory"] = "256MB"
		}, 1, "/spec/sizing/containers/0/requests/memory"},
		{"host memory without containers", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers = nil
			d.Spec.Sizing.Host = &descriptor.Host{CPU: ptr("2"), Memory: ptr("8GB"), Disk: ptr("20Gi")}
		}, 1, "/spec/sizing/host/memory"},
		{"valid host", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers = nil
			d.Spec.Sizing.Host = &descriptor.Host{CPU: ptr("2"), Memory: ptr("8Gi"), Disk: ptr("20Gi")}
		}, 0, ""},
		{"bad persistent storage", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Storage.Persistent = ptr("10GB")
		}, 1, "/spec/sizing/storage/persistent"},
		{"bad ephemeral storage", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Storage.Ephemeral = ptr("x")
		}, 1, "/spec/sizing/storage/ephemeral"},
		{"database with requirement", func(d *descriptor.Descriptor) {
			d.Spec.Requirements.Database = true
			d.Spec.Sizing.Database = &descriptor.SizingDatabase{Initial: ptr("1Gi")}
		}, 0, ""},
		{"bad database initial", func(d *descriptor.Descriptor) {
			d.Spec.Requirements.Database = true
			d.Spec.Sizing.Database = &descriptor.SizingDatabase{Initial: ptr("1GB")}
		}, 1, "/spec/sizing/database/initial"},
		{"negative request", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers[0].Requests["cpu"] = "-100m"
		}, 1, "/spec/sizing/containers/0/requests/cpu"},
		{"negative host disk", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers = nil
			d.Spec.Sizing.Host = &descriptor.Host{CPU: ptr("2"), Memory: ptr("8Gi"), Disk: ptr("-1Gi")}
		}, 1, "/spec/sizing/host/disk"},
		{"empty request", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers[0].Requests["memory"] = ""
		}, 1, "/spec/sizing/containers/0/requests/memory"},
		{"empty persistent storage", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Storage.Persistent = ptr("")
		}, 1, "/spec/sizing/storage/persistent"},
		{"empty database initial", func(d *descriptor.Descriptor) {
			d.Spec.Requirements.Database = true
			d.Spec.Sizing.Database = &descriptor.SizingDatabase{Initial: ptr("")}
		}, 1, "/spec/sizing/database/initial"},
		{"empty host memory", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers = nil
			d.Spec.Sizing.Host = &descriptor.Host{CPU: ptr("2"), Memory: ptr("")}
		}, 1, "/spec/sizing/host/memory"},
		{"connector container named twice through its alias", func(d *descriptor.Descriptor) {
			c := d.Spec.Sizing.Containers[0]
			c.Name = d.Metadata.ID
			d.Spec.Sizing.Containers = append(d.Spec.Sizing.Containers, c)
		}, 1, "/spec/sizing/containers/1/name"},
		{"quantity name with a slash", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers[0].Limits["example.com/device"] = "x"
		}, 1, "/spec/sizing/containers/0/limits/example.com~1device"},
		{"bad limit quantity", func(d *descriptor.Descriptor) {
			d.Spec.Sizing.Containers[0].Limits["memory"] = "lots"
		}, 1, "/spec/sizing/containers/0/limits/memory"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := load(t, "example-authority-connector")
			c.mutate(ctx.Descriptor)
			got := check(t, "DESC-006", ctx)
			if len(got) != c.want {
				t.Fatalf("got %v, want %d findings", got, c.want)
			}
			if c.want > 0 && got[0].Path != c.path {
				t.Errorf("path %q, want %q", got[0].Path, c.path)
			}
		})
	}
}

func TestDESC002SkipsAbsentRanges(t *testing.T) {
	ctx := load(t, "example-external-connector")
	if got := check(t, "DESC-002", ctx); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDESC001EmptyOrMultiDocument(t *testing.T) {
	valid, err := os.ReadFile("../../testdata/descriptors/valid/example-authority-connector.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"empty":         {},
		"comments only": []byte("# nothing here\n"),
		"two documents": append(append([]byte{}, valid...), []byte("---\nkind: Other\n")...),
		"broken second": append(append([]byte{}, valid...), []byte("---\n: [\n")...),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			got := check(t, "DESC-001", &Context{Raw: raw})
			if len(got) != 1 || got[0].Severity != Error {
				t.Fatalf("got %v", got)
			}
		})
	}
	if got := check(t, "DESC-001", &Context{}); len(got) != 0 {
		t.Errorf("absent descriptor reported: %v", got)
	}
}

func TestDESC001TypedDecodeFailure(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/descriptors/valid/example-authority-connector.yaml")
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(raw), "      parameters:\n", "      parameters:\n        - name: BROKEN\n          type: string\n          bind: { secretRef: { name: s, key: k }, image: not-an-object }\n", 1)
	if bad == string(raw) {
		t.Fatal("fixture has no parameters block")
	}
	ctx := &Context{Raw: []byte(bad)}
	got := mustRun(t, ctx)
	found := false
	for _, f := range got {
		if f.Rule == "DESC-001" && f.Severity == Error {
			found = true
		}
	}
	if !found || ctx.Descriptor != nil {
		t.Fatalf("want a DESC-001 error and no descriptor, got %v", got)
	}
}

func TestDESC004SecretNeedsUsableReference(t *testing.T) {
	cases := []struct {
		name string
		p    descriptor.Parameter
		want int
	}{
		{"secretRef", descriptor.Parameter{Bind: descriptor.Bind{SecretRef: &descriptor.SecretRef{Name: "s", Key: "k"}}}, 0},
		{"secretFile", descriptor.Parameter{Bind: descriptor.Bind{SecretFile: &descriptor.SecretFile{Path: "/run/s"}}}, 0},
		{"image", descriptor.Parameter{Bind: descriptor.Bind{Image: &descriptor.ImageBind{Container: "c"}}}, 1},
		{"empty secretRef name", descriptor.Parameter{Bind: descriptor.Bind{SecretRef: &descriptor.SecretRef{Key: "k"}}}, 1},
		{"empty secretRef key", descriptor.Parameter{Bind: descriptor.Bind{SecretRef: &descriptor.SecretRef{Name: "s"}}}, 1},
		{"empty secretFile path", descriptor.Parameter{Bind: descriptor.Bind{SecretFile: &descriptor.SecretFile{}}}, 1},
		{"default", descriptor.Parameter{Default: "changeit", Bind: descriptor.Bind{SecretRef: &descriptor.SecretRef{Name: "s", Key: "k"}}}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := load(t, "example-authority-connector")
			c.p.Name, c.p.Secret = "P", true
			ctx.Descriptor.Spec.Deployment.Kubernetes.Parameters = []descriptor.Parameter{c.p}
			got := check(t, "DESC-004", ctx)
			if len(got) != c.want {
				t.Fatalf("got %v, want %d findings", got, c.want)
			}
			if c.want > 0 && got[0].Path != "/spec/deployment/kubernetes/parameters/0" {
				t.Errorf("path %q", got[0].Path)
			}
		})
	}
}
