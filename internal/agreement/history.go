package agreement

import (
	"cmp"
	"slices"
	"time"
)

// Bucket is the length of one step in a history.
type Bucket string

// The supported buckets. Both start at midnight UTC, and weeks on a Monday.
const (
	Day  Bucket = "day"
	Week Bucket = "week"
)

// Valid reports whether the bucket is a supported one.
func (b Bucket) Valid() bool { return b == Day || b == Week }

func (b Bucket) start(t time.Time) time.Time {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if b == Week {
		day = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	}
	return day
}

// Point is the average agreement in one bucket.
type Point struct {
	Start     time.Time `json:"start"`
	Items     int       `json:"items"`
	Agreement float64   `json:"agreement"`
}

// AnnotatorHistory is one annotator's agreement with the others over time.
type AnnotatorHistory struct {
	Annotator string  `json:"annotator"`
	Points    []Point `json:"points"`
}

// History is agreement over time. Buckets without shared items are left out.
type History struct {
	Overall     []Point            `json:"overall"`
	ByAnnotator []AnnotatorHistory `json:"by_annotator"`
}

// BuildHistory works out agreement over time. An annotator's score counts in
// the bucket where they first labeled the item, and an item's own score in the
// bucket where its last annotator joined.
func BuildHistory(labels []Label, level Level, bucket Bucket) (*History, error) {
	items, err := group(labels, level)
	if err != nil {
		return nil, err
	}
	overall := map[time.Time][]float64{}
	people := map[string]map[time.Time][]float64{}
	for _, it := range items {
		score := ItemAgreement(it.values)
		if score == nil {
			continue
		}
		var last time.Time
		for i, l := range it.labels {
			if l.FirstAt.After(last) {
				last = l.FirstAt
			}
			if people[l.Annotator] == nil {
				people[l.Annotator] = map[time.Time][]float64{}
			}
			at := bucket.start(l.FirstAt)
			people[l.Annotator][at] = append(people[l.Annotator][at], it.shareWithOthers(i, nil))
		}
		at := bucket.start(last)
		overall[at] = append(overall[at], *score)
	}

	out := &History{Overall: points(overall), ByAnnotator: []AnnotatorHistory{}}
	for name, buckets := range people {
		out.ByAnnotator = append(out.ByAnnotator, AnnotatorHistory{name, points(buckets)})
	}
	slices.SortFunc(out.ByAnnotator, func(a, b AnnotatorHistory) int {
		return cmp.Compare(a.Annotator, b.Annotator)
	})
	return out, nil
}

func points(buckets map[time.Time][]float64) []Point {
	out := make([]Point, 0, len(buckets))
	for start, scores := range buckets {
		out = append(out, Point{start, len(scores), *mean(scores)})
	}
	slices.SortFunc(out, func(a, b Point) int { return a.Start.Compare(b.Start) })
	return out
}
