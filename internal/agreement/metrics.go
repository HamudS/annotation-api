// Package agreement measures how far annotators agree.
//
// The metrics follow the same definitions as labelcheck
// (https://github.com/HamudS/labelcheck), so both give the same numbers for the
// same labels. A score of 1 is perfect agreement and 0 is what chance alone
// would give. Functions return nil where a score is undefined.
package agreement

import (
	"cmp"
	"slices"
)

// Level says how labels relate to each other.
type Level string

// The supported levels of measurement.
const (
	Nominal  Level = "nominal"  // categories
	Ordinal  Level = "ordinal"  // ranks, such as ratings
	Interval Level = "interval" // measurements
)

// Valid reports whether the level is a supported one.
func (l Level) Valid() bool {
	return l == Nominal || l == Ordinal || l == Interval
}

// Numeric reports whether labels at this level have to be numbers.
func (l Level) Numeric() bool { return l == Ordinal || l == Interval }

func counts[T cmp.Ordered](values []T) map[T]int {
	out := make(map[T]int, len(values))
	for _, v := range values {
		out[v]++
	}
	return out
}

// ItemAgreement is the share of annotator pairs that chose the same label for
// one item. It is nil for fewer than two labels.
func ItemAgreement[T cmp.Ordered](labels []T) *float64 {
	n := len(labels)
	if n < 2 {
		return nil
	}
	agreeing := 0
	for _, c := range counts(labels) {
		agreeing += c * (c - 1)
	}
	score := float64(agreeing) / float64(n*(n-1))
	return &score
}

// CohenKappa compares two annotators who labeled the same items in the same
// order. It is nil without items, or when both always gave the same one label.
func CohenKappa[T cmp.Ordered](first, second []T) *float64 {
	n := len(first)
	if n == 0 || n != len(second) {
		return nil
	}
	same := 0
	for i := range first {
		if first[i] == second[i] {
			same++
		}
	}
	countsB := counts(second)
	chance := 0
	for label, c := range counts(first) {
		chance += c * countsB[label]
	}
	// Compare whole counts, so that rounding cannot hide an undefined score.
	if chance == n*n {
		return nil
	}
	observed := float64(same) / float64(n)
	expected := float64(chance) / float64(n*n)
	score := (observed - expected) / (1 - expected)
	return &score
}

// KrippendorffAlpha scores any number of annotators, with missing labels
// allowed. Each unit holds the labels given to one item, and units with fewer
// than two labels are ignored. At the nominal level the values are only
// compared for equality.
//
// It runs in time proportional to the number of labels. Comparing every pair
// of distinct labels, as the textbook formula does, would be slow for
// measurements, where nearly every label is distinct.
func KrippendorffAlpha(units [][]float64, level Level) *float64 {
	totals := map[float64]int{}
	n := 0
	for _, unit := range units {
		if len(unit) < 2 {
			continue
		}
		for _, v := range unit {
			totals[v]++
			n++
		}
	}
	if len(totals) < 2 {
		return nil
	}

	var observed, expected float64
	if level == Nominal {
		// Ordered pairs that differ: all of them, less the ones that match.
		differing := func(counts map[float64]int, n int) float64 {
			pairs := n * n
			for _, c := range counts {
				pairs -= c * c
			}
			return float64(pairs)
		}
		for _, unit := range units {
			if len(unit) >= 2 {
				observed += differing(counts(unit), len(unit)) / float64(len(unit)-1)
			}
		}
		expected = differing(totals, n)
	} else {
		position := func(v float64) float64 { return v }
		if level == Ordinal {
			position = ranks(totals)
		}
		var all []float64
		for _, unit := range units {
			if len(unit) < 2 {
				continue
			}
			placed := make([]float64, len(unit))
			for i, v := range unit {
				placed[i] = position(v)
			}
			observed += squaredDistances(placed) / float64(len(unit)-1)
			all = append(all, placed...)
		}
		expected = squaredDistances(all)
	}
	score := 1 - float64(n-1)*observed/expected
	return &score
}

// ranks places each label at the middle of the labels that share its rank, so
// two ranks are as far apart as the number of labels between them.
func ranks(totals map[float64]int) func(float64) float64 {
	values := make([]float64, 0, len(totals))
	for v := range totals {
		values = append(values, v)
	}
	slices.Sort(values)
	midpoint := make(map[float64]float64, len(values))
	below := 0.0
	for _, v := range values {
		size := float64(totals[v])
		midpoint[v] = below + size/2
		below += size
	}
	return func(v float64) float64 { return midpoint[v] }
}

// squaredDistances sums (a-b)² over all ordered pairs, which equals twice the
// count times the sum of squares around the mean.
func squaredDistances(values []float64) float64 {
	mean := 0.0
	for i, v := range values {
		mean += (v - mean) / float64(i+1)
	}
	sum := 0.0
	for _, v := range values {
		sum += (v - mean) * (v - mean)
	}
	return 2 * float64(len(values)) * sum
}
