// Command connector-check checks a connector repository against the connector standard.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"go.yaml.in/yaml/v3"

	"github.com/OmniTrustILM/connector-standard/internal/deploy"
	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
	"github.com/OmniTrustILM/connector-standard/internal/projection"
	"github.com/OmniTrustILM/connector-standard/internal/redact"
	"github.com/OmniTrustILM/connector-standard/internal/report"
	"github.com/OmniTrustILM/connector-standard/internal/rules"
	"github.com/OmniTrustILM/connector-standard/internal/scaffold"
)

const (
	exitOK       = 0
	exitFindings = 1
	exitUsage    = 2
)

const usageText = `usage:
  connector-check check   [--rules <version>] [--format text|json] [--url <base url>] [--no-render] <dir>
  connector-check project  --url <base url> [--write] [<dir>]
  connector-check rules   [--format text|json]
  connector-check init     --id <id> [--name <display name>] <dir>
  connector-check release-manifest [--ref <commit|tag>] [--repository <https url>]
                  [--publisher <name>] [--version <semver>] [--visibility public|internal|private]
                  [--notes-file <md>] [--key <pub.pem>]... [--image-tag <tag>]
                  [--chart-version <v>] [--chart-repository oci://<registry>/<path>]
                  [--out <file>] [<dir>]
  connector-check catalog index [--check] [--base <base index.json>] <catalog dir>
  connector-check catalog resolve [--base <base index.json>] <catalog dir>
  connector-check catalog verify --key <pub.pem>... <catalog dir | OCI reference>

Flags go before <dir>. Exit codes: 0 no error finding, 1 at least one error
finding, 2 usage error or the check could not run. For catalog, 1 means the
catalog is refused, or with --check that index.json would change.
release-manifest, catalog resolve and catalog verify read registry credentials
from the Docker configuration.
`

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "check":
		return runCheck(ctx, args[1:], stdout, stderr)
	case "project":
		return runProject(ctx, args[1:], stdout, stderr)
	case "rules":
		return runRules(args[1:], stdout, stderr)
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "release-manifest":
		return runReleaseManifest(ctx, args[1:], stdout, stderr)
	case "catalog":
		return runCatalog(ctx, args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, "unknown command %q\n%s", args[0], usageText)
	return exitUsage
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("connector-check "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// parseFlags returns the positional arguments and false when parsing failed.
func parseFlags(fs *flag.FlagSet, args []string) ([]string, bool) {
	if err := fs.Parse(args); err != nil {
		return nil, false
	}
	return fs.Args(), true
}

func fail(stderr io.Writer, format string, a ...any) int {
	fmt.Fprintf(stderr, "connector-check: "+format+"\n", a...)
	return exitUsage
}

// warn prints a probe warning, if there is one, to stderr.
func warn(stderr io.Writer, url, warning string) {
	if warning != "" {
		fmt.Fprintf(stderr, "connector-check: warning: probe %s: %s\n", redact.URL(url), warning)
	}
}

func runCheck(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("check", stderr)
	rulesVersion := fs.String("rules", rules.Latest, "rules version to check against")
	format := fs.String("format", "text", "output format: text or json")
	url := fs.String("url", "", "base URL of the running connector to probe")
	noRender := fs.Bool("no-render", false, "do not render the Helm chart")
	pos, ok := parseFlags(fs, args)
	if !ok {
		return exitUsage
	}
	if len(pos) != 1 {
		return fail(stderr, "check takes exactly one directory")
	}
	if *format != "text" && *format != "json" {
		return fail(stderr, "unknown format %q: use text or json", *format)
	}
	if err := rules.CheckVersion(*rulesVersion); err != nil {
		return fail(stderr, "%v", err)
	}
	dir := pos[0]
	if err := requireDir(dir); err != nil {
		return fail(stderr, "%v", err)
	}

	raw, err := readDescriptor(dir)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	rctx := &rules.Context{Dir: dir, Raw: raw}
	if *url != "" {
		observed, id, warning, err := projection.Probe(ctx, *url, nil)
		if err != nil {
			return fail(stderr, "probe %s: %v", redact.URL(*url), err)
		}
		warn(stderr, *url, warning)
		rctx.Observed, rctx.ObservedID = &observed, id
	}

	findings, err := runRulesOn(ctx, rctx, *rulesVersion, !*noRender)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if err := report.Write(stdout, *format, *rulesVersion, findings); err != nil {
		return fail(stderr, "%v", err)
	}
	if errs, _ := report.Counts(findings); errs > 0 {
		return exitFindings
	}
	return exitOK
}

// runRulesOn renders the chart when render is set, then runs the rules.
func runRulesOn(ctx context.Context, rctx *rules.Context, rulesVersion string, render bool) ([]rules.Finding, error) {
	var extra []rules.Finding
	if render {
		rendered, finding, err := renderChart(ctx, rctx.Dir, rctx.Raw)
		if err != nil {
			return nil, err
		}
		rctx.Rendered = rendered
		if finding != nil {
			extra = append(extra, *finding)
		}
	}
	findings, err := rules.Run(rctx, rulesVersion)
	if err != nil {
		return nil, err
	}
	return append(findings, extra...), nil
}

// renderChart renders the chart the descriptor declares. It returns nothing when
// the descriptor is unreadable or declares no chart, or when the chart path is
// not a usable chart inside the repository: DESC-001 and DEPLOY-001 report those.
// A chart that helm cannot render becomes a DEPLOY-003 finding; a missing helm
// and a cancelled check are errors.
func renderChart(ctx context.Context, dir string, raw []byte) ([]byte, *rules.Finding, error) {
	d, err := descriptor.Parse(raw)
	if err != nil || d.Spec.Deployment.Kubernetes == nil || d.Spec.Deployment.Kubernetes.Chart.Path == "" {
		return nil, nil, nil
	}
	chartPath := d.Spec.Deployment.Kubernetes.Chart.Path
	if _, err := rules.ResolveInside(dir, filepath.Join(chartPath, "Chart.yaml")); err != nil {
		return nil, nil, nil
	}
	rendered, err := deploy.RenderChart(ctx, dir, chartPath)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if errors.Is(err, deploy.ErrHelmNotFound) {
		return nil, nil, err
	}
	if err != nil {
		return nil, &rules.Finding{
			Rule: "DEPLOY-003", Severity: rules.Error, Path: "/spec/deployment/kubernetes/chart/path",
			Message: fmt.Sprintf("the chart does not render: %v", err),
		}, nil
	}
	return rendered, nil, nil
}

func runProject(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("project", stderr)
	url := fs.String("url", "", "base URL of the running connector")
	write := fs.Bool("write", false, "write the capabilities into <dir>/connector.yaml")
	pos, ok := parseFlags(fs, args)
	if !ok {
		return exitUsage
	}
	if *url == "" {
		return fail(stderr, "project needs --url")
	}
	if len(pos) > 1 || (*write && len(pos) != 1) {
		return fail(stderr, "project --write takes exactly one directory")
	}

	caps, _, warning, err := projection.Probe(ctx, *url, nil)
	if err != nil {
		return fail(stderr, "probe %s: %v", redact.URL(*url), err)
	}
	warn(stderr, *url, warning)
	if *write {
		path := filepath.Join(pos[0], descriptor.FileName)
		if err := projection.WriteCapabilities(path, caps); err != nil {
			return fail(stderr, "%v", err)
		}
		fmt.Fprintf(stderr, "updated %s\n", path)
		return exitOK
	}
	enc := yaml.NewEncoder(stdout)
	enc.SetIndent(2)
	if err := enc.Encode(map[string]descriptor.Capabilities{"capabilities": caps}); err != nil {
		return fail(stderr, "%v", err)
	}
	return exitOK
}

func runRules(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("rules", stderr)
	format := fs.String("format", "text", "output format: text or json")
	pos, ok := parseFlags(fs, args)
	if !ok {
		return exitUsage
	}
	if len(pos) != 0 {
		return fail(stderr, "rules takes no arguments")
	}
	if err := report.WriteRules(stdout, *format, rules.All()); err != nil {
		return fail(stderr, "%v", err)
	}
	return exitOK
}

const initNextSteps = `
Next steps:
  1. Replace every <placeholder> and registry.example.com in these files, except
     the placeholders of the operator manifest. Run helm dependency update on the
     chart and commit its Chart.lock.
  2. Write the connector and make the Dockerfile build its image.
  3. Run the image and write its capabilities into connector.yaml:
       connector-check project --url <base url> --write %[1]s
  4. Check the repository:
       connector-check check %[1]s
`

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("init", stderr)
	id := fs.String("id", "", "connector id (metadata.id)")
	name := fs.String("name", "", "display name; defaults to the id")
	pos, ok := parseFlags(fs, args)
	if !ok {
		return exitUsage
	}
	if *id == "" {
		return fail(stderr, "init needs --id")
	}
	if len(pos) != 1 {
		return fail(stderr, "init takes exactly one directory")
	}
	written, err := scaffold.Write(pos[0], scaffold.Params{ID: *id, Name: *name})
	if err != nil {
		return fail(stderr, "%v", err)
	}
	fmt.Fprintf(stdout, "wrote %d files in %s:\n", len(written), pos[0])
	for _, path := range written {
		fmt.Fprintf(stdout, "  %s\n", path)
	}
	fmt.Fprintf(stdout, initNextSteps, shellQuote(pos[0]))
	return exitOK
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// shellQuote returns s quoted for a POSIX shell, unchanged when it needs no quotes.
func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// readDescriptor returns the root descriptor, nil when there is none. A
// descriptor that is a symlink or not a regular file is refused.
func readDescriptor(dir string) ([]byte, error) {
	path := filepath.Join(dir, descriptor.FileName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file, not a symlink or a directory", path)
	}
	return os.ReadFile(path)
}

func requireDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	return nil
}
