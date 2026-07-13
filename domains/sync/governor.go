package sync

import (
	"context"
	"errors"
	"fmt"
	stdsync "sync"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

const MinCallInterval = 150 * time.Millisecond

// Clock is the single time seam used by sync. Governor normalizes every value
// to the fixed KST location before applying date and quota boundaries.
type Clock interface {
	Now() time.Time
	Sleep(context.Context, time.Duration) error
}

// SystemClock is the production clock. KST has no daylight-saving changes.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now().In(KST) }

func (SystemClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// StopReason describes resumable conditions that are normal sync outcomes.
type StopReason string

const (
	StopBudget      StopReason = "budget"
	StopQuota       StopReason = "quota"
	StopMaintenance StopReason = "maintenance"
)

// StopError is returned for a normal, resumable stop. Commands should render
// its reason in the run summary and exit successfully.
type StopError struct {
	Reason StopReason
	Err    error
}

func (e *StopError) Error() string {
	if e == nil {
		return "sync stopped"
	}
	if e.Err != nil {
		return fmt.Sprintf("sync stopped (%s): %v", e.Reason, e.Err)
	}
	return fmt.Sprintf("sync stopped (%s)", e.Reason)
}

func (e *StopError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func StopReasonOf(err error) (StopReason, bool) {
	var stop *StopError
	if !errors.As(err, &stop) {
		return "", false
	}
	return stop.Reason, true
}

// Governor owns API-attempt ordering for one runner. State itself remains a
// shared pointer owned by the runner so cursor and quota can never diverge into
// competing snapshots.
type Governor struct {
	store  *FileStore
	state  *State
	budget int
	clock  Clock

	mu        stdsync.Mutex
	lastStart time.Time
	hasStart  bool
}

func NewGovernor(store *FileStore, state *State, budget int, clock Clock) (*Governor, error) {
	if store == nil {
		return nil, errors.New("nil sync file store")
	}
	if state == nil {
		return nil, errors.New("nil sync state")
	}
	if budget < 1 || budget > 20_000 {
		return nil, fmt.Errorf("sync budget must be 1..20000, got %d", budget)
	}
	if clock == nil {
		clock = SystemClock{}
	}
	return &Governor{store: store, state: state, budget: budget, clock: clock}, nil
}

// Do executes an arbitrary single-API-call closure under the daily budget,
// persistence, spacing, retry, and normal-stop policy. Retryable failures are
// attempted at most once more; every attempt is separately persisted first.
func (g *Governor) Do(ctx context.Context, call func(context.Context) error) error {
	if call == nil {
		return errors.New("nil governed call")
	}
	if g == nil || g.store == nil || g.state == nil || g.clock == nil {
		return errors.New("uninitialized governor")
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	for attempt := 0; attempt < 2; attempt++ {
		if err := g.prepareAttempt(ctx); err != nil {
			return err
		}
		err := call(ctx)
		if err == nil {
			return nil
		}
		switch {
		case transport.IsQuota(err):
			return &StopError{Reason: StopQuota, Err: err}
		case transport.IsMaintenance(err):
			return &StopError{Reason: StopMaintenance, Err: err}
		case transport.IsKeyError(err):
			return err
		case attempt == 0 && transport.IsRetryable(err):
			continue
		default:
			return err
		}
	}
	panic("unreachable")
}

func (g *Governor) prepareAttempt(ctx context.Context) error {
	now := g.now()
	if g.hasStart {
		wait := MinCallInterval - now.Sub(g.lastStart)
		if wait > 0 {
			if err := g.clock.Sleep(ctx, wait); err != nil {
				return err
			}
			now = g.now()
		}
	}

	oldQuota := g.state.Quota
	today := formatDate(now)
	if g.state.Quota.Date != today {
		g.state.Quota.Date = today
		g.state.Quota.Used = 0
	}
	g.state.Quota.Budget = g.budget

	if g.state.Quota.Used >= g.budget {
		if g.state.Quota != oldQuota {
			if err := g.store.SaveState(g.state, now); err != nil {
				g.state.Quota = oldQuota
				return err
			}
		}
		return &StopError{Reason: StopBudget}
	}

	g.state.Quota.Used++
	if err := g.store.SaveState(g.state, now); err != nil {
		g.state.Quota = oldQuota
		return err
	}
	// Record the start immediately before handing control to the closure. Real
	// file I/O time therefore increases (never decreases) the observed spacing.
	g.lastStart = g.now()
	g.hasStart = true
	return nil
}

func (g *Governor) now() time.Time { return g.clock.Now().In(KST) }
