package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HamudS/annotation-api/internal/agreement"
	"github.com/HamudS/annotation-api/internal/store"
)

const (
	maxBody    = 8 << 20
	maxBatch   = 10_000
	maxDetails = 20

	// Together these stay below what a Postgres index entry can hold.
	maxItemLength      = 200
	maxAnnotatorLength = 100
	maxLabelLength     = 200

	// clockSkew is how far ahead of ours a client's clock may run.
	clockSkew = time.Minute
)

// earliest catches clients that send an empty date, which often means year 1.
var earliest = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// text accepts a JSON string or number, so that ratings can be sent as numbers.
type text string

func (t *text) UnmarshalJSON(data []byte) error {
	var number json.Number
	if len(data) > 0 && data[0] != '"' && json.Unmarshal(data, &number) == nil && number != "" {
		*t = text(number)
		return nil
	}
	return json.Unmarshal(data, (*string)(t))
}

type labelInput struct {
	Item      string    `json:"item"`
	Annotator string    `json:"annotator"`
	Label     text      `json:"label"`
	LabeledAt time.Time `json:"labeled_at"`

	at string // where it stands in the request, for error messages
}

func (s *Server) addLabels(w http.ResponseWriter, r *http.Request, p store.Project) error {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var inputs []labelInput
	var err error
	switch mediaType {
	case "text/csv":
		inputs, err = readCSV(http.MaxBytesReader(w, r.Body, maxBody))
	case "application/json":
		var body struct {
			Labels []labelInput `json:"labels"`
		}
		err = readJSON(w, r, &body)
		inputs = body.Labels
		for i := range inputs {
			inputs[i].at = fmt.Sprintf("labels[%d]", i)
		}
	default:
		return &problem{
			status: http.StatusUnsupportedMediaType, Code: "unsupported_media_type",
			Message: "send labels as application/json or text/csv",
		}
	}
	if err != nil {
		return err
	}
	now := s.now()
	labels, err := checkLabels(inputs, p.Level, now)
	if err != nil {
		return err
	}
	stored, err := s.store.AddLabels(r.Context(), p.ID, labels, now)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"received": len(labels), "stored": stored, "unchanged": len(labels) - stored,
	})
	return nil
}

// checkLabels tidies a batch, or lists what is wrong with it. One bad label
// rejects the batch, so that a client never has to work out what got through.
func checkLabels(inputs []labelInput, level agreement.Level, now time.Time) ([]store.NewLabel, error) {
	if len(inputs) == 0 {
		return nil, badRequest("no labels found")
	}
	if len(inputs) > maxBatch {
		return nil, &problem{
			status: http.StatusRequestEntityTooLarge, Code: "too_large",
			Message: fmt.Sprintf("%d labels in one request, and the most is %d", len(inputs), maxBatch),
		}
	}
	type once struct {
		item, annotator string
		at              time.Time
	}
	seen := make(map[once]string, len(inputs))
	out := make([]store.NewLabel, 0, len(inputs))
	var details []detail
	bad := 0
	for _, in := range inputs {
		l := store.NewLabel{
			Item:      strings.TrimSpace(in.Item),
			Annotator: strings.TrimSpace(in.Annotator),
			Value:     strings.TrimSpace(string(in.Label)),
			LabeledAt: in.LabeledAt.UTC().Truncate(time.Microsecond), // what Postgres keeps
		}
		key := once{l.Item, l.Annotator, l.LabeledAt}
		message := checkLabel(l, level, now)
		if first, dup := seen[key]; message == "" && dup {
			message = fmt.Sprintf("%q already labeled item %q in %s, at the same time", l.Annotator, l.Item, first)
		}
		if message != "" {
			bad++
			if len(details) < maxDetails {
				details = append(details, detail{in.at, message})
			}
			continue
		}
		seen[key] = in.at
		out = append(out, l)
	}
	if bad > 0 {
		return nil, &problem{
			status: http.StatusUnprocessableEntity, Code: "invalid_labels",
			Message: fmt.Sprintf("%d of %d labels cannot be used, so none were stored", bad, len(inputs)),
			Details: details,
		}
	}
	return out, nil
}

func checkLabel(l store.NewLabel, level agreement.Level, now time.Time) string {
	for _, field := range []struct {
		name, value string
		limit       int
	}{
		{"item", l.Item, maxItemLength},
		{"annotator", l.Annotator, maxAnnotatorLength},
		{"label", l.Value, maxLabelLength},
	} {
		if message := checkText(field.name, field.value, field.limit); message != "" {
			return message
		}
	}
	if level.Numeric() {
		if _, err := agreement.ParseNumber(l.Value); err != nil {
			return fmt.Sprintf("label %q is not a number, which %s projects need", l.Value, level)
		}
	}
	switch {
	case l.LabeledAt.IsZero():
	case l.LabeledAt.Before(earliest):
		return "labeled_at is before the year 2000"
	case l.LabeledAt.After(now.Add(clockSkew)):
		return "labeled_at is in the future"
	}
	return ""
}

func checkText(name, value string, limit int) string {
	switch {
	case value == "":
		return name + " is required"
	case !utf8.ValidString(value):
		return name + " is not UTF-8 text"
	case utf8.RuneCountInString(value) > limit:
		return fmt.Sprintf("%s is longer than %d characters", name, limit)
	case strings.ContainsFunc(value, unicode.IsControl):
		return name + " contains a control character, such as a line break"
	}
	return ""
}

// readCSV reads the files that labelcheck reads: a header with item, annotator
// and label, in any order. An optional labeled_at column holds the time. Other
// columns are ignored, and rows with a blank label count as missing.
func readCSV(body io.Reader) ([]labelInput, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, readError(err)
	}
	// Excel starts its files with a byte order mark.
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\uFEFF"))))
	header, err := reader.Read()
	if err != nil {
		return nil, badRequest("the CSV needs a header row with item, annotator and label")
	}
	column := map[string]int{}
	for i, name := range header {
		column[strings.TrimSpace(name)] = i
	}
	for _, name := range []string{"item", "annotator", "label"} {
		if _, ok := column[name]; !ok {
			return nil, badRequest("the CSV has no column named " + name)
		}
	}
	timeColumn, hasTime := column["labeled_at"]

	var out []labelInput
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, badRequest("the CSV cannot be read: " + err.Error())
		}
		if strings.TrimSpace(row[column["label"]]) == "" {
			continue
		}
		line, _ := reader.FieldPos(0)
		in := labelInput{
			Item: row[column["item"]], Annotator: row[column["annotator"]],
			Label: text(row[column["label"]]), at: fmt.Sprintf("line %d", line),
		}
		if hasTime && strings.TrimSpace(row[timeColumn]) != "" {
			in.LabeledAt, err = time.Parse(time.RFC3339, strings.TrimSpace(row[timeColumn]))
			if err != nil {
				return nil, badRequest(in.at + ": labeled_at must look like 2026-12-28T09:30:00Z")
			}
		}
		out = append(out, in)
	}
}

// readJSON reads the whole body into out. Unknown fields are refused, because
// a misspelled labeled_at would otherwise be lost without a word.
func readJSON(w http.ResponseWriter, r *http.Request, out any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return readError(err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return badRequest("the body holds more than one JSON value")
	}
	return nil
}

func readError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &problem{
			status: http.StatusRequestEntityTooLarge, Code: "too_large",
			Message: fmt.Sprintf("the body is larger than %d MB", maxBody>>20),
		}
	}
	return badRequest("the body cannot be read: " + strings.TrimPrefix(err.Error(), "json: "))
}
