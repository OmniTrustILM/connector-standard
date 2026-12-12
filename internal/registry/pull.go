package registry

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const (
	titleAnnotation = "org.opencontainers.image.title"

	maxPullFiles    = 10000
	maxPullFileSize = 16 << 20
)

var maxPullTotalSize int64 = 256 << 20

// Pull writes the files of the artifact ref into dir, one file per layer at
// the relative path its title annotation names, as oras push stores files.
func (c *Client) Pull(ctx context.Context, ref, dir string) error {
	r, err := name.ParseReference(ref)
	if err != nil {
		return fmt.Errorf("%s: %w", ref, err)
	}
	desc, err := c.get(ctx, r, types.OCIManifestSchema1)
	if err != nil {
		return fmt.Errorf("%s: %w", ref, err)
	}
	manifest, err := v1.ParseManifest(bytes.NewReader(desc.Manifest))
	if err != nil {
		return fmt.Errorf("%s: %w", ref, err)
	}
	if len(manifest.Layers) > maxPullFiles {
		return fmt.Errorf("%s: more than %d files", ref, maxPullFiles)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]bool{}
	var total int64
	for _, l := range manifest.Layers {
		title := l.Annotations[titleAnnotation]
		switch {
		case !filepath.IsLocal(title) || path.Clean(title) != title:
			return fmt.Errorf("%s: layer %s: title %q is not a relative path inside the catalog", ref, l.Digest, title)
		case seen[title]:
			return fmt.Errorf("%s: %s is in the artifact twice", ref, title)
		case l.Size > maxPullFileSize:
			return fmt.Errorf("%s: %s is larger than %d bytes", ref, title, maxPullFileSize)
		}
		seen[title] = true
		n, err := c.pullFile(ctx, r.Context().Digest(l.Digest.String()), root, title, min(maxPullFileSize, maxPullTotalSize-total))
		if err != nil {
			return fmt.Errorf("%s: %s: %w", ref, title, err)
		}
		total += n
	}
	return nil
}

// pullFile writes the blob d, of at most limit bytes, to title in root and
// returns its size.
func (c *Client) pullFile(ctx context.Context, d name.Digest, root *os.Root, title string, limit int64) (int64, error) {
	layer, err := remote.Layer(d, c.options(ctx)...)
	if err != nil {
		return 0, err
	}
	raw, err := readLimited(layer, limit)
	if err != nil {
		return 0, err
	}
	if err := root.MkdirAll(path.Dir(title), 0o755); err != nil {
		return 0, err
	}
	return int64(len(raw)), root.WriteFile(title, raw, 0o644)
}
