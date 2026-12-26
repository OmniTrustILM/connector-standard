package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/OmniTrustILM/connector-standard/internal/catalog"
	"github.com/OmniTrustILM/connector-standard/internal/gitsource"
	"github.com/OmniTrustILM/connector-standard/internal/registry"
	"github.com/OmniTrustILM/connector-standard/internal/release"
	"github.com/OmniTrustILM/connector-standard/internal/report"
	"github.com/OmniTrustILM/connector-standard/internal/rules"
)

const defaultChartRepository = "oci://hub.omnitrustregistry.com/ilm-helm"

type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

type releaseFlags struct {
	ref, repository, publisher, version, visibility string
	notesFile, imageTag, chartVersion, chartRepo    string
	installersFile                                  string
	out                                             string
	keys                                            stringList
}

func parseReleaseFlags(fs *flag.FlagSet) *releaseFlags {
	f := &releaseFlags{}
	fs.StringVar(&f.ref, "ref", "HEAD", "commit or tag to release")
	fs.StringVar(&f.repository, "repository", "", "https URL of the repository; cloned when <dir> is not given")
	fs.StringVar(&f.publisher, "publisher", "omnitrust", "catalog publisher")
	fs.StringVar(&f.version, "version", "", "release version; defaults to the tag --ref names")
	fs.StringVar(&f.visibility, "visibility", "public", "repository visibility: public, internal or private")
	fs.StringVar(&f.notesFile, "notes-file", "", "markdown release notes, with an optional ilm:changes block")
	fs.Var(&f.keys, "key", "PEM public key that may sign the artifacts (repeatable); defaults to the organisation key")
	fs.StringVar(&f.imageTag, "image-tag", "", "image tag; defaults to the version")
	fs.StringVar(&f.chartVersion, "chart-version", "", "chart version; defaults to the version in Chart.yaml")
	fs.StringVar(&f.chartRepo, "chart-repository", defaultChartRepository, "OCI repository the chart is published under")
	fs.StringVar(&f.installersFile, "installers-file", "", "YAML or JSON list of the released installers (name, url, sha256, signed)")
	fs.StringVar(&f.out, "out", "", "write the manifest to this file instead of stdout")
	return f
}

func runReleaseManifest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("release-manifest", stderr)
	f := parseReleaseFlags(fs)
	pos, ok := parseFlags(fs, args)
	if !ok {
		return exitUsage
	}
	if len(pos) > 1 || (len(pos) == 0 && f.repository == "") {
		return fail(stderr, "release-manifest takes one directory, or --repository without one")
	}
	if f.repository != "" {
		if err := checkCloneURL(f.repository); err != nil {
			return fail(stderr, "%v", err)
		}
	}
	work, err := os.MkdirTemp("", "connector-release-")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	defer os.RemoveAll(work)

	repoDir := filepath.Join(work, "repo.git")
	if len(pos) == 1 {
		repoDir = pos[0]
	} else if err := gitsource.Clone(ctx, f.repository, repoDir); err != nil {
		return fail(stderr, "%v", err)
	}
	opts, err := releaseOptions(ctx, f, repoDir, filepath.Join(work, "tree"))
	if err != nil {
		return fail(stderr, "%v", err)
	}

	raw, err := readDescriptor(opts.Dir)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	findings, err := runRulesOn(ctx, &rules.Context{Dir: opts.Dir, Raw: raw}, rules.Latest, true)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if errs, _ := report.Counts(findings); errs > 0 {
		_ = report.Write(stderr, "text", rules.Latest, findings)
		fmt.Fprintf(stderr, "connector-check: the repository at %s does not pass check\n", opts.Source.Commit)
		return exitFindings
	}

	keys, err := loadKeys(f.keys)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	m, err := release.Build(ctx, opts, registry.New(keys))
	if err != nil {
		return fail(stderr, "%v", err)
	}
	data, err := release.Encode(m)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if f.out == "" {
		_, err = stdout.Write(data)
	} else {
		err = os.WriteFile(f.out, data, 0o644)
	}
	if err != nil {
		return fail(stderr, "%v", err)
	}
	return exitOK
}

// releaseOptions resolves the ref in repoDir and extracts its tree into tree.
func releaseOptions(ctx context.Context, f *releaseFlags, repoDir, tree string) (release.Options, error) {
	rev, err := gitsource.Resolve(ctx, repoDir, f.ref)
	if err != nil {
		return release.Options{}, err
	}
	ver, err := release.Version(f.version, rev.Tag)
	if err != nil {
		return release.Options{}, err
	}
	repoURL, err := repositoryURL(ctx, f.repository, repoDir)
	if err != nil {
		return release.Options{}, err
	}
	var notes []byte
	if f.notesFile != "" {
		if notes, err = os.ReadFile(f.notesFile); err != nil {
			return release.Options{}, err
		}
	}
	var installers []release.Installer
	if f.installersFile != "" {
		raw, err := os.ReadFile(f.installersFile)
		if err != nil {
			return release.Options{}, err
		}
		if installers, err = release.ParseInstallers(raw); err != nil {
			return release.Options{}, err
		}
	}
	if err := os.Mkdir(tree, 0o700); err != nil {
		return release.Options{}, err
	}
	if err := gitsource.Extract(ctx, repoDir, rev.Commit, tree); err != nil {
		return release.Options{}, err
	}
	return release.Options{
		Dir:             tree,
		Publisher:       f.publisher,
		Version:         ver,
		ImageTag:        f.imageTag,
		ChartVersion:    f.chartVersion,
		ChartRepository: f.chartRepo,
		Source: catalog.Source{
			Repository: repoURL, Commit: rev.Commit, Tag: rev.Tag, Date: rev.Date, Visibility: f.visibility,
		},
		Notes:      string(notes),
		Installers: installers,
		CreatedBy:  "connector-check " + version,
	}, nil
}

// checkCloneURL refuses a repository URL that is not https or that carries
// credentials, without repeating the URL.
func checkCloneURL(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme != "https" || u.Host == "":
		return errors.New("--repository must be an https URL")
	case u.User != nil:
		return errors.New("--repository must not carry credentials")
	}
	return nil
}

func repositoryURL(ctx context.Context, given, repoDir string) (string, error) {
	if given != "" {
		return gitsource.RepositoryURL(given)
	}
	return gitsource.Origin(ctx, repoDir)
}

func loadKeys(paths []string) ([]registry.Key, error) {
	if len(paths) == 0 {
		k, err := registry.ParseKey(registry.DefaultKey)
		return []registry.Key{k}, err
	}
	keys := make([]registry.Key, 0, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		k, err := registry.ParseKey(raw)
		if err != nil {
			return nil, fmt.Errorf("key %s: %w", path, err)
		}
		keys = append(keys, k)
	}
	return keys, nil
}
