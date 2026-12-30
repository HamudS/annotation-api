package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/jackc/pgx/v5"

	"github.com/HamudS/annotation-api/internal/api"
	"github.com/HamudS/annotation-api/internal/demo"
	"github.com/HamudS/annotation-api/internal/store"
)

const adminKey = "test-admin-key-0123456789"

var now = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

// service is a running server on a new, empty Postgres database.
type service struct {
	t      *testing.T
	url    string
	store  *store.Store
	router routers.Router

	mu  sync.Mutex
	now time.Time
}

func start(t *testing.T) *service {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("set TEST_DATABASE_URL to run the tests that need Postgres")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("annotation_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	target.Path = "/" + name
	db, err := store.Open(ctx, target.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	s := &service{t: t, store: db, now: now}
	clock := func() time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.now
	}
	server := httptest.NewServer(api.New(db, adminKey, slog.New(slog.DiscardHandler), clock))
	s.url = server.URL
	t.Cleanup(func() {
		server.Close()
		db.Close()
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name)
		_ = admin.Close(ctx)
	})

	spec, err := openapi3.NewLoader().LoadFromData(s.raw("GET", "/openapi.yaml", "", "", nil).body)
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.Validate(ctx); err != nil {
		t.Fatalf("openapi.yaml: %v", err)
	}
	if s.router, err = gorillamux.NewRouter(spec); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *service) wait(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = s.now.Add(d)
}

type response struct {
	status int
	header http.Header
	body   []byte
}

func (s *service) raw(method, path, key, contentType string, body []byte) response {
	s.t.Helper()
	req, err := http.NewRequest(method, s.url+path, bytes.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	if s.router != nil {
		s.checkAgainstSpec(req, res, out)
	}
	return response{res.StatusCode, res.Header, out}
}

// checkAgainstSpec makes every request in these tests a test of openapi.yaml.
func (s *service) checkAgainstSpec(req *http.Request, res *http.Response, body []byte) {
	s.t.Helper()
	route, params, err := s.router.FindRoute(req)
	if err != nil {
		s.t.Errorf("%s %s is not in openapi.yaml: %v", req.Method, req.URL.Path, err)
		return
	}
	err = openapi3filter.ValidateResponse(context.Background(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route},
		Status:                 res.StatusCode, Header: res.Header, Body: io.NopCloser(bytes.NewReader(body)),
		Options: &openapi3filter.Options{IncludeResponseStatus: true},
	})
	if err != nil {
		s.t.Errorf("%s %s does not match openapi.yaml: %v", req.Method, req.URL.Path, err)
	}
}

// call sends JSON, expects a status and decodes the answer.
func (s *service) call(method, path, key string, body any, status int) map[string]any {
	s.t.Helper()
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	res := s.raw(method, path, key, "application/json", data)
	if res.status != status {
		s.t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.status, status, res.body)
	}
	out := map[string]any{}
	if len(res.body) > 0 {
		if err := json.Unmarshal(res.body, &out); err != nil {
			s.t.Fatal(err)
		}
	}
	return out
}

func (s *service) create(name, level string) (path, key string) {
	s.t.Helper()
	out := s.call("POST", "/v1/projects", adminKey, map[string]any{"name": name, "level": level}, 201)
	return "/v1/projects/" + name, out["key"].(string)
}

type label map[string]any

func batch(labels ...label) map[string]any { return map[string]any{"labels": labels} }

func one(item, annotator string, value any) label {
	return label{"item": item, "annotator": annotator, "label": value}
}

func at(l label, when time.Time) label {
	l["labeled_at"] = when.Format(time.RFC3339Nano)
	return l
}

func errorOf(out map[string]any) (code string, details []any) {
	e := out["error"].(map[string]any)
	details, _ = e["details"].([]any)
	return e["code"].(string), details
}

func check(t *testing.T, what string, got, want any) {
	t.Helper()
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if !bytes.Equal(a, b) {
		t.Errorf("%s: got %s, want %s", what, a, b)
	}
}

func TestLabelcheckFileGivesTheSameScore(t *testing.T) {
	s := start(t)
	path, key := s.create("reviews", "nominal")
	file, err := os.ReadFile("../../examples/sentiment.csv")
	if err != nil {
		t.Fatal(err)
	}
	res := s.raw("POST", path+"/labels", key, "text/csv; charset=utf-8", file)
	if res.status != 200 {
		t.Fatalf("%d: %s", res.status, res.body)
	}
	report := s.call("GET", path+"/report", key, nil, 200)
	// labelcheck's README shows 0.542 for this file.
	check(t, "alpha", fmt.Sprintf("%.3f", report["alpha"]), "0.542")
	check(t, "labels", report["labels"], 36)

	review := s.call("GET", path+"/review?limit=2&offset=0", key, nil, 200)
	check(t, "review total", review["total"], len(report["flagged"].([]any)))
	first := review["items"].([]any)[0].(map[string]any)
	check(t, "first item", first, map[string]any{
		"item": "s05", "agreement": 0, "majority": nil,
		"labels": map[string]string{"amina": "neutral", "ben": "positive", "sara": "negative"},
	})
	beyond := s.call("GET", path+"/review?offset=1000", key, nil, 200)
	check(t, "page past the end", beyond["items"], []any{})
}

func TestSendingTwiceStoresOnce(t *testing.T) {
	s := start(t)
	path, key := s.create("p", "nominal")
	dated := batch(at(one("1", "amina", "x"), now.Add(-time.Hour)), at(one("1", "ben", "x"), now.Add(-time.Hour)))
	undated := batch(one("2", "amina", "x"), one("2", "ben", "y"))
	for _, b := range []map[string]any{dated, undated} {
		check(t, "first", s.call("POST", path+"/labels", key, b, 200)["stored"], 2)
		s.wait(time.Second)
		again := s.call("POST", path+"/labels", key, b, 200)
		check(t, "again", again, map[string]int{"received": 2, "stored": 0, "unchanged": 2})
	}
}

func TestCorrectionsReplaceAndKeepHistory(t *testing.T) {
	s := start(t)
	path, key := s.create("p", "nominal")
	yesterday := now.Add(-24 * time.Hour)
	s.call("POST", path+"/labels", key, batch(at(one("a/b ሰላም", "amina", "x"), yesterday), at(one("a/b ሰላም", "ben", "y"), yesterday)), 200)
	s.call("POST", path+"/labels", key, batch(one("a/b ሰላም", "ben", "x")), 200)
	// Something older that arrives late does not undo the correction.
	s.call("POST", path+"/labels", key, batch(at(one("a/b ሰላም", "ben", "z"), yesterday.Add(-time.Hour))), 200)

	itemPath := path + "/items/" + url.PathEscape("a/b ሰላም")
	item := s.call("GET", itemPath, key, nil, 200)
	check(t, "labels", item["labels"], map[string]string{"amina": "x", "ben": "x"})
	check(t, "history", len(item["history"].([]any)), 4)

	check(t, "agreement now", s.call("GET", path+"/report", key, nil, 200)["percent_agreement"], 1)
	then := s.call("GET", path+"/report?as_of="+yesterday.Format(time.RFC3339), key, nil, 200)
	check(t, "agreement yesterday", then["percent_agreement"], 0)

	s.call("DELETE", itemPath+"/labels/ben", key, nil, 204)
	item = s.call("GET", itemPath, key, nil, 200)
	check(t, "after withdrawal", item["labels"], map[string]string{"amina": "x"})
	check(t, "report after withdrawal", s.call("GET", path+"/report", key, nil, 200)["labels"], 1)
	s.call("DELETE", itemPath+"/labels/ben", key, nil, 404)

	// The same label can come back after a withdrawal.
	check(t, "label again", s.call("POST", path+"/labels", key, batch(one("a/b ሰላም", "ben", "x")), 200)["stored"], 1)
	check(t, "back in the report", s.call("GET", path+"/report", key, nil, 200)["labels"], 2)
	s.call("GET", path+"/items/unknown", key, nil, 404)
}

func TestBadLabelsRejectTheWholeBatch(t *testing.T) {
	s := start(t)
	path, key := s.create("ratings", "ordinal")
	out := s.call("POST", path+"/labels", key, batch(
		one("1", "amina", 4),
		one("1", "ben", "good"),
		one("", "ben", 4),
		one("2", "ben", " "),
		one("2", strings.Repeat("x", 101), 4),
		one("3", "ben\n", 4), // a line break at the end is only trimmed
		one("3", "be\nn", 4),
		at(one("4", "ben", 4), now.Add(time.Hour)),
		at(one("5", "ben", 4), time.Time{}.Add(time.Hour)),
		one("1", "amina", 5),
	), 422)
	code, details := errorOf(out)
	check(t, "code", code, "invalid_labels")
	var places []any
	for _, d := range details {
		places = append(places, d.(map[string]any)["at"])
	}
	check(t, "places", places, []string{
		"labels[1]", "labels[2]", "labels[3]", "labels[4]", "labels[6]", "labels[7]", "labels[8]", "labels[9]",
	})
	check(t, "stored", s.call("GET", path+"/report", key, nil, 200)["labels"], 0)

	// Numbers may come as text, and in Arabic digits.
	s.call("POST", path+"/labels", key, batch(one("1", "amina", 4), one("1", "ben", "٤"), one("2", "amina", 4.5), one("2", "ben", "4.5")), 200)
	check(t, "alpha", s.call("GET", path+"/report", key, nil, 200)["alpha"], 1)
}

func TestBadRequests(t *testing.T) {
	s := start(t)
	path, key := s.create("p", "nominal")
	for _, c := range []struct {
		name, contentType, body string
		status                  int
	}{
		{"not JSON", "application/json", `{"labels":`, 400},
		{"two values", "application/json", `{"labels":[{"item":"1","annotator":"a","label":"x"}]} {}`, 400},
		{"misspelled field", "application/json", `{"labels":[{"item":"1","annotator":"a","label":"x","labelled_at":"2026-12-01T00:00:00Z"}]}`, 400},
		{"label is a list", "application/json", `{"labels":[{"item":"1","annotator":"a","label":["x"]}]}`, 400},
		{"no labels", "application/json", `{"labels":[]}`, 400},
		{"other type", "text/plain", `x`, 415},
		{"no type", "", `x`, 415},
		{"empty CSV", "text/csv", ``, 400},
		{"CSV without a column", "text/csv", "item,label\n1,x\n", 400},
		{"CSV with a short row", "text/csv", "item,annotator,label\n1,x\n", 400},
		{"CSV with a bad time", "text/csv", "item,annotator,label,labeled_at\n1,a,x,yesterday\n", 400},
		{"CSV repeats a label", "text/csv", "item,annotator,label\n1,a,x\n1,a,y\n", 422},
		{"CSV is not UTF-8", "text/csv", "item,annotator,label\n1,a,\xff\n", 422},
		{"null label", "application/json", `{"labels":[{"item":"1","annotator":"a","label":null}]}`, 422},
		{"too many labels", "application/json", `{"labels":[` + strings.Repeat(`{},`, 10_000) + `{}]}`, 413},
		{"too large", "text/csv", strings.Repeat("x", 9<<20), 413},
	} {
		if res := s.raw("POST", path+"/labels", key, c.contentType, []byte(c.body)); res.status != c.status {
			t.Errorf("%s: got %d, want %d: %s", c.name, res.status, c.status, res.body)
		}
	}
	for _, q := range []string{
		"/report?as_of=yesterday", "/report?threshold=2", "/report?threshold=NaN", "/review?limit=0",
		"/review?offset=-1", "/drift?window_days=x", "/drift?min_items=1", "/history?bucket=year",
	} {
		s.call("GET", path+q, key, nil, 400)
	}
	for _, body := range []map[string]any{
		{"name": "Has Spaces"}, {"name": ""}, {"name": "x", "level": "ratio"}, {"name": "x", "threshold": 1.5},
	} {
		s.call("POST", "/v1/projects", adminKey, body, 400)
	}
	s.call("POST", "/v1/projects", adminKey, map[string]any{"name": "p"}, 409)

	// A CSV as Excel saves it, with other columns and a blank label.
	res := s.raw("POST", path+"/labels", key, "text/csv", []byte("\uFEFFlabel,item,text,annotator\r\nx,1,\"a, b\",amina\r\n,1,,ben\r\n"))
	check(t, "Excel file", string(res.body), `{"received":1,"stored":1,"unchanged":0}`+"\n")
}

func TestKeysOpenOnlyTheirOwnProject(t *testing.T) {
	s := start(t)
	path, key := s.create("mine", "nominal")
	other, otherKey := s.create("other", "nominal")

	for _, c := range []struct {
		method, path, key string
		status            int
	}{
		{"GET", path + "/report", "", 401},
		{"GET", path + "/report", "wrong", 401},
		{"GET", path + "/report", otherKey, 401},
		{"GET", other + "/report", key, 401},
		{"GET", "/v1/projects/missing/report", key, 401},
		{"GET", "/v1/projects/missing/report", adminKey, 404},
		{"GET", path + "/report", key, 200},
		{"GET", path + "/report", adminKey, 200},
		{"GET", "/v1/projects", key, 401},
		{"DELETE", path, key, 401},
		{"POST", path + "/key", key, 401},
		{"POST", "/v1/projects/missing/key", adminKey, 404},
	} {
		if res := s.raw(c.method, c.path, c.key, "", nil); res.status != c.status {
			t.Errorf("%s %s with %q: got %d, want %d", c.method, c.path, c.key, res.status, c.status)
		}
	}

	replaced := s.call("POST", path+"/key", adminKey, nil, 200)["key"].(string)
	s.call("GET", path+"/report", key, nil, 401)
	s.call("GET", path+"/report", replaced, nil, 200)

	s.call("POST", path+"/labels", replaced, batch(one("1", "amina", "x")), 200)
	s.call("DELETE", path, adminKey, nil, 204)
	projects := s.call("GET", "/v1/projects", adminKey, nil, 200)["projects"].([]any)
	if len(projects) != 1 || projects[0].(map[string]any)["name"] != "other" || projects[0].(map[string]any)["key"] != nil {
		t.Errorf("unexpected projects: %v", projects)
	}
	// A new project with an old name starts empty.
	path, key = s.create("mine", "nominal")
	check(t, "labels", s.call("GET", path+"/report", key, nil, 200)["labels"], 0)
}

func TestSampleDataShowsBenDrifting(t *testing.T) {
	s := start(t)
	var key string
	for range 2 { // loading again replaces the project
		var err error
		if key, err = demo.Load(context.Background(), s.store, now); err != nil {
			t.Fatal(err)
		}
	}
	path := "/v1/projects/" + demo.Project
	drifting := func(query string) []string {
		out := []string{}
		for _, a := range s.call("GET", path+"/drift"+query, key, nil, 200)["annotators"].([]any) {
			if a := a.(map[string]any); a["status"] == "drifting" {
				out = append(out, a["annotator"].(string))
			}
		}
		return out
	}
	check(t, "now", drifting(""), []string{demo.Drifter})
	check(t, "a week ago", drifting("?as_of="+now.Add(-7*24*time.Hour).Format(time.RFC3339)), []string{})

	history := s.call("GET", path+"/history?bucket=day", key, nil, 200)
	check(t, "annotators", len(history["by_annotator"].([]any)), 5)
}

func TestManyClientsAtOnce(t *testing.T) {
	s := start(t)
	path, key := s.create("p", "nominal")
	const clients, items = 8, 50
	var wg sync.WaitGroup
	for c := range clients {
		wg.Go(func() {
			// Everyone sends the same labels, half of them in reverse order.
			var labels []label
			for i := range items {
				n := i
				if c%2 == 1 {
					n = items - 1 - i
				}
				labels = append(labels,
					at(one(fmt.Sprint(n), "amina", "x"), now.Add(-time.Hour)),
					at(one(fmt.Sprint(n), "ben", "y"), now.Add(-time.Hour)))
			}
			data, _ := json.Marshal(batch(labels...))
			if res := s.raw("POST", path+"/labels", key, "application/json", data); res.status != 200 {
				t.Errorf("client %d: %d: %s", c, res.status, res.body)
			}
		})
	}
	wg.Wait()
	check(t, "labels", s.call("GET", path+"/report", key, nil, 200)["labels"], 2*items)
	history := s.call("GET", path+"/items/7", key, nil, 200)["history"].([]any)
	check(t, "events for one item", len(history), 2)
}

func TestServiceEndpoints(t *testing.T) {
	s := start(t)
	s.call("GET", "/healthz", "", nil, 200)
	s.call("GET", "/readyz", "", nil, 200)
	if err := s.store.Migrate(context.Background()); err != nil {
		t.Errorf("migrating again: %v", err)
	}
	s.router = nil // the dashboard is not part of the API
	page := s.raw("GET", "/", "", "", nil)
	if page.status != 200 || !strings.Contains(page.header.Get("Content-Type"), "text/html") {
		t.Errorf("dashboard: %d %s", page.status, page.header.Get("Content-Type"))
	}
	if !strings.Contains(page.header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Error("the dashboard has no content security policy")
	}
	s.store.Close()
	if res := s.raw("GET", "/readyz", "", "", nil); res.status != 503 {
		t.Errorf("without a database: got %d", res.status)
	}
}
