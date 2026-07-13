package sync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

const profileTTL = 30 * 24 * time.Hour

const (
	minCorpRecords     = 50_000
	minListedCorps     = 1000
	minSnapshotPercent = 90
)

type RunnerOptions struct {
	Budget          int
	CorpCodes       []string
	MaxBackfillJobs int
}

type WorkCounts struct {
	Attempted int `json:"attempted"`
	Written   int `json:"written"`
	Empty     int `json:"empty"`
	Skipped   int `json:"skipped"`
	Failed    int `json:"failed"`
}

type RunSummary struct {
	StartedAt        string     `json:"started_at"`
	StopReason       string     `json:"stop_reason,omitempty"`
	ListedCorps      int        `json:"listed_corps"`
	CorpCacheStale   bool       `json:"corp_cache_stale,omitempty"`
	CursorBefore     string     `json:"cursor_before"`
	CursorAfter      string     `json:"cursor_after"`
	SyncQuotaUsed    int        `json:"sync_quota_used"`
	SyncBudget       int        `json:"sync_budget"`
	PendingInitial   int        `json:"pending_initial"`
	Pending          WorkCounts `json:"pending"`
	PendingRemaining int        `json:"pending_remaining"`
	Backfill         WorkCounts `json:"backfill"`
	BackfillLimited  bool       `json:"backfill_limited,omitempty"`
	Warnings         []string   `json:"warnings,omitempty"`
}

type callerFactory func(*Governor, registry.Env) OperationCaller

type Runner struct {
	store         *FileStore
	env           registry.Env
	options       RunnerOptions
	clock         Clock
	callerFactory callerFactory
}

func NewRunner(store *FileStore, env registry.Env, options RunnerOptions, clock Clock) (*Runner, error) {
	if store == nil {
		return nil, errors.New("nil sync file store")
	}
	if env.Cache == nil || env.Client == nil {
		return nil, errors.New("sync environment requires client and corp cache")
	}
	if options.Budget == 0 {
		options.Budget = DefaultBudget
	}
	if options.Budget < 1 || options.Budget > 20_000 {
		return nil, fmt.Errorf("sync budget must be 1..20000, got %d", options.Budget)
	}
	if options.MaxBackfillJobs < 0 {
		return nil, errors.New("max backfill jobs must be non-negative")
	}
	if clock == nil {
		clock = SystemClock{}
	}
	env.CorpCacheRefreshValidator = validateSyncCorpSnapshot
	return &Runner{
		store: store, env: env, options: options, clock: clock,
		callerFactory: func(g *Governor, env registry.Env) OperationCaller {
			return NewGovernedCaller(g, env)
		},
	}, nil
}

// validateSyncCorpSnapshot prevents a syntactically valid but truncated
// corpCode.xml from becoming the company filter for an irreversible cursor
// commit. Absolute floors protect upgrades/manual refreshes that may already
// have left a partial cache; relative checks then catch a sudden large drop.
func validateSyncCorpSnapshot(current, candidate []corpcache.Record) error {
	listed := func(records []corpcache.Record) int {
		count := 0
		for _, record := range records {
			if record.StockCode != "" {
				count++
			}
		}
		return count
	}
	candidateListed := listed(candidate)
	if len(candidate) < minCorpRecords {
		return fmt.Errorf("snapshot has only %d corporation records; want at least %d", len(candidate), minCorpRecords)
	}
	if candidateListed < minListedCorps {
		return fmt.Errorf("snapshot has only %d listed corporations; want at least %d", candidateListed, minListedCorps)
	}
	seenCorpCodes := make(map[string]struct{}, len(candidate))
	for _, record := range candidate {
		if err := validateCorpCode(record.CorpCode); err != nil {
			return fmt.Errorf("snapshot record: %w", err)
		}
		if _, exists := seenCorpCodes[record.CorpCode]; exists {
			return fmt.Errorf("snapshot contains duplicate corp_code %s", record.CorpCode)
		}
		seenCorpCodes[record.CorpCode] = struct{}{}
		if record.StockCode != "" {
			if len(record.StockCode) != 6 {
				return fmt.Errorf("snapshot contains invalid stock_code %q", record.StockCode)
			}
			for _, character := range record.StockCode {
				if !((character >= '0' && character <= '9') || (character >= 'A' && character <= 'Z')) {
					return fmt.Errorf("snapshot contains invalid stock_code %q", record.StockCode)
				}
			}
		}
	}
	if len(current) == 0 {
		return nil
	}
	if len(candidate)*100 < len(current)*minSnapshotPercent {
		return fmt.Errorf("record count fell from %d to %d (more than %d%%)", len(current), len(candidate), 100-minSnapshotPercent)
	}
	currentListed := listed(current)
	if currentListed > 0 && candidateListed*100 < currentListed*minSnapshotPercent {
		return fmt.Errorf("listed corporation count fell from %d to %d (more than %d%%)", currentListed, candidateListed, 100-minSnapshotPercent)
	}
	return nil
}

func (r *Runner) Run(ctx context.Context) (summary RunSummary, retErr error) {
	if r == nil || r.store == nil || r.clock == nil {
		return summary, errors.New("uninitialized sync runner")
	}
	started := r.clock.Now().In(KST)
	summary.StartedAt = started.Format(time.RFC3339)
	summary.SyncBudget = r.options.Budget

	lock, err := r.store.AcquireRunLock()
	if errors.Is(err, ErrAlreadyRunning) {
		summary.StopReason = "already_running"
		return summary, nil
	}
	if err != nil {
		return summary, fmt.Errorf("acquire sync lock: %w", err)
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("release sync lock: %w", closeErr)
		}
	}()
	if err := r.store.CleanupPendingTemps(); err != nil {
		return summary, fmt.Errorf("clean pending temp files: %w", err)
	}

	state, err := r.loadOrInitializeState(started)
	if err != nil {
		return summary, err
	}
	summary.CursorBefore = state.Cursor
	summary.CursorAfter = state.Cursor

	governor, err := NewGovernor(r.store, state, r.options.Budget, r.clock)
	if err != nil {
		return summary, err
	}
	caller := r.callerFactory(governor, r.env)
	if caller == nil {
		return summary, errors.New("nil sync operation caller")
	}

	if err := r.refreshCorpCache(ctx, caller, &summary); err != nil {
		if r.finishNormalStop(err, state, &summary) {
			r.finalize(state, &summary, nil)
			return summary, nil
		}
		return summary, err
	}
	corps, err := r.selectedCorps(r.env.Cache.Listed())
	if err != nil {
		return summary, err
	}
	if len(corps) == 0 {
		return summary, errors.New("corp cache contains no selected listed corporations")
	}
	summary.ListedCorps = len(corps)
	// A full production run must honor every durable marker, including one for
	// a company that was delisted after the marker's filing date was committed.
	// Only an explicitly scoped smoke/test run filters pending work.
	var allowedCorps map[string]bool
	if len(r.options.CorpCodes) != 0 {
		allowedCorps = make(map[string]bool, len(corps))
		for _, corp := range corps {
			allowedCorps[corp.CorpCode] = true
		}
	}

	allPending, err := r.store.ListPending(state.Cursor, false)
	if err != nil {
		return summary, err
	}
	summary.PendingInitial = countAllowedPending(allPending, allowedCorps)
	attemptedPending := map[string]bool{}
	if err := r.processReadyPending(ctx, caller, state, allowedCorps, attemptedPending, &summary); err != nil {
		if r.finishNormalStop(err, state, &summary) {
			r.finalize(state, &summary, allowedCorps)
			return summary, nil
		}
		return summary, err
	}

	// incrementalErr holds a non-stop incremental failure (e.g. one
	// unparseable filing title) so the run can still spend its remaining
	// budget on backfill instead of exiting empty-handed; it is returned
	// below once backfill has had its turn, so the failure stays loud.
	var incrementalErr error
	if len(r.options.CorpCodes) == 0 && !summary.CorpCacheStale {
		cutoff := dayStart(started).AddDate(0, 0, -1)
		incremental, err := NewIncremental(IncrementalConfig{
			Store:         r.store,
			Caller:        caller,
			ListedRecords: corps,
			LatestYear:    LatestYear(started),
			Cutoff:        cutoff,
			Now:           started,
			Clock:         r.clock,
		})
		if err != nil {
			return summary, err
		}
		if err := incremental.Run(ctx, state); err != nil {
			if r.finishNormalStop(err, state, &summary) {
				r.finalize(state, &summary, allowedCorps)
				return summary, nil
			}
			incrementalErr = fmt.Errorf("incremental sync: %w", err)
		}
	} else if len(r.options.CorpCodes) != 0 {
		summary.Warnings = append(summary.Warnings, "scoped corp run skips incremental cursor advancement")
	} else {
		summary.Warnings = append(summary.Warnings, "stale corp cache skips incremental cursor advancement")
	}

	// Pending/profile bookkeeping only reflects a completed incremental pass;
	// on a non-stop incremental failure, skip straight to backfill below.
	if incrementalErr == nil {
		if err := r.processReadyPending(ctx, caller, state, allowedCorps, attemptedPending, &summary); err != nil {
			if r.finishNormalStop(err, state, &summary) {
				r.finalize(state, &summary, allowedCorps)
				return summary, nil
			}
			return summary, err
		}

		if err := r.enqueueStaleProfiles(corps, started); err != nil {
			return summary, err
		}
		if err := r.processReadyPending(ctx, caller, state, allowedCorps, attemptedPending, &summary); err != nil {
			if r.finishNormalStop(err, state, &summary) {
				r.finalize(state, &summary, allowedCorps)
				return summary, nil
			}
			return summary, err
		}
	}

	if err := r.runBackfill(ctx, caller, corps, started, &summary); err != nil {
		if r.finishNormalStop(err, state, &summary) {
			r.finalize(state, &summary, allowedCorps)
			return summary, incrementalErr
		}
		if incrementalErr != nil {
			return summary, errors.Join(incrementalErr, err)
		}
		return summary, err
	}
	r.finalize(state, &summary, allowedCorps)
	return summary, incrementalErr
}

func (r *Runner) loadOrInitializeState(now time.Time) (*State, error) {
	state, err := r.store.LoadState(now)
	if errors.Is(err, ErrStateMissing) {
		today := dayStart(now)
		state = &State{
			Version: StateVersion,
			Cursor:  formatDate(today.AddDate(0, 0, -2)),
			Quota: QuotaState{
				Date: formatDate(today), Budget: r.options.Budget,
			},
		}
		if err := r.store.SaveState(state, now); err != nil {
			return nil, fmt.Errorf("initialize sync state: %w", err)
		}
		return state, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load sync state: %w", err)
	}
	today := formatDate(now)
	changed := state.Quota.Budget != r.options.Budget
	if state.Quota.Date != today {
		state.Quota.Date = today
		state.Quota.Used = 0
		changed = true
	}
	state.Quota.Budget = r.options.Budget
	if changed {
		if err := r.store.SaveState(state, now); err != nil {
			return nil, fmt.Errorf("prepare sync state: %w", err)
		}
	}
	return state, nil
}

func (r *Runner) refreshCorpCache(ctx context.Context, caller OperationCaller, summary *RunSummary) error {
	hasOld := false
	if n, _, stale := r.env.Cache.Status(); n > 0 {
		hasOld = true
		summary.CorpCacheStale = stale
	} else {
		err := r.env.Cache.Load()
		if err == nil {
			hasOld = true
			_, _, summary.CorpCacheStale = r.env.Cache.Status()
		} else if !errors.Is(err, corpcache.ErrEmpty) {
			return fmt.Errorf("load corp cache: %w", err)
		}
	}
	_, err := caller.Invoke(ctx, "cache.refresh", map[string]any{})
	if err == nil {
		summary.CorpCacheStale = false
		return nil
	}
	if _, normal := StopReasonOf(err); normal {
		return err
	}
	if transport.IsRetryable(err) && hasOld {
		summary.CorpCacheStale = true
		summary.Warnings = append(summary.Warnings, "corp cache refresh failed; using the previous snapshot: "+err.Error())
		return nil
	}
	if !hasOld {
		return fmt.Errorf("refresh corp cache without fallback: %w", err)
	}
	return fmt.Errorf("refresh corp cache: %w", err)
}

func (r *Runner) selectedCorps(listed []corpcache.Record) ([]corpcache.Record, error) {
	if len(r.options.CorpCodes) == 0 {
		return listed, nil
	}
	wanted := make(map[string]bool, len(r.options.CorpCodes))
	for _, code := range r.options.CorpCodes {
		if err := validateCorpCode(code); err != nil {
			return nil, err
		}
		wanted[code] = true
	}
	out := make([]corpcache.Record, 0, len(wanted))
	for _, corp := range listed {
		if wanted[corp.CorpCode] {
			out = append(out, corp)
			delete(wanted, corp.CorpCode)
		}
	}
	if len(wanted) != 0 {
		missing := make([]string, 0, len(wanted))
		for code := range wanted {
			missing = append(missing, code)
		}
		sort.Strings(missing)
		return nil, fmt.Errorf("requested corp codes are not listed: %v", missing)
	}
	return out, nil
}

func paramsForTarget(corpCode, year string) map[string]any {
	in := map[string]any{"corpCode": corpCode}
	if year != "" {
		in["year"] = year
	}
	return in
}

func (r *Runner) processReadyPending(ctx context.Context, caller OperationCaller, state *State, allowed map[string]bool, attempted map[string]bool, summary *RunSummary) error {
	pending, err := r.store.ListPending(state.Cursor, true)
	if err != nil {
		return fmt.Errorf("list ready pending: %w", err)
	}
	for _, p := range pending {
		if allowed != nil && !allowed[p.CorpCode] {
			continue
		}
		attemptKey := pendingAttemptKey(p)
		if attempted[attemptKey] {
			continue
		}
		attempted[attemptKey] = true
		summary.Pending.Attempted++
		result, err := caller.InvokeRaw(ctx, p.Op, paramsForTarget(p.CorpCode, p.Year))
		if err != nil {
			if _, normal := StopReasonOf(err); normal {
				return err
			}
			if transport.IsRetryable(err) {
				summary.Pending.Failed++
				summary.Warnings = append(summary.Warnings, fmt.Sprintf("pending %s/%s/%s remains after transient error: %v", p.CorpCode, p.Op, p.keyPart(), err))
				continue
			}
			return fmt.Errorf("pending %s/%s/%s: %w", p.CorpCode, p.Op, p.keyPart(), err)
		}
		if err := r.store.WriteResult(p.CorpCode, p.Op, p.Year, result.Raw, result.Status); err != nil {
			return fmt.Errorf("write pending result %s/%s/%s: %w", p.CorpCode, p.Op, p.keyPart(), err)
		}
		if result.Status == "013" && p.EmptyRetries == 0 {
			cursorDate, err := parseDate(state.Cursor)
			if err != nil {
				return err
			}
			retryDate := dayStart(r.clock.Now())
			if !retryDate.After(cursorDate) {
				retryDate = cursorDate.AddDate(0, 0, 1)
			}
			if err := r.store.RescheduleEmptyPending(p, formatDate(retryDate)); err != nil {
				return fmt.Errorf("reschedule empty pending %s/%s/%s: %w", p.CorpCode, p.Op, p.keyPart(), err)
			}
		} else if err := r.store.DeletePending(p); err != nil {
			return fmt.Errorf("complete pending %s/%s/%s: %w", p.CorpCode, p.Op, p.keyPart(), err)
		}
		summary.Pending.Written++
		if result.Status == "013" {
			summary.Pending.Empty++
		}
	}
	return nil
}

func (r *Runner) enqueueStaleProfiles(corps []corpcache.Record, now time.Time) error {
	for _, corp := range corps {
		mod, exists, err := r.store.ResultModTime(corp.CorpCode, "corp.profile", "")
		if err != nil {
			return err
		}
		if !exists || now.Sub(mod) < profileTTL {
			continue
		}
		if err := r.store.EnqueuePending(Pending{
			CorpCode: corp.CorpCode, Op: "corp.profile", Reason: "profile_ttl",
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) runBackfill(ctx context.Context, caller OperationCaller, corps []corpcache.Record, now time.Time, summary *RunSummary) error {
	pending, err := r.store.ListPending("", false)
	if err != nil {
		return fmt.Errorf("list pending before backfill: %w", err)
	}
	pendingTargets := make(map[string]bool, len(pending))
	for _, p := range pending {
		pendingTargets[p.sortKey()] = true
	}
	jobs := BackfillJobs(corps, LatestYear(now))
	for _, job := range jobs {
		jobKey := Pending{Version: PendingVersion, CorpCode: job.CorpCode, Op: job.Op, Year: job.Year, Reason: "backfill"}.sortKey()
		if pendingTargets[jobKey] {
			summary.Backfill.Skipped++
			continue
		}
		complete, err := r.store.HasResult(job.CorpCode, job.Op, job.Year)
		if err != nil {
			return err
		}
		if complete {
			summary.Backfill.Skipped++
			continue
		}
		if r.options.MaxBackfillJobs > 0 && summary.Backfill.Attempted >= r.options.MaxBackfillJobs {
			summary.BackfillLimited = true
			break
		}
		summary.Backfill.Attempted++
		result, err := caller.InvokeRaw(ctx, job.Op, paramsForTarget(job.CorpCode, job.Year))
		if err != nil {
			if _, normal := StopReasonOf(err); normal {
				return err
			}
			if transport.IsRetryable(err) {
				summary.Backfill.Failed++
				summary.Warnings = append(summary.Warnings, fmt.Sprintf("backfill %s/%s/%s failed transiently: %v", job.CorpCode, job.Op, displayYear(job.Year), err))
				continue
			}
			return fmt.Errorf("backfill %s/%s/%s: %w", job.CorpCode, job.Op, displayYear(job.Year), err)
		}
		if err := r.store.WriteResult(job.CorpCode, job.Op, job.Year, result.Raw, result.Status); err != nil {
			return err
		}
		summary.Backfill.Written++
		if result.Status == "013" {
			summary.Backfill.Empty++
		}
	}
	return nil
}

func displayYear(year string) string {
	if year == "" {
		return "current"
	}
	return year
}

func (r *Runner) finishNormalStop(err error, state *State, summary *RunSummary) bool {
	reason, ok := StopReasonOf(err)
	if !ok {
		return false
	}
	summary.StopReason = string(reason)
	summary.CursorAfter = state.Cursor
	summary.SyncQuotaUsed = state.Quota.Used
	return true
}

func (r *Runner) finalize(state *State, summary *RunSummary, allowed map[string]bool) {
	summary.CursorAfter = state.Cursor
	summary.SyncQuotaUsed = state.Quota.Used
	pending, err := r.store.ListPending(state.Cursor, false)
	if err != nil {
		summary.Warnings = append(summary.Warnings, "count pending refreshes: "+err.Error())
		return
	}
	if allowed == nil {
		summary.PendingRemaining = len(pending)
	} else {
		summary.PendingRemaining = countAllowedPending(pending, allowed)
	}
}

func pendingAttemptKey(p Pending) string {
	return p.sortKey() + "\x00" + p.SourceDate + "\x00" + p.SourceRceptNo + "\x00" + p.Reason
}

func countAllowedPending(pending []Pending, allowed map[string]bool) int {
	if allowed == nil {
		return len(pending)
	}
	count := 0
	for _, p := range pending {
		if allowed[p.CorpCode] {
			count++
		}
	}
	return count
}

// runnerJobLabel is deliberately stable for test diagnostics.
func runnerJobLabel(job Job) string {
	return strconv.Itoa(job.Tier) + "/" + job.CorpCode + "/" + job.Op + "/" + displayYear(job.Year)
}
