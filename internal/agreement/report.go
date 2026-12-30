package agreement

import (
	"cmp"
	"slices"
)

// Report is the state of a project. Its fields and values are the ones that
// labelcheck writes with --format json.
type Report struct {
	Level            Level             `json:"level"`
	Threshold        float64           `json:"threshold"`
	Items            int               `json:"items"`
	Annotators       int               `json:"annotators"`
	Labels           int               `json:"labels"`
	Alpha            *float64          `json:"alpha"`
	PercentAgreement *float64          `json:"percent_agreement"`
	Flagged          []ItemResult      `json:"flagged"`
	SingleLabelItems []string          `json:"single_label_items"`
	ByAnnotator      []AnnotatorResult `json:"by_annotator"`
	Pairs            []PairResult      `json:"pairs"`
	Confusions       []Confusion       `json:"confusions"`
}

// ItemResult is an item that people disagreed on.
type ItemResult struct {
	Item      string            `json:"item"`
	Labels    map[string]string `json:"labels"`
	Agreement float64           `json:"agreement"`
	Majority  *string           `json:"majority"` // nil when labels tie for first place
}

// AnnotatorResult compares one annotator with everyone else.
type AnnotatorResult struct {
	Annotator string   `json:"annotator"`
	Labeled   int      `json:"labeled"`
	Agreement *float64 `json:"agreement"` // average agreement with the others on shared items
}

// PairResult compares two annotators on the items that both labeled.
type PairResult struct {
	First  string   `json:"first"`
	Second string   `json:"second"`
	Shared int      `json:"shared"`
	Kappa  *float64 `json:"kappa"`
}

// Confusion counts how often two labels were given to the same item.
type Confusion struct {
	Labels [2]string `json:"labels"`
	Count  int       `json:"count"`
}

// Analyze scores the labels. Items whose agreement is below threshold are
// flagged, worst first.
func Analyze(labels []Label, level Level, threshold float64) (*Report, error) {
	items, err := group(labels, level)
	if err != nil {
		return nil, err
	}
	report := &Report{
		Level: level, Threshold: threshold, Items: len(items), Labels: len(labels),
		Flagged: []ItemResult{}, SingleLabelItems: []string{},
		ByAnnotator: []AnnotatorResult{}, Pairs: []PairResult{}, Confusions: []Confusion{},
	}

	labeled := map[string]int{}
	shares := map[string][]float64{}
	shared := map[[2]string][2][]float64{}
	confusions := map[[2]string]int{}
	units := make([][]float64, 0, len(items))
	var scores []float64

	for _, it := range items {
		units = append(units, it.values)
		for _, l := range it.labels {
			labeled[l.Annotator]++
		}
		score := ItemAgreement(it.values)
		if score == nil {
			report.SingleLabelItems = append(report.SingleLabelItems, it.id)
			continue
		}
		scores = append(scores, *score)
		if *score < threshold {
			report.Flagged = append(report.Flagged, it.result(*score))
		}
		for i, a := range it.labels {
			shares[a.Annotator] = append(shares[a.Annotator], it.shareWithOthers(i, nil))
			for j := i + 1; j < len(it.labels); j++ {
				b := it.labels[j]
				pair := [2]string{a.Annotator, b.Annotator}
				both := shared[pair]
				both[0] = append(both[0], it.values[i])
				both[1] = append(both[1], it.values[j])
				shared[pair] = both
				if it.values[i] != it.values[j] {
					confusions[[2]string{min(a.Value, b.Value), max(a.Value, b.Value)}]++
				}
			}
		}
	}

	report.Annotators = len(labeled)
	report.Alpha = KrippendorffAlpha(units, level)
	report.PercentAgreement = mean(scores)
	slices.SortStableFunc(report.Flagged, func(a, b ItemResult) int {
		return cmp.Compare(a.Agreement, b.Agreement)
	})

	people := make([]string, 0, len(labeled))
	for person := range labeled {
		people = append(people, person)
	}
	slices.Sort(people)
	for i, a := range people {
		report.ByAnnotator = append(report.ByAnnotator, AnnotatorResult{a, labeled[a], mean(shares[a])})
		for _, b := range people[i+1:] {
			both := shared[[2]string{a, b}]
			report.Pairs = append(report.Pairs, PairResult{a, b, len(both[0]), CohenKappa(both[0], both[1])})
		}
	}
	slices.SortStableFunc(report.ByAnnotator, func(a, b AnnotatorResult) int {
		return compareScores(a.Agreement, b.Agreement)
	})

	for pair, count := range confusions {
		report.Confusions = append(report.Confusions, Confusion{pair, count})
	}
	slices.SortFunc(report.Confusions, func(a, b Confusion) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count),
			cmp.Compare(a.Labels[0], b.Labels[0]), cmp.Compare(a.Labels[1], b.Labels[1]))
	})
	return report, nil
}

// compareScores puts the lowest score first and undefined ones last.
func compareScores(a, b *float64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}

func (it item) result(score float64) ItemResult {
	out := ItemResult{Item: it.id, Labels: make(map[string]string, len(it.labels)), Agreement: score}
	texts := make([]string, len(it.labels))
	for i, l := range it.labels {
		out.Labels[l.Annotator] = l.Value
		texts[i] = l.Value
	}
	best, tied := 0, false
	for text, c := range counts(texts) {
		switch {
		case c > best:
			best, tied, out.Majority = c, false, &text
		case c == best:
			tied = true
		}
	}
	if tied {
		out.Majority = nil
	}
	return out
}

// shareWithOthers is the share of the other annotators on an item who gave the
// same label as annotator i. People in without are left out. It is -1 when
// nobody is left to compare with.
func (it item) shareWithOthers(i int, without map[string]bool) float64 {
	same, others := 0, 0
	for j, l := range it.labels {
		if j == i || without[l.Annotator] {
			continue
		}
		others++
		if it.values[i] == it.values[j] {
			same++
		}
	}
	if others == 0 {
		return -1
	}
	return float64(same) / float64(others)
}
