package sync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

type fakeClock struct {
	now      time.Time
	sleeps   []time.Duration
	sleepErr error
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if c.sleepErr != nil {
		return c.sleepErr
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

func governorState(date string, used, budget int) *State {
	return &State{
		Version: StateVersion,
		Cursor:  "20260709",
		Quota:   QuotaState{Date: date, Used: used, Budget: budget},
	}
}

func newTestGovernor(t *testing.T, state *State, budget int, clock Clock) (*Governor, *FileStore) {
	t.Helper()
	store := newTestStore(t)
	g, err := NewGovernor(store, state, budget, clock)
	if err != nil {
		t.Fatal(err)
	}
	return g, store
}

func TestGovernorPersistsIncrementBeforeAttemptAndResetsKSTDay(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 7, 10, 8, 0, 0, 0, time.UTC)} // 17:00 KST
	state := governorState("20260709", 99, 100)
	g, store := newTestGovernor(t, state, 3, clock)
	called := false

	err := g.Do(context.Background(), func(context.Context) error {
		called = true
		if state.Cursor != "20260709" || state.Quota.Date != "20260710" || state.Quota.Used != 1 || state.Quota.Budget != 3 {
			t.Fatalf("shared state not prepared before call: %+v", state)
		}
		onDisk, err := store.LoadState(clock.Now())
		if err != nil {
			t.Fatalf("state was not persisted before call: %v", err)
		}
		if *onDisk != *state {
			t.Fatalf("disk=%+v memory=%+v", onDisk, state)
		}
		return nil
	})
	if err != nil || !called {
		t.Fatalf("called=%v err=%v", called, err)
	}
}

func TestGovernorSpacesStartsAndRetriesOnlyOnce(t *testing.T) {
	clock := &fakeClock{now: testNow()}
	state := governorState("20260710", 0, 10)
	g, _ := newTestGovernor(t, state, 10, clock)
	var starts []time.Time

	err := g.Do(context.Background(), func(context.Context) error {
		starts = append(starts, clock.Now())
		return &transport.APIError{Status: "900", Message: "temporary"}
	})
	if err == nil || !transport.IsRetryable(err) {
		t.Fatalf("want final retryable error, got %v", err)
	}
	if len(starts) != 2 || state.Quota.Used != 2 {
		t.Fatalf("starts=%v state=%+v", starts, state)
	}
	if got := starts[1].Sub(starts[0]); got != MinCallInterval {
		t.Fatalf("start spacing=%s want %s", got, MinCallInterval)
	}
	if len(clock.sleeps) != 1 || clock.sleeps[0] != MinCallInterval {
		t.Fatalf("sleeps=%v", clock.sleeps)
	}
}

func TestGovernorResetsQuotaAgainWhenRetryCrossesKSTMidnight(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 7, 10, 23, 59, 59, 900_000_000, KST)}
	state := governorState("20260710", 7, 20)
	g, store := newTestGovernor(t, state, 20, clock)
	calls := 0

	err := g.Do(context.Background(), func(context.Context) error {
		calls++
		if calls == 1 {
			return &transport.APIError{Status: "900", Message: "temporary"}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || state.Quota.Date != "20260711" || state.Quota.Used != 1 {
		t.Fatalf("calls=%d state=%+v", calls, state)
	}
	onDisk, err := store.LoadState(clock.Now())
	if err != nil || *onDisk != *state {
		t.Fatalf("disk=%+v memory=%+v err=%v", onDisk, state, err)
	}
}

func TestGovernorBudgetIsNormalStopWithoutCalling(t *testing.T) {
	clock := &fakeClock{now: testNow()}
	state := governorState("20260710", 1, 2)
	g, _ := newTestGovernor(t, state, 2, clock)
	calls := 0
	if err := g.Do(context.Background(), func(context.Context) error { calls++; return nil }); err != nil {
		t.Fatal(err)
	}
	err := g.Do(context.Background(), func(context.Context) error { calls++; return nil })
	reason, ok := StopReasonOf(err)
	if !ok || reason != StopBudget {
		t.Fatalf("stop=%q ok=%v err=%v", reason, ok, err)
	}
	if calls != 1 || state.Quota.Used != 2 {
		t.Fatalf("calls=%d state=%+v", calls, state)
	}
}

func TestGovernorQuotaAndMaintenanceAreNormalStopsButKeyIsFatal(t *testing.T) {
	tests := []struct {
		name       string
		status     string
		wantReason StopReason
		wantFatal  bool
	}{
		{name: "quota", status: "020", wantReason: StopQuota},
		{name: "maintenance", status: "800", wantReason: StopMaintenance},
		{name: "key", status: "010", wantFatal: true},
		{name: "temporary key lock", status: "901", wantFatal: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clock := &fakeClock{now: testNow()}
			state := governorState("20260710", 0, 10)
			g, _ := newTestGovernor(t, state, 10, clock)
			calls := 0
			err := g.Do(context.Background(), func(context.Context) error {
				calls++
				return &transport.APIError{Status: tc.status, Message: "x"}
			})
			reason, normal := StopReasonOf(err)
			if tc.wantFatal {
				if normal || !transport.IsKeyError(err) {
					t.Fatalf("want fatal key error, reason=%q err=%v", reason, err)
				}
			} else if !normal || reason != tc.wantReason {
				t.Fatalf("reason=%q normal=%v err=%v", reason, normal, err)
			}
			if calls != 1 || state.Quota.Used != 1 {
				t.Fatalf("calls=%d state=%+v", calls, state)
			}
		})
	}
}

func TestGovernorDoesNotCallWhenStateSaveFails(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(root, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewFileStore(root)
	if err != nil {
		t.Fatal(err)
	}
	state := governorState("20260710", 0, 10)
	g, err := NewGovernor(store, state, 10, &fakeClock{now: testNow()})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	err = g.Do(context.Background(), func(context.Context) error { calls++; return nil })
	if err == nil || calls != 0 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	if state.Quota.Used != 0 {
		t.Fatalf("failed save mutated shared state: %+v", state)
	}
}

func TestGovernorDoesNotRetryContextCancellation(t *testing.T) {
	clock := &fakeClock{now: testNow()}
	state := governorState("20260710", 0, 10)
	g, _ := newTestGovernor(t, state, 10, clock)
	calls := 0
	err := g.Do(context.Background(), func(context.Context) error {
		calls++
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) || calls != 1 || len(clock.sleeps) != 0 {
		t.Fatalf("calls=%d sleeps=%v err=%v", calls, clock.sleeps, err)
	}
}
