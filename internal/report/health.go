package report

import (
	"context"
	"errors"

	"agent-eval/internal/assessment"
	"agent-eval/internal/journal"
	"agent-eval/internal/model"
)

// FrozenHealth reads an inclusive journal prefix. after restricts emitted alerts
// to new transitions and leaves the health state based on the full prefix.
func FrozenHealth(ctx context.Context, store *journal.Store, through, after int64) (assessment.HealthReport, error) {
	head, err := store.Head(ctx)
	if err != nil {
		return assessment.HealthReport{}, err
	}
	if through < 0 || through > head {
		return assessment.HealthReport{}, ErrBoundary
	}
	if through == 0 {
		through = head
	}
	if after < 0 || after > through {
		return assessment.HealthReport{}, errors.New("alert cursor must be between zero and the snapshot sequence")
	}
	health := assessment.NewHealth(after)
	var last int64
	err = store.Walk(ctx, 0, through, func(row model.Row) {
		last = row.Seq
		health.Add(row)
	})
	if err != nil {
		return assessment.HealthReport{}, err
	}
	if last != through {
		return assessment.HealthReport{}, ErrBoundary
	}
	return health.Snapshot(through), nil
}
