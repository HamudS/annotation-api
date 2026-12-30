package agreement

import (
	"math"
	"testing"
)

// The worked example with missing labels in Krippendorff (2011), "Computing
// Krippendorff's Alpha-Reliability": 4 observers, 12 units. Zero is missing.
var observers = [4][12]float64{
	{1, 2, 3, 3, 2, 1, 4, 1, 2, 0, 0, 0},
	{1, 2, 3, 3, 2, 2, 4, 1, 2, 5, 0, 3},
	{0, 3, 3, 3, 2, 3, 4, 2, 2, 5, 1, 0},
	{1, 2, 3, 3, 2, 4, 4, 1, 2, 5, 1, 0},
}

func publishedUnits() [][]float64 {
	units := make([][]float64, 12)
	for _, labels := range observers {
		for i, v := range labels {
			if v != 0 {
				units[i] = append(units[i], v)
			}
		}
	}
	return units
}

func near(t *testing.T, got *float64, want, within float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("got undefined, want %v", want)
	}
	if math.Abs(*got-want) > within {
		t.Fatalf("got %v, want %v", *got, want)
	}
}

func TestAlphaMatchesPublishedExample(t *testing.T) {
	for level, want := range map[Level]float64{Nominal: 0.743, Ordinal: 0.815, Interval: 0.849} {
		t.Run(string(level), func(t *testing.T) {
			near(t, KrippendorffAlpha(publishedUnits(), level), want, 0.0006)
		})
	}
}

func TestAlphaExtremes(t *testing.T) {
	near(t, KrippendorffAlpha([][]float64{{1, 1}, {2, 2}}, Nominal), 1, 0)
	if got := KrippendorffAlpha([][]float64{{1, 2}, {1, 2}}, Nominal); got == nil || *got >= 0 {
		t.Errorf("systematic disagreement should score below 0, got %v", got)
	}
	for _, units := range [][][]float64{{}, {{1}, {2}}, {{1, 1}, {1, 1}}} {
		if got := KrippendorffAlpha(units, Nominal); got != nil {
			t.Errorf("%v: want undefined, got %v", units, *got)
		}
	}
}

// Large values that differ a little are where a careless variance goes wrong.
func TestAlphaKeepsPrecisionFarFromZero(t *testing.T) {
	small := [][]float64{{1, 2}, {3, 3}, {5, 4}}
	large := [][]float64{{1e9 + 1, 1e9 + 2}, {1e9 + 3, 1e9 + 3}, {1e9 + 5, 1e9 + 4}}
	near(t, KrippendorffAlpha(large, Interval), *KrippendorffAlpha(small, Interval), 1e-9)
}

func TestKappa(t *testing.T) {
	// 20 both yes, 5 yes/no, 10 no/yes, 15 both no: observed 0.7, expected 0.5.
	var first, second []string
	add := func(n int, a, b string) {
		for range n {
			first, second = append(first, a), append(second, b)
		}
	}
	add(20, "y", "y")
	add(5, "y", "n")
	add(10, "n", "y")
	add(15, "n", "n")
	near(t, CohenKappa(first, second), 0.4, 1e-12)

	if CohenKappa([]string{}, []string{}) != nil {
		t.Error("no items: want undefined")
	}
	if CohenKappa([]string{"a", "a"}, []string{"a", "a"}) != nil {
		t.Error("one label only: want undefined")
	}
}

func TestItemAgreement(t *testing.T) {
	if ItemAgreement([]string{"a"}) != nil {
		t.Error("one label: want undefined")
	}
	near(t, ItemAgreement([]string{"a", "a"}), 1, 0)
	near(t, ItemAgreement([]string{"a", "b"}), 0, 0)
	near(t, ItemAgreement([]string{"a", "a", "b"}), 1.0/3, 1e-12)
}

func TestParseNumber(t *testing.T) {
	for text, want := range map[string]float64{"4": 4, "-2.5": -2.5, "٣": 3, "۴٫۵": 4.5} {
		if got, err := ParseNumber(text); err != nil || got != want {
			t.Errorf("%q: got %v, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "good", "nan", "inf", "1e999", "0x1p4", "1 2"} {
		if got, err := ParseNumber(text); err == nil {
			t.Errorf("%q: want an error, got %v", text, got)
		}
	}
}
