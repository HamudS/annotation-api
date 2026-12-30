// Package demo makes up sample data to try the service with. The people, the
// items and the labels are all invented.
package demo

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/HamudS/annotation-api/internal/agreement"
	"github.com/HamudS/annotation-api/internal/api"
	"github.com/HamudS/annotation-api/internal/store"
)

// Project is the name of the sample project.
const Project = "sample-data"

// Drifter is the invented annotator whose labels get worse in the last week.
const Drifter = "ben"

var annotators = []string{"amina", "ben", "dawit", "lina", "sara"}

const (
	days        = 35
	itemsPerDay = 24
	perItem     = 3 // annotators on each item
)

// Labels makes five weeks of sentiment labels that end just before now. The
// same now always gives the same labels.
func Labels(now time.Time) []store.NewLabel {
	rng := rand.New(rand.NewPCG(7, 35))
	kinds := []string{"positive", "negative", "neutral"}
	var out []store.NewLabel
	for day := range days {
		for n := range itemsPerDay {
			at := now.Add(-time.Duration(days-day)*24*time.Hour + time.Duration(n)*20*time.Minute)
			truth := kinds[rng.IntN(len(kinds))]
			for _, person := range rng.Perm(len(annotators))[:perItem] {
				mistakes := 0.07
				if annotators[person] == Drifter && day >= days-7 {
					mistakes = 0.2 + 0.07*float64(day-(days-7))
				}
				label := truth
				if rng.Float64() < mistakes {
					label = confused(truth, rng)
				}
				out = append(out, store.NewLabel{
					Item:      fmt.Sprintf("review-%04d", day*itemsPerDay+n+1),
					Annotator: annotators[person],
					Value:     label,
					LabeledAt: at.Add(time.Duration(rng.IntN(900)) * time.Second).Truncate(time.Second),
				})
			}
		}
	}
	return out
}

// confused picks a wrong label. Mixing up a clear opinion with neutral is more
// common than mixing up positive with negative.
func confused(truth string, rng *rand.Rand) string {
	switch {
	case truth == "neutral" && rng.IntN(2) == 0:
		return "positive"
	case truth == "neutral":
		return "negative"
	case rng.IntN(5) > 0:
		return "neutral"
	case truth == "positive":
		return "negative"
	}
	return "positive"
}

// Load replaces the sample project with fresh data and returns its key.
func Load(ctx context.Context, db *store.Store, now time.Time) (string, error) {
	old, err := db.Project(ctx, Project)
	if err == nil {
		err = db.DeleteProject(ctx, old.ID)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	key, hash := api.NewKey()
	p, err := db.CreateProject(ctx, store.Project{
		Slug: Project, Level: agreement.Nominal, Threshold: 0.67, KeyHash: hash,
	})
	if err != nil {
		return "", err
	}
	_, err = db.AddLabels(ctx, p.ID, Labels(now), now)
	return key, err
}
