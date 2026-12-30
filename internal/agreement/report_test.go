package agreement

import (
	"cmp"
	"encoding/json"
	"math"
	"os"
	"reflect"
	"slices"
	"testing"
)

// TestReportMatchesLabelcheck compares whole reports with the ones labelcheck
// gave for the same labels. testdata/golden.py makes the file.
func TestReportMatchesLabelcheck(t *testing.T) {
	data, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name   string
		Labels [][3]string
		Report json.RawMessage
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			var want Report
			if err := json.Unmarshal(c.Report, &want); err != nil {
				t.Fatal(err)
			}
			labels := make([]Label, len(c.Labels))
			for i, l := range c.Labels {
				labels[i] = Label{Item: l[0], Annotator: l[1], Value: l[2]}
			}
			got, err := Analyze(labels, want.Level, want.Threshold)
			if err != nil {
				t.Fatal(err)
			}
			// labelcheck leaves equally bad items in file order.
			byScoreThenName := func(a, b ItemResult) int {
				return cmp.Or(cmp.Compare(a.Agreement, b.Agreement), cmp.Compare(a.Item, b.Item))
			}
			slices.SortFunc(want.Flagged, byScoreThenName)
			slices.Sort(want.SingleLabelItems)
			if !alike(reflect.ValueOf(*got), reflect.ValueOf(want)) {
				t.Errorf("reports differ\n got %s\nwant %s", dump(got), dump(want))
			}

			// Also the JSON itself has to have the same fields.
			var gotFields, wantFields map[string]any
			_ = json.Unmarshal([]byte(dump(got)), &gotFields)
			_ = json.Unmarshal(c.Report, &wantFields)
			for name := range wantFields {
				if _, ok := gotFields[name]; !ok {
					t.Errorf("field %q is missing", name)
				}
			}
		})
	}
}

func dump(v any) string {
	out, _ := json.Marshal(v)
	return string(out)
}

// alike is reflect.DeepEqual with room for rounding in the numbers.
func alike(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Float64:
		return math.Abs(a.Float()-b.Float()) < 1e-9
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		return alike(a.Elem(), b.Elem())
	case reflect.Struct:
		for i := range a.NumField() {
			if !alike(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Slice:
		if a.Len() != b.Len() {
			return false
		}
		for i := range a.Len() {
			if !alike(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

func TestReportRefusesTextAtNumericLevels(t *testing.T) {
	_, err := Analyze([]Label{{Item: "1", Annotator: "a", Value: "good"}}, Interval, 0.67)
	if err == nil {
		t.Error("want an error")
	}
}

func TestEmptyReportHasNoNulls(t *testing.T) {
	report, err := Analyze(nil, Nominal, 0.67)
	if err != nil {
		t.Fatal(err)
	}
	if report.Alpha != nil || report.Flagged == nil || report.Pairs == nil || report.Confusions == nil {
		t.Errorf("unexpected report: %s", dump(report))
	}
}
