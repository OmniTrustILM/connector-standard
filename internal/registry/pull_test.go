package registry

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/OmniTrustILM/connector-standard/internal/registry/registrytest"
)

func TestPullWritesFilesByTitle(t *testing.T) {
	reg := registrytest.New(t)
	reg.PushFiles(t, "example/catalog:1",
		registrytest.File{Title: "index.json", Data: []byte("{}\n")},
		registrytest.File{Title: "products/example/a/releases/1.0.0.yaml", Data: []byte("x: 1\n")})
	dir := t.TempDir()
	if err := New(nil).Pull(context.Background(), reg.Host+"/example/catalog:1", dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "products", "example", "a", "releases", "1.0.0.yaml"))
	if err != nil || string(got) != "x: 1\n" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestPullRefuses(t *testing.T) {
	reg := registrytest.New(t)
	cases := map[string]struct {
		files []registrytest.File
		want  string
	}{
		"parent":    {[]registrytest.File{{Title: "../x", Data: []byte("a")}}, `title "../x" is not a relative path`},
		"absolute":  {[]registrytest.File{{Title: "/etc/x", Data: []byte("a")}}, `title "/etc/x" is not a relative path`},
		"unclean":   {[]registrytest.File{{Title: "a/../b", Data: []byte("a")}}, `title "a/../b" is not a relative path`},
		"untitled":  {[]registrytest.File{{Data: []byte("a")}}, `title "" is not a relative path`},
		"duplicate": {[]registrytest.File{{Title: "a", Data: []byte("a")}, {Title: "a", Data: []byte("b")}}, "a is in the artifact twice"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			reg.PushFiles(t, "example/catalog:"+name, tc.files...)
			err := New(nil).Pull(context.Background(), reg.Host+"/example/catalog:"+name, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestPullErrors(t *testing.T) {
	reg := registrytest.New(t)
	reg.PushFiles(t, "example/catalog:1", registrytest.File{Title: "a", Data: []byte("a")})
	for name, tc := range map[string]struct{ ref, dir string }{
		"invalid reference": {"not a reference", t.TempDir()},
		"missing artifact":  {reg.Host + "/example/catalog:2", t.TempDir()},
		"missing directory": {reg.Host + "/example/catalog:1", filepath.Join(t.TempDir(), "missing")},
	} {
		t.Run(name, func(t *testing.T) {
			if err := New(nil).Pull(context.Background(), tc.ref, tc.dir); err == nil {
				t.Error("no error")
			}
		})
	}
}

func TestPullHashesTheManifest(t *testing.T) {
	var path string
	var body []byte
	var pinned v1.Hash
	reg := registrytest.New(t, serve(&path, &body, types.DockerManifestSchema1Signed, &pinned))
	reg.PushFiles(t, "example/catalog:1", registrytest.File{Title: "index.json", Data: []byte("{}\n")})
	reg.PushFiles(t, "example/catalog:2", registrytest.File{Title: "index.json", Data: []byte("[]\n")})
	raw := manifestOf(t, reg, "example/catalog:1")
	var err error
	if pinned, _, err = v1.SHA256(bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
	body, path = manifestOf(t, reg, "example/catalog:2"), "/v2/example/catalog/manifests/"+pinned.String()

	err = New(nil).Pull(context.Background(), reg.Host+"/example/catalog@"+pinned.String(), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("got %v", err)
	}
}

func TestPullRefusesAnIndex(t *testing.T) {
	reg := registrytest.New(t)
	reg.PushIndex(t, "example/catalog:1", "amd64")
	err := New(nil).Pull(context.Background(), reg.Host+"/example/catalog:1", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "media type") {
		t.Errorf("got %v", err)
	}
}

func TestPullCountsActualBytes(t *testing.T) {
	total := maxPullTotalSize
	t.Cleanup(func() { maxPullTotalSize = total })
	maxPullTotalSize = 10
	reg := registrytest.New(t)
	reg.PushFiles(t, "example/catalog:1",
		registrytest.File{Title: "a", Data: []byte("12345678"), Size: 1},
		registrytest.File{Title: "b", Data: []byte("12345678"), Size: 1})
	err := New(nil).Pull(context.Background(), reg.Host+"/example/catalog:1", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("got %v", err)
	}
}
