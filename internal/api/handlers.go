package api

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/HamudS/annotation-api/internal/agreement"
	"github.com/HamudS/annotation-api/internal/store"
)

// defaultThreshold is the one labelcheck uses.
const defaultThreshold = 0.67

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type projectOutput struct {
	Name      string          `json:"name"`
	Level     agreement.Level `json:"level"`
	Threshold float64         `json:"threshold"`
	CreatedAt time.Time       `json:"created_at"`
	Key       string          `json:"key,omitempty"`
}

func describe(p store.Project, key string) projectOutput {
	return projectOutput{p.Slug, p.Level, p.Threshold, p.CreatedAt.UTC(), key}
}

// NewKey makes a project key and the hash to store. The key itself is shown
// once and never kept.
func NewKey() (key string, hash []byte) {
	key = "ak_" + rand.Text()
	sum := sha256.Sum256([]byte(key))
	return key, sum[:]
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) error {
	projects, err := s.store.Projects(r.Context())
	if err != nil {
		return err
	}
	out := make([]projectOutput, 0, len(projects))
	for _, p := range projects {
		out = append(out, describe(p, ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": out})
	return nil
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name      string          `json:"name"`
		Level     agreement.Level `json:"level"`
		Threshold *float64        `json:"threshold"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if !slugPattern.MatchString(body.Name) {
		return badRequest("name needs 1 to 63 lowercase letters, digits or hyphens, and cannot start with a hyphen")
	}
	if body.Level == "" {
		body.Level = agreement.Nominal
	}
	if !body.Level.Valid() {
		return badRequest("level must be nominal, ordinal or interval")
	}
	threshold := defaultThreshold
	if body.Threshold != nil {
		threshold = *body.Threshold
	}
	if threshold < 0 || threshold > 1 {
		return badRequest("threshold must be between 0 and 1")
	}
	key, hash := NewKey()
	created, err := s.store.CreateProject(r.Context(), store.Project{
		Slug: body.Name, Level: body.Level, Threshold: threshold, KeyHash: hash,
	})
	if errors.Is(err, store.ErrExists) {
		return &problem{status: http.StatusConflict, Code: "exists", Message: "a project with this name already exists"}
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, describe(created, key))
	return nil
}

// adminProject finds the project in the path for an admin request.
func (s *Server) adminProject(r *http.Request) (store.Project, error) {
	p, err := s.store.Project(r.Context(), r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		return p, notFound("no project with this name")
	}
	return p, err
}

func (s *Server) replaceKey(w http.ResponseWriter, r *http.Request) error {
	p, err := s.adminProject(r)
	if err != nil {
		return err
	}
	key, hash := NewKey()
	if err := s.store.SetKey(r.Context(), p.ID, hash); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, describe(p, key))
	return nil
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) error {
	p, err := s.adminProject(r)
	if err != nil {
		return err
	}
	if err := s.store.DeleteProject(r.Context(), p.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request, p store.Project) error {
	item := r.PathValue("item")
	if message := checkText("item", item, maxItemLength); message != "" {
		return badRequest(message)
	}
	events, err := s.store.ItemHistory(r.Context(), p.ID, item)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("nobody has labeled this item")
	}
	if err != nil {
		return err
	}
	current := map[string]string{}
	for i := range events {
		events[i].LabeledAt = events[i].LabeledAt.UTC()
		events[i].ReceivedAt = events[i].ReceivedAt.UTC()
		if value := events[i].Value; value != nil {
			current[events[i].Annotator] = *value
		} else {
			delete(current, events[i].Annotator)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item, "labels": current, "history": events})
	return nil
}

func (s *Server) withdrawLabel(w http.ResponseWriter, r *http.Request, p store.Project) error {
	item, annotator := r.PathValue("item"), r.PathValue("annotator")
	if message := checkText("item", item, maxItemLength); message != "" {
		return badRequest(message)
	}
	if message := checkText("annotator", annotator, maxAnnotatorLength); message != "" {
		return badRequest(message)
	}
	err := s.store.WithdrawLabel(r.Context(), p.ID, item, annotator, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return notFound("this annotator has no label on this item")
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request, p store.Project) error {
	q := query{values: r.URL.Query()}
	asOf := q.time("as_of")
	threshold := q.number("threshold", p.Threshold, 0, 1)
	if q.err != nil {
		return q.err
	}
	report, err := s.report(r, p, asOf, threshold)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, report)
	return nil
}

func (s *Server) report(r *http.Request, p store.Project, asOf time.Time, threshold float64) (*agreement.Report, error) {
	labels, err := s.store.Labels(r.Context(), p.ID, asOf)
	if err != nil {
		return nil, err
	}
	return agreement.Analyze(labels, p.Level, threshold)
}

func (s *Server) getReview(w http.ResponseWriter, r *http.Request, p store.Project) error {
	q := query{values: r.URL.Query()}
	asOf := q.time("as_of")
	threshold := q.number("threshold", p.Threshold, 0, 1)
	limit := q.integer("limit", 50, 1, 500)
	offset := q.integer("offset", 0, 0, math.MaxInt32)
	if q.err != nil {
		return q.err
	}
	report, err := s.report(r, p, asOf, threshold)
	if err != nil {
		return err
	}
	total := len(report.Flagged)
	from := min(offset, total)
	writeJSON(w, http.StatusOK, map[string]any{
		"threshold": threshold, "total": total, "items": report.Flagged[from:min(from+limit, total)],
	})
	return nil
}

func (s *Server) getDrift(w http.ResponseWriter, r *http.Request, p store.Project) error {
	q := query{values: r.URL.Query()}
	asOf := q.time("as_of")
	window := q.integer("window_days", 7, 1, 365)
	baseline := q.integer("baseline_days", 28, 1, 3650)
	minItems := q.integer("min_items", 20, 2, 100_000)
	minDrop := q.number("min_drop", 0.1, 0, 1)
	if q.err != nil {
		return q.err
	}
	labels, err := s.store.Labels(r.Context(), p.ID, asOf)
	if err != nil {
		return err
	}
	if asOf.IsZero() {
		asOf = s.now()
	}
	const day = 24 * time.Hour
	annotators, err := agreement.FindDrift(labels, p.Level, agreement.DriftOptions{
		AsOf: asOf, Window: time.Duration(window) * day, Baseline: time.Duration(baseline) * day,
		MinItems: minItems, MinDrop: minDrop,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"as_of": asOf.UTC(), "window_days": window, "baseline_days": baseline,
		"min_items": minItems, "min_drop": minDrop, "annotators": annotators,
	})
	return nil
}

func (s *Server) getHistory(w http.ResponseWriter, r *http.Request, p store.Project) error {
	q := query{values: r.URL.Query()}
	asOf := q.time("as_of")
	if q.err != nil {
		return q.err
	}
	bucket := agreement.Bucket(r.URL.Query().Get("bucket"))
	if bucket == "" {
		bucket = agreement.Week
	}
	if !bucket.Valid() {
		return badRequest("bucket must be day or week")
	}
	labels, err := s.store.Labels(r.Context(), p.ID, asOf)
	if err != nil {
		return err
	}
	history, err := agreement.BuildHistory(labels, p.Level, bucket)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		Bucket agreement.Bucket `json:"bucket"`
		*agreement.History
	}{bucket, history})
	return nil
}

// query reads optional parameters and keeps the first error.
type query struct {
	values url.Values
	err    error
}

func (q *query) reject(format string, args ...any) {
	if q.err == nil {
		q.err = badRequest(fmt.Sprintf(format, args...))
	}
}

// time is zero when the parameter is missing.
func (q *query) time(name string) time.Time {
	raw := q.values.Get(name)
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		q.reject("%s must look like 2026-12-28T09:30:00Z", name)
	}
	return t
}

func (q *query) number(name string, fallback, low, high float64) float64 {
	raw := q.values.Get(name)
	if raw == "" {
		return fallback
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || !(n >= low && n <= high) { // written so that NaN fails too
		q.reject("%s must be a number from %v to %v", name, low, high)
	}
	return n
}

func (q *query) integer(name string, fallback, low, high int) int {
	raw := q.values.Get(name)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < low || n > high {
		q.reject("%s must be a whole number from %d to %d", name, low, high)
	}
	return n
}
