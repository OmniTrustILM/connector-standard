package projection

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func serve(t *testing.T, v1, v2 func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1", func(w http.ResponseWriter, _ *http.Request) { v1(w) })
	mux.HandleFunc("/v2/info", func(w http.ResponseWriter, _ *http.Request) { v2(w) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func body(b []byte) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { _, _ = w.Write(b) }
}

func status(code int, b []byte) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(code)
		_, _ = w.Write(b)
	}
}

func TestProbeDual(t *testing.T) {
	srv := serve(t, body(fixture(t, "example-dual-connector-v1.json")), body(fixture(t, "example-dual-connector-v2.json")))
	c, id, _, err := Probe(context.Background(), srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if c.V1 == nil || c.V2 == nil || id == "" {
		t.Fatalf("got %+v, id %q", c, id)
	}
}

func TestProbeV1Only(t *testing.T) {
	srv := serve(t, body(fixture(t, "example-authority-connector-v1.json")), status(404, fixture(t, "example-v2-connector-v1-body.txt")))
	c, id, _, err := Probe(context.Background(), srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if c.V1 == nil || c.V2 != nil || id != "" {
		t.Fatalf("got %+v, id %q", c, id)
	}
}

func TestProbeV2Only(t *testing.T) {
	srv := serve(t, status(404, fixture(t, "example-v2-connector-v1-body.txt")), body(fixture(t, "example-v2-connector-v2.json")))
	c, id, _, err := Probe(context.Background(), srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if c.V1 != nil || c.V2 == nil || id != "example-v2-connector" {
		t.Fatalf("got %+v, id %q", c, id)
	}
}

func TestProbeConnectionRefusedIsError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url, client := srv.URL, srv.Client()
	srv.Close()
	c, _, _, err := Probe(context.Background(), url, client)
	if err == nil {
		t.Fatalf("no error, got %+v", c)
	}
}

func TestProbeBoth404IsError(t *testing.T) {
	srv := serve(t, status(404, nil), status(404, nil))
	if _, _, _, err := Probe(context.Background(), srv.URL, srv.Client()); err == nil {
		t.Fatal("no error")
	}
}

func TestProbe500WithoutV1IsError(t *testing.T) {
	for name, v1 := range map[string]func(http.ResponseWriter){
		"v1 404": status(404, nil),
		"v1 500": status(500, nil),
	} {
		srv := serve(t, v1, status(500, fixture(t, "example-authority-connector-v2-body.txt")))
		if _, _, _, err := Probe(context.Background(), srv.URL, srv.Client()); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestProbeV2ServerErrorAfterV1IsAWarning(t *testing.T) {
	srv := serve(t, body(fixture(t, "example-authority-connector-v1.json")), status(500, fixture(t, "example-authority-connector-v2-body.txt")))
	c, id, warning, err := Probe(context.Background(), srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if c.V1 == nil || c.V2 != nil || id != "" || !strings.Contains(warning, "/v2/info") || !strings.Contains(warning, "500") {
		t.Fatalf("got %+v, id %q, warning %q", c, id, warning)
	}
}

func TestProbeV2ClientErrorAfterV1IsError(t *testing.T) {
	srv := serve(t, body(fixture(t, "example-authority-connector-v1.json")), status(403, nil))
	if _, _, _, err := Probe(context.Background(), srv.URL, srv.Client()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("got %v", err)
	}
}

func TestProbeOversizedBodyIsError(t *testing.T) {
	valid := `[{"functionGroupCode":"g","kinds":["K"]}]`
	atLimit := []byte(valid + strings.Repeat(" ", maxBody-len(valid)))
	srv := serve(t, body(atLimit), status(404, nil))
	if _, _, _, err := Probe(context.Background(), srv.URL, srv.Client()); err != nil {
		t.Fatalf("a body at the limit: %v", err)
	}
	srv = serve(t, body(append(atLimit, ' ')), status(404, nil))
	if _, _, _, err := Probe(context.Background(), srv.URL, srv.Client()); err == nil || !strings.Contains(err.Error(), "body larger than") {
		t.Fatalf("want the size error, got %v", err)
	}
}

type deadlineRecorder struct{ missing bool }

func (r *deadlineRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, ok := req.Context().Deadline(); !ok {
		r.missing = true
	}
	return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: req}, nil
}

func TestProbeRequestsCarryADeadline(t *testing.T) {
	rec := &deadlineRecorder{}
	_, _, _, _ = Probe(context.Background(), "http://connector.invalid", &http.Client{Transport: rec})
	if rec.missing {
		t.Error("a request was sent without a deadline")
	}
}

func TestProbeErrorsHideURLCredentialsAndQuery(t *testing.T) {
	srv := serve(t, status(403, nil), status(404, nil))
	u := strings.Replace(srv.URL, "http://", "http://user:s3cr3t@", 1)
	_, _, _, err := Probe(context.Background(), u, srv.Client())
	if err == nil || strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("got %v", err)
	}
	_, _, _, err = Probe(context.Background(), "http://user:s3cr3t@127.0.0.1:1/?token=t0ken", nil)
	if err == nil || strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "t0ken") {
		t.Fatalf("transport error: got %v", err)
	}
}

func TestProbeMalformedBodyIsError(t *testing.T) {
	srv := serve(t, body([]byte("{")), status(404, nil))
	if _, _, _, err := Probe(context.Background(), srv.URL, srv.Client()); err == nil {
		t.Fatal("no error")
	}
}

func TestProbeBadURLIsError(t *testing.T) {
	if _, _, _, err := Probe(context.Background(), "://x", http.DefaultClient); err == nil {
		t.Fatal("no error")
	}
}

func TestProbeEmptyProjectionIsError(t *testing.T) {
	srv := serve(t, body([]byte("[]")), status(404, nil))
	if c, _, _, err := Probe(context.Background(), srv.URL, srv.Client()); err == nil {
		t.Fatalf("no error, got %+v", c)
	}
}

func TestProbeNilClientUsesDefault(t *testing.T) {
	srv := serve(t, body(fixture(t, "example-authority-connector-v1.json")), status(404, nil))
	if _, _, _, err := Probe(context.Background(), srv.URL, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProbeRedirectIsError(t *testing.T) {
	v1 := fixture(t, "example-authority-connector-v1.json")
	mux := http.NewServeMux()
	mux.HandleFunc("/v1", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) })
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(v1) })
	mux.HandleFunc("/v2/info", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client := srv.Client()
	if _, _, _, err := Probe(context.Background(), srv.URL, client); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("want an error naming the redirect, got %v", err)
	}
	if client.CheckRedirect != nil {
		t.Error("the caller's client was modified")
	}
	if _, _, _, err := Probe(context.Background(), srv.URL, nil); err == nil {
		t.Fatal("the default client followed the redirect")
	}
}

type urlRecorder struct{ urls []string }

func (r *urlRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.urls = append(r.urls, req.URL.String())
	return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: req}, nil
}

func TestProbeJoinsEndpointsOntoTheBasePath(t *testing.T) {
	for base, want := range map[string][]string{
		"https://host/base?token=abc":      {"https://host/base/v1?token=abc", "https://host/base/v2/info?token=abc"},
		"https://host/base/":               {"https://host/base/v1", "https://host/base/v2/info"},
		"https://host":                     {"https://host/v1", "https://host/v2/info"},
		"https://host/base/?token=abc#top": {"https://host/base/v1?token=abc", "https://host/base/v2/info?token=abc"},
		"https://host/tenant%2Fname":       {"https://host/tenant%2Fname/v1", "https://host/tenant%2Fname/v2/info"},
		"https://host/tenant%2F":           {"https://host/tenant%2F/v1", "https://host/tenant%2F/v2/info"},
	} {
		rec := &urlRecorder{}
		_, _, _, _ = Probe(context.Background(), base, &http.Client{Transport: rec})
		if !reflect.DeepEqual(rec.urls, want) {
			t.Errorf("%s: requested %v, want %v", base, rec.urls, want)
		}
	}
}

func TestProbeErrorsHideTheQueryOfTheBaseURL(t *testing.T) {
	srv := serve(t, status(403, nil), status(404, nil))
	u := strings.Replace(srv.URL, "http://", "http://user:s3cr3t@", 1) + "/?token=t0ken"
	_, _, _, err := Probe(context.Background(), u, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "t0ken") {
		t.Fatalf("got %v", err)
	}
	if _, _, _, err := Probe(context.Background(), "http://h:bad/?token=t0ken", nil); err == nil || strings.Contains(err.Error(), "t0ken") {
		t.Fatalf("unparseable base: got %v", err)
	}
}
