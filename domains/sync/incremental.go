package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

// OperationCaller is the governed registry path used by incremental sync.
// Invoke is part of the common caller contract; filing collection intentionally
// uses only InvokeRaw so cached data retains the original DART JSON bytes.
type OperationCaller interface {
	Invoke(context.Context, string, map[string]any) (any, error)
	InvokeRaw(context.Context, string, map[string]any) (transport.JSONResult, error)
}

// IncrementalStore is the durable portion of FileStore used by a date commit.
// Keeping this boundary narrow also lets tests fail each commit stage exactly.
type IncrementalStore interface {
	EnqueuePending(Pending) error
	MergeFilings(corpCode string, rows []map[string]any) error
	SaveState(*State, time.Time) error
}

type IncrementalConfig struct {
	Store           IncrementalStore
	Caller          OperationCaller
	ListedRecords   []corpcache.Record
	ListedCorpCodes map[string]struct{}
	LatestYear      int
	Cutoff          time.Time
	Now             time.Time
	Clock           Clock
}

// Incremental commits filing changes one closed KST date at a time.
type Incremental struct {
	store      IncrementalStore
	caller     OperationCaller
	listed     map[string]struct{}
	latestYear int
	cutoff     time.Time
	clock      Clock
}

type frozenIncrementalClock struct{ now time.Time }

func (c frozenIncrementalClock) Now() time.Time { return c.now }

func (frozenIncrementalClock) Sleep(ctx context.Context, _ time.Duration) error {
	return ctx.Err()
}

func NewIncremental(cfg IncrementalConfig) (*Incremental, error) {
	if cfg.Store == nil {
		return nil, errors.New("nil incremental store")
	}
	if cfg.Caller == nil {
		return nil, errors.New("nil incremental caller")
	}
	if cfg.LatestYear <= 0 {
		return nil, fmt.Errorf("latest year must be positive, got %d", cfg.LatestYear)
	}
	if cfg.Now.IsZero() {
		return nil, errors.New("incremental run-start time is required")
	}

	now := cfg.Now.In(KST)
	yesterday := dayStart(now).AddDate(0, 0, -1)
	cutoff := yesterday
	if !cfg.Cutoff.IsZero() {
		cutoff = dayStart(cfg.Cutoff)
		if cutoff.After(yesterday) {
			cutoff = yesterday
		}
	}
	listed := make(map[string]struct{}, len(cfg.ListedCorpCodes)+len(cfg.ListedRecords))
	for corpCode := range cfg.ListedCorpCodes {
		if corpCode != "" {
			listed[corpCode] = struct{}{}
		}
	}
	for _, record := range cfg.ListedRecords {
		if record.CorpCode != "" {
			listed[record.CorpCode] = struct{}{}
		}
	}
	clock := cfg.Clock
	if clock == nil {
		clock = frozenIncrementalClock{now: now}
	}
	return &Incremental{
		store: cfg.Store, caller: cfg.Caller, listed: listed,
		latestYear: cfg.LatestYear, cutoff: cutoff, clock: clock,
	}, nil
}

// Run advances state.Cursor from its next day through the run-start cutoff.
// The shared State pointer is never copied, so quota changes persisted by the
// governed caller remain present when the cursor is committed.
func (i *Incremental) Run(ctx context.Context, state *State) error {
	if i == nil || i.store == nil || i.caller == nil {
		return errors.New("uninitialized incremental sync")
	}
	if state == nil {
		return errors.New("nil sync state")
	}
	cursor, err := parseDate(state.Cursor)
	if err != nil {
		return fmt.Errorf("incremental cursor: %w", err)
	}
	for date := dayStart(cursor).AddDate(0, 0, 1); !date.After(i.cutoff); date = date.AddDate(0, 0, 1) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := i.processDate(ctx, state, date); err != nil {
			return err
		}
	}
	return nil
}

func (i *Incremental) processDate(ctx context.Context, state *State, date time.Time) error {
	dateText := formatDate(date)
	unfiltered, err := i.fetchFilingStream(ctx, dateText, nil)
	if err != nil {
		return fmt.Errorf("incremental %s unfiltered filings: %w", dateText, err)
	}
	annualRows, err := i.fetchFilingStream(ctx, dateText, map[string]any{"pblntfDetailTy": "A001"})
	if err != nil {
		return fmt.Errorf("incremental %s A001 filings: %w", dateText, err)
	}
	ownershipRows, err := i.fetchFilingStream(ctx, dateText, map[string]any{"pblntfTy": "D"})
	if err != nil {
		return fmt.Errorf("incremental %s D filings: %w", dateText, err)
	}

	listedUnfiltered := i.filterListed(unfiltered)
	listedAnnual := i.filterListed(annualRows)
	listedOwnership := i.filterListed(ownershipRows)
	pendingAnnual, err := i.pendingForRows(listedAnnual, EventKindAnnual, dateText)
	if err != nil {
		return fmt.Errorf("incremental %s A001 mapping: %w", dateText, err)
	}
	pendingOwnership, err := i.pendingForRows(listedOwnership, EventKindOwnership, dateText)
	if err != nil {
		return fmt.Errorf("incremental %s D mapping: %w", dateText, err)
	}
	pending := append(pendingAnnual, pendingOwnership...)
	sort.Slice(pending, func(a, b int) bool { return pending[a].sortKey() < pending[b].sortKey() })
	for _, marker := range pending {
		if err := i.store.EnqueuePending(marker); err != nil {
			return fmt.Errorf("incremental %s enqueue %s: %w", dateText, marker.sortKey(), err)
		}
	}

	byCorp := make(map[string][]map[string]any)
	for _, row := range listedUnfiltered {
		corpCode, _ := row["corp_code"].(string)
		byCorp[corpCode] = append(byCorp[corpCode], row)
	}
	corpCodes := make([]string, 0, len(byCorp))
	for corpCode := range byCorp {
		corpCodes = append(corpCodes, corpCode)
	}
	sort.Strings(corpCodes)
	for _, corpCode := range corpCodes {
		if err := i.store.MergeFilings(corpCode, byCorp[corpCode]); err != nil {
			return fmt.Errorf("incremental %s merge filings for %s: %w", dateText, corpCode, err)
		}
	}

	oldCursor := state.Cursor
	state.Cursor = dateText
	if err := i.store.SaveState(state, i.clock.Now().In(KST)); err != nil {
		state.Cursor = oldCursor
		return fmt.Errorf("incremental %s commit cursor: %w", dateText, err)
	}
	return nil
}

// filingListPageSize is the page size the incremental sync requests from
// filing.list. It doubles as the "was this a full page?" threshold: DART
// omitting total_page on a page this full cannot be safely assumed to be the
// last page, so decodeFilingPage refuses to guess and fails loud instead of
// silently truncating the day's filings.
const filingListPageSize = 100

func (i *Incremental) fetchFilingStream(ctx context.Context, date string, filters map[string]any) ([]map[string]any, error) {
	var rows []map[string]any
	totalPages := 1
	for page := 1; page <= totalPages; page++ {
		in := map[string]any{
			"bgnDe": date, "endDe": date,
			"pageNo": page, "pageCount": filingListPageSize,
		}
		for key, value := range filters {
			in[key] = value
		}
		result, err := i.caller.InvokeRaw(ctx, "filing.list", in)
		if err != nil {
			return nil, err
		}
		switch result.Status {
		case "013":
			if page == 1 {
				return rows, nil
			}
			return nil, fmt.Errorf("page %d returned 013 after page 1 advertised %d pages", page, totalPages)
		case "000":
		default:
			return nil, fmt.Errorf("filing.list returned unexpected status %q", result.Status)
		}
		parsed, pages, err := decodeFilingPage(result.Raw, filingListPageSize)
		if err != nil {
			return nil, fmt.Errorf("decode page %d: %w", page, err)
		}
		rows = append(rows, parsed...)
		if page == 1 {
			totalPages = pages
		}
	}
	return rows, nil
}

func decodeFilingPage(raw json.RawMessage, pageSize int) ([]map[string]any, int, error) {
	if len(raw) == 0 {
		return nil, 0, errors.New("empty filing response")
	}
	var payload struct {
		TotalPage any              `json:"total_page"`
		List      []map[string]any `json:"list"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return nil, 0, err
	}
	totalPages, err := filingPageCount(payload.TotalPage, len(payload.List), pageSize)
	if err != nil {
		return nil, 0, err
	}
	return payload.List, totalPages, nil
}

func filingPageCount(value any, rowCount, pageSize int) (int, error) {
	if value == nil {
		if pageSize > 0 && rowCount >= pageSize {
			return 0, fmt.Errorf("total_page missing on a full page (%d rows, page size %d); refusing to assume 1 page and drop the rest", rowCount, pageSize)
		}
		return 1, nil
	}
	var text string
	switch value := value.(type) {
	case json.Number:
		text = value.String()
	case string:
		text = strings.TrimSpace(value)
	default:
		return 0, fmt.Errorf("invalid total_page type %T", value)
	}
	pages, err := strconv.Atoi(text)
	if err != nil || pages < 0 {
		return 0, fmt.Errorf("invalid total_page %q", text)
	}
	if pages == 0 {
		pages = 1
	}
	return pages, nil
}

func (i *Incremental) filterListed(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		corpCode, _ := row["corp_code"].(string)
		if _, ok := i.listed[corpCode]; ok {
			out = append(out, row)
		}
	}
	return out
}

func (i *Incremental) pendingForRows(rows []map[string]any, kind EventKind, sourceDate string) ([]Pending, error) {
	var jobs []Job
	sourceReceipt := map[string]string{}
	for _, row := range rows {
		corpCode, _ := row["corp_code"].(string)
		reportName, _ := row["report_nm"].(string)
		mapped, err := JobsForEvents([]FilingEvent{{
			Kind: kind, CorpCode: corpCode, ReportName: reportName,
		}}, i.latestYear)
		if err != nil {
			return nil, err
		}
		receipt, _ := row["rcept_no"].(string)
		for _, job := range mapped {
			key := incrementalTargetKey(job)
			old := sourceReceipt[key]
			if receipt != "" && (old == "" || receipt < old) {
				sourceReceipt[key] = receipt
			}
			jobs = append(jobs, job)
		}
	}
	jobs = DedupeJobs(jobs)
	pending := make([]Pending, 0, len(jobs))
	for _, job := range jobs {
		reason := "annual_filing"
		if kind == EventKindOwnership {
			reason = "ownership_filing"
		}
		pending = append(pending, Pending{
			Version: PendingVersion, CorpCode: job.CorpCode, Op: job.Op, Year: job.Year,
			SourceDate: sourceDate, Reason: reason, SourceRceptNo: sourceReceipt[incrementalTargetKey(job)],
		})
	}
	return pending, nil
}

func incrementalTargetKey(job Job) string {
	return job.CorpCode + "\x00" + job.Op + "\x00" + job.Year
}
