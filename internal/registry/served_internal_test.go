package registry

import (
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestCheckServedMediaType(t *testing.T) {
	cases := map[string]struct {
		body    string
		wantErr bool
	}{
		"same media type":       {`{"mediaType":"application/vnd.oci.image.manifest.v1+json"}`, false},
		"no media type in body": {`{"schemaVersion":2}`, false},
		"other media type":      {`{"mediaType":"application/vnd.oci.image.index.v1+json"}`, true},
		"not JSON":              {`not json`, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := checkServedMediaType([]byte(tc.body), types.OCIManifestSchema1)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
