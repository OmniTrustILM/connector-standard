package main

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/registry"
)

func runCatalog(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "index":
			return runCatalogIndex(args[1:], stdout, stderr)
		case "resolve":
			return runCatalogResolve(ctx, args[1:], stdout, stderr)
		case "verify":
			return runCatalogVerify(ctx, args[1:], stdout, stderr)
		}
	}
	return fail(stderr, "catalog needs a subcommand: index, resolve or verify")
}

func runCatalogIndex(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("catalog index", stderr)
	check := fs.Bool("check", false, "write nothing; exit 1 when index.json would change")
	basePath := fs.String("base", "", "index.json of the protected base: releases it lists may not change and its serial is the previous one")
	pos, ok := parseFlags(fs, args)
	if !ok {
		return exitUsage
	}
	if len(pos) != 1 {
		return fail(stderr, "catalog index takes exactly one catalog directory")
	}
	dir := pos[0]
	if err := requireDir(dir); err != nil {
		return fail(stderr, "%v", err)
	}
	var base []byte
	if *basePath != "" {
		raw, err := os.ReadFile(*basePath)
		if err != nil {
			return fail(stderr, "%v", err)
		}
		base = raw
	}
	out, changed, err := catalog.BuildIndex(dir, base)
	if err != nil {
		fmt.Fprintf(stderr, "connector-check: %v\n", err)
		return exitFindings
	}
	path := filepath.Join(dir, catalog.IndexFile)
	switch {
	case !changed:
		fmt.Fprintf(stdout, "%s is up to date\n", path)
	case *check:
		fmt.Fprintf(stderr, "connector-check: %s would change; run connector-check catalog index\n", path)
		return exitFindings
	default:
		if err := writeAtomic(path, out); err != nil {
			return fail(stderr, "%v", err)
		}
		fmt.Fprintf(stdout, "wrote %s\n", path)
	}
	return exitOK
}

// writeAtomic replaces path with data through a temporary file in the same
// directory, so a reader sees the old or the new content and never a part.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func runCatalogVerify(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("catalog verify", stderr)
	var keyFiles stringList
	fs.Var(&keyFiles, "key", "PEM public key the index may be signed with (repeatable, required)")
	pos, ok := parseFlags(fs, args)
	if !ok {
		return exitUsage
	}
	if len(pos) != 1 || len(keyFiles) == 0 {
		return fail(stderr, "catalog verify needs --key and one catalog directory or OCI reference")
	}
	var trusted []*ecdsa.PublicKey
	for _, file := range keyFiles {
		raw, err := os.ReadFile(file)
		if err != nil {
			return fail(stderr, "%v", err)
		}
		key, err := catalog.ParsePublicKey(raw)
		if err != nil {
			return fail(stderr, "%s: %v", file, err)
		}
		trusted = append(trusted, key)
	}
	dir := pos[0]
	pull, err := isPullable(dir)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if pull {
		pulled, err := os.MkdirTemp("", "connector-catalog-")
		if err != nil {
			return fail(stderr, "%v", err)
		}
		defer os.RemoveAll(pulled)
		if err := registry.New(nil).Pull(ctx, pos[0], pulled); err != nil {
			return fail(stderr, "%v", err)
		}
		dir = pulled
	}
	index, err := catalog.Verify(dir, trusted, time.Now())
	if err != nil {
		fmt.Fprintf(stderr, "connector-check: %v\n", err)
		return exitFindings
	}
	fmt.Fprintf(stdout, "catalog %s serial %d verified\n", index.Catalog, index.Serial)
	return exitOK
}

// isPullable reports whether input names an OCI artifact to pull rather than a
// catalog directory: a path that does not exist and that is a reference with
// an explicit registry host.
func isPullable(input string) (bool, error) {
	info, err := os.Stat(input)
	switch {
	case errors.Is(err, fs.ErrNotExist) && isRegistryReference(input):
		return true, nil
	case err != nil:
		return false, err
	case !info.IsDir():
		return false, fmt.Errorf("%s must be a directory", input)
	}
	return false, nil
}

// isRegistryReference reports whether ref is a valid OCI reference that names
// its registry host explicitly.
func isRegistryReference(ref string) bool {
	host, _, ok := strings.Cut(ref, "/")
	explicit := host == "localhost" || (strings.ContainsAny(host, ".:") && !strings.HasPrefix(host, "."))
	if !ok || !explicit {
		return false
	}
	_, err := name.ParseReference(ref)
	return err == nil
}
