package agreement

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"
)

var (
	today   = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	options = DriftOptions{
		AsOf: today, Window: 7 * 24 * time.Hour, Baseline: 28 * 24 * time.Hour,
		MinItems: 20, MinDrop: 0.1,
	}
)

// team makes 35 days of labels, 10 items a day with everyone on every item.
// mistakes gives the chance of a wrong label for a person on a day, where day 0
// is the oldest and days 28 to 34 are the recent window.
func team(seed uint64, people []string, mistakes func(person string, day int) float64) []Label {
	rng := rand.New(rand.NewPCG(seed, 1))
	var labels []Label
	for day := range 35 {
		for n := range 10 {
			at := today.Add(-time.Duration(35-day)*24*time.Hour + time.Hour)
			for _, person := range people {
				value := "right"
				if rng.Float64() < mistakes(person, day) {
					value = fmt.Sprint("wrong", rng.IntN(3))
				}
				labels = append(labels, Label{fmt.Sprintf("%02d-%02d", day, n), person, value, at})
			}
		}
	}
	return labels
}

func statuses(t *testing.T, labels []Label, opts DriftOptions) map[string]string {
	t.Helper()
	found, err := FindDrift(labels, Nominal, opts)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, a := range found {
		if _, twice := out[a.Annotator]; twice {
			t.Fatalf("%s is listed twice", a.Annotator)
		}
		out[a.Annotator] = a.Status
	}
	return out
}

func expect(t *testing.T, got map[string]string, want map[string]string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) { // maps print in key order
		t.Errorf("got %v, want %v", got, want)
	}
}

func benSlips(person string, day int) float64 {
	if person == "ben" && day >= 28 {
		return 0.6
	}
	return 0.05
}

func TestOnlyThePersonWhoDriftsIsFlagged(t *testing.T) {
	labels := team(1, []string{"amina", "ben", "sara"}, benSlips)

	// Measured the plain way, everyone who works with ben falls as well.
	items, _ := group(labels, Nominal)
	fell := 0
	for _, a := range measure(items, options, nil) {
		if a.Status == Drifting {
			fell++
		}
	}
	if fell != 3 {
		t.Fatalf("the test needs all 3 to look like they drift at first, got %d", fell)
	}
	expect(t, statuses(t, labels, options),
		map[string]string{"amina": Steady, "ben": Drifting, "sara": Steady})
}

func TestTwoPeopleWhoDriftAreBothFound(t *testing.T) {
	labels := team(2, []string{"amina", "ben", "dawit", "lina", "sara"}, func(person string, day int) float64 {
		if (person == "ben" || person == "lina") && day >= 28 {
			return 0.7
		}
		return 0.05
	})
	expect(t, statuses(t, labels, options), map[string]string{
		"amina": Steady, "ben": Drifting, "dawit": Steady, "lina": Drifting, "sara": Steady,
	})
}

func TestTwoPeopleAloneCannotBeToldApart(t *testing.T) {
	labels := team(3, []string{"amina", "ben"}, benSlips)
	expect(t, statuses(t, labels, options), map[string]string{"amina": Drifting, "ben": Drifting})
}

func TestDriftDependsOnTheMoment(t *testing.T) {
	labels := team(1, []string{"amina", "ben", "sara"}, benSlips)
	before := options
	before.AsOf = today.Add(-7 * 24 * time.Hour)
	for name, status := range statuses(t, labels, before) {
		if status != Steady {
			t.Errorf("a week earlier %s was %s", name, status)
		}
	}
}

func TestTooFewItemsGiveNoVerdict(t *testing.T) {
	strict := options
	strict.MinItems = 1000
	for name, status := range statuses(t, team(1, []string{"amina", "ben", "sara"}, benSlips), strict) {
		if status != NotEnoughData {
			t.Errorf("%s is %s", name, status)
		}
	}
	alone := []Label{{"1", "amina", "x", today}}
	expect(t, statuses(t, alone, options), map[string]string{"amina": NotEnoughData})
}

func TestSteadyTeamsAreRarelyFlagged(t *testing.T) {
	const teams = 300
	flagged := 0
	for seed := range uint64(teams) {
		labels := team(100+seed, []string{"amina", "ben", "sara"}, func(string, int) float64 { return 0.2 })
		for _, status := range statuses(t, labels, options) {
			if status == Drifting {
				flagged++
				break
			}
		}
	}
	t.Logf("%d of %d steady teams had someone flagged", flagged, teams)
	if flagged > teams*3/100 {
		t.Errorf("%d of %d steady teams had someone flagged", flagged, teams)
	}
}

func TestHistoryBuckets(t *testing.T) {
	sunday := time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC)
	monday := sunday.Add(2 * time.Hour)
	labels := []Label{
		{"1", "amina", "x", sunday}, {"1", "ben", "x", sunday},
		{"2", "amina", "x", sunday}, {"2", "ben", "y", monday},
		{"3", "amina", "x", monday}, // nobody to compare with
	}
	h, err := BuildHistory(labels, Nominal, Week)
	if err != nil {
		t.Fatal(err)
	}
	week1 := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	week2 := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	want := History{
		Overall: []Point{{week1, 1, 1}, {week2, 1, 0}},
		ByAnnotator: []AnnotatorHistory{
			{"amina", []Point{{week1, 2, 0.5}}},
			{"ben", []Point{{week1, 1, 1}, {week2, 1, 0}}},
		},
	}
	if dump(h) != dump(want) {
		t.Errorf("got %s\nwant %s", dump(h), dump(want))
	}
}
