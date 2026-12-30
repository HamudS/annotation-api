package agreement

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Label is what one annotator currently says about one item.
type Label struct {
	Item      string
	Annotator string
	Value     string
	// FirstAt is when the annotator first labeled the item. A later correction
	// changes Value and leaves FirstAt alone.
	FirstAt time.Time
}

// ErrNotNumber is returned for a label that a numeric level cannot use.
var ErrNotNumber = errors.New("not a number")

// ParseNumber reads a label at a numeric level. Arabic-Indic and Persian
// digits are accepted beside 0 to 9.
func ParseNumber(label string) (float64, error) {
	western := strings.Map(func(r rune) rune {
		switch {
		case r >= '٠' && r <= '٩':
			return r - '٠' + '0'
		case r >= '۰' && r <= '۹':
			return r - '۰' + '0'
		case r == '٫':
			return '.'
		}
		return r
	}, label)
	number, err := strconv.ParseFloat(western, 64)
	if err != nil || math.IsInf(number, 0) || math.IsNaN(number) || strings.ContainsAny(western, "xX") {
		return 0, ErrNotNumber
	}
	return number, nil
}

// item is one item with its labels. values holds the labels in a form that can
// be compared at the project's level.
type item struct {
	id     string
	labels []Label
	values []float64
}

// group sorts labels into items, both in order of their names.
func group(labels []Label, level Level) ([]item, error) {
	sorted := slices.Clone(labels)
	slices.SortFunc(sorted, func(a, b Label) int {
		return cmp.Or(cmp.Compare(a.Item, b.Item), cmp.Compare(a.Annotator, b.Annotator))
	})
	codes := map[string]float64{} // stands in for the text of nominal labels
	var items []item
	for _, l := range sorted {
		var value float64
		if level.Numeric() {
			number, err := ParseNumber(l.Value)
			if err != nil {
				return nil, err
			}
			value = number
		} else {
			code, seen := codes[l.Value]
			if !seen {
				code = float64(len(codes))
				codes[l.Value] = code
			}
			value = code
		}
		if len(items) == 0 || items[len(items)-1].id != l.Item {
			items = append(items, item{id: l.Item})
		}
		last := &items[len(items)-1]
		last.labels = append(last.labels, l)
		last.values = append(last.values, value)
	}
	return items, nil
}

func mean(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	sum /= float64(len(values))
	return &sum
}
