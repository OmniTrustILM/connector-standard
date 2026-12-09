package projection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
	"github.com/OmniTrustILM/connector-standard/internal/redact"
)

const (
	requestTimeout = 10 * time.Second
	maxBody        = 1 << 20
)

// Probe asks a running connector for GET /v1 and GET /v2/info and projects the
// answers. A 404 means the connector does not offer that generation. When /v1
// answered 200, a 5xx at /v2/info also means v2 is not offered, as v1 Java
// connectors answer unknown paths with 500; the third result then says so, to
// keep a failing dual connector visible. Any other status, a redirect, a
// transport error, a 404 on both, or nothing to project is an error. The second
// result is connector.id from /v2/info, empty when v2 is absent.
func Probe(ctx context.Context, baseURL string, client *http.Client) (descriptor.Capabilities, string, string, error) {
	if client == nil {
		client = http.DefaultClient
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &noRedirect
	base, err := url.Parse(baseURL)
	if err != nil {
		return descriptor.Capabilities{}, "", "", fmt.Errorf("base URL %s: %w", redact.URL(baseURL), withoutURL(err))
	}
	v1Body, err := fetch(ctx, client, endpoint(base, "/v1"))
	if err != nil {
		return descriptor.Capabilities{}, "", "", err
	}
	var warning string
	v2Body, err := fetch(ctx, client, endpoint(base, "/v2/info"))
	var status *statusError
	if v1Body != nil && errors.As(err, &status) && status.code >= http.StatusInternalServerError {
		warning = fmt.Sprintf("%v; treating v2 as not offered", err)
		err = nil
	}
	if err != nil {
		return descriptor.Capabilities{}, "", "", err
	}
	if v1Body == nil && v2Body == nil {
		return descriptor.Capabilities{}, "", "", errors.New("neither /v1 nor /v2/info exists: not a connector")
	}
	var c descriptor.Capabilities
	var id string
	if v1Body != nil {
		if c.V1, err = FromV1(v1Body); err != nil {
			return descriptor.Capabilities{}, "", "", err
		}
	}
	if v2Body != nil {
		if c.V2, id, err = FromV2(v2Body); err != nil {
			return descriptor.Capabilities{}, "", "", err
		}
	}
	if c.V1 == nil && c.V2 == nil {
		return descriptor.Capabilities{}, "", "", errors.New("the connector reports no function groups and no interfaces")
	}
	return c, id, warning, nil
}

// endpoint returns base with path appended to its path, keeping its query and
// dropping its fragment.
func endpoint(base *url.URL, path string) string {
	u := *base
	// Join on the escaped path so an encoded slash in the base stays encoded,
	// and derive the decoded path from it so the two stay consistent.
	u.RawPath = strings.TrimRight(base.EscapedPath(), "/") + path
	// EscapedPath is always a valid escaping, so unescaping it cannot fail.
	u.Path, _ = url.PathUnescape(u.RawPath)
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// fetch returns the body of a 200 answer, nil for a 404 and an error otherwise.
// Errors name the URL without its credentials and query.
func fetch(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	shown := redact.URL(rawURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", shown, withoutURL(err))
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", shown, withoutURL(err))
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, nil
	case http.StatusOK:
	default:
		return nil, &statusError{url: shown, code: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", shown, err)
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("GET %s: body larger than %d bytes", shown, maxBody)
	}
	return body, nil
}

// withoutURL returns the cause of a *url.Error, whose message repeats the URL.
func withoutURL(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return uerr.Err
	}
	return err
}

// statusError is an answer with a status other than 200 and 404.
type statusError struct {
	url  string
	code int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("GET %s: status %d", e.url, e.code)
}
