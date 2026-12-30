package agreement

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Drift statuses.
const (
	Drifting      = "drifting"
	Steady        = "steady"
	NotEnoughData = "not_enough_data"
)

// noiseLimit is how many standard errors a fall has to exceed before it counts.
// At 2.58, a steady annotator is rarely flagged by chance alone.
const noiseLimit = 2.58

// DriftOptions sets what counts as drifting.
type DriftOptions struct {
	AsOf     time.Time
	Window   time.Duration // the recent period, which ends at AsOf
	Baseline time.Duration // the period before the window
	MinItems int           // items needed in each period
	MinDrop  float64       // smallest fall in agreement that matters
}

// Period is an annotator's agreement with the others over a stretch of time.
type Period struct {
	Items     int      `json:"items"`
	Agreement *float64 `json:"agreement"`
}

// AnnotatorDrift compares an annotator's recent work with their own past.
type AnnotatorDrift struct {
	Annotator string   `json:"annotator"`
	Status    string   `json:"status"`
	Baseline  Period   `json:"baseline"`
	Recent    Period   `json:"recent"`
	Change    *float64 `json:"change"` // recent less baseline
}

// FindDrift finds the annotators whose agreement with the others has fallen.
//
// When one person drifts, everyone who shares items with them seems to drift
// too, because the disagreement counts against both sides. So the person with
// the largest fall is flagged first, their labels are set aside, and everyone
// else is measured again without them, until nobody left has fallen.
func FindDrift(labels []Label, level Level, opts DriftOptions) ([]AnnotatorDrift, error) {
	items, err := group(labels, level)
	if err != nil {
		return nil, err
	}
	const tie = 1e-9
	out := []AnnotatorDrift{}
	setAside := map[string]bool{}
	for {
		round := measure(items, opts, setAside)
		worst := 0.0
		for _, a := range round {
			if a.Status == Drifting {
				worst = min(worst, *a.Change)
			}
		}
		if worst == 0 {
			out = append(out, round...)
			break
		}
		for _, a := range round {
			// Two people who only share items with each other fall by the same
			// amount. Nothing says who changed, so both are flagged.
			if a.Status == Drifting && *a.Change <= worst+tie {
				out = append(out, a)
				setAside[a.Annotator] = true
			}
		}
	}
	slices.SortStableFunc(out, func(a, b AnnotatorDrift) int {
		order := map[string]int{Drifting: 0, Steady: 1, NotEnoughData: 2}
		return cmp.Or(cmp.Compare(order[a.Status], order[b.Status]),
			compareScores(a.Change, b.Change), cmp.Compare(a.Annotator, b.Annotator))
	})
	return out, nil
}

func measure(items []item, opts DriftOptions, setAside map[string]bool) []AnnotatorDrift {
	type periods struct{ baseline, recent []float64 }
	recentFrom := opts.AsOf.Add(-opts.Window)
	baselineFrom := recentFrom.Add(-opts.Baseline)

	people := map[string]*periods{}
	for _, it := range items {
		for i, l := range it.labels {
			if setAside[l.Annotator] {
				continue
			}
			p := people[l.Annotator]
			if p == nil {
				p = &periods{}
				people[l.Annotator] = p
			}
			share := it.shareWithOthers(i, setAside)
			switch {
			case share < 0 || l.FirstAt.After(opts.AsOf) || !l.FirstAt.After(baselineFrom):
			case l.FirstAt.After(recentFrom):
				p.recent = append(p.recent, share)
			default:
				p.baseline = append(p.baseline, share)
			}
		}
	}

	out := make([]AnnotatorDrift, 0, len(people))
	for name, p := range people {
		a := AnnotatorDrift{
			Annotator: name,
			Status:    NotEnoughData,
			Baseline:  Period{len(p.baseline), mean(p.baseline)},
			Recent:    Period{len(p.recent), mean(p.recent)},
		}
		if a.Baseline.Agreement != nil && a.Recent.Agreement != nil {
			change := *a.Recent.Agreement - *a.Baseline.Agreement
			a.Change = &change
			if a.Baseline.Items >= opts.MinItems && a.Recent.Items >= opts.MinItems {
				a.Status = Steady
				noise := math.Sqrt(squaredError(p.baseline) + squaredError(p.recent))
				if change < 0 && -change >= opts.MinDrop && -change > noiseLimit*noise {
					a.Status = Drifting
				}
			}
		}
		out = append(out, a)
	}
	return out
}

// squaredError is the squared standard error of the mean.
func squaredError(values []float64) float64 {
	n := float64(len(values))
	if n < 2 {
		return 0
	}
	// squaredDistances is 2n times the sum of squares around the mean.
	return squaredDistances(values) / (2 * n) / (n - 1) / n
}
