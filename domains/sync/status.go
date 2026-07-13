package sync

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
)

const (
	CorpCacheReady   = "ready"
	CorpCacheStale   = "stale"
	CorpCacheMissing = "missing"
)

// ProgressStatus uses pointers so an unavailable corp cache is represented as
// JSON null instead of being confused with a real, zero-sized work catalog.
type ProgressStatus struct {
	Complete *int     `json:"complete"`
	Total    *int     `json:"total"`
	Percent  *float64 `json:"percent"`
}

type CorpCacheInfo struct {
	Status  string `json:"status"`
	Records int    `json:"records"`
}

type QuotaStatus struct {
	Date   string `json:"date"`
	Used   int    `json:"used"`
	Budget int    `json:"budget"`
}

// Status is a read-only snapshot of sync progress. Fields that depend on the
// listed-corporation catalog remain null while the corp cache is unavailable.
type Status struct {
	Initialized      bool           `json:"initialized"`
	CorpCache        CorpCacheInfo  `json:"corp_cache"`
	Warnings         []string       `json:"warnings,omitempty"`
	ListedCorps      *int           `json:"listed_corps"`
	Cursor           *string        `json:"cursor"`
	PendingRefreshes int            `json:"pending_refreshes"`
	Tier1            ProgressStatus `json:"tier1"`
	Backfill         ProgressStatus `json:"backfill"`
	Remaining        *int           `json:"remaining"`
	EstimatedDays    *int           `json:"estimated_days"`
	SyncQuota        QuotaStatus    `json:"sync_quota"`
}

// ComputeStatus reads existing cache artifacts and calculates progress without
// making API calls or modifying state. now is injected so KST date/year and
// stale-quota behavior are deterministic in callers and tests.
func ComputeStatus(store *FileStore, cache *corpcache.Cache, now time.Time) (Status, error) {
	if store == nil {
		return Status{}, errors.New("nil sync file store")
	}
	now = now.In(KST)
	today := formatDate(now)

	out := Status{
		CorpCache: CorpCacheInfo{Status: CorpCacheMissing},
		SyncQuota: QuotaStatus{Date: today, Budget: DefaultBudget},
	}

	state, err := store.LoadState(now)
	if err == nil {
		out.Initialized = true
		out.Cursor = stringPointer(state.Cursor)
		out.SyncQuota.Budget = state.Quota.Budget
		if state.Quota.Date == today {
			out.SyncQuota.Used = state.Quota.Used
		}
	} else if !errors.Is(err, ErrStateMissing) {
		return Status{}, fmt.Errorf("load sync state: %w", err)
	}

	pending, err := store.ListPending("", false)
	if err != nil {
		return Status{}, fmt.Errorf("list pending refreshes: %w", err)
	}
	out.PendingRefreshes = len(pending)

	listed, cacheInfo, cacheMissing, err := loadCorpCacheStatus(cache, now)
	if err != nil {
		return Status{}, err
	}
	out.CorpCache = cacheInfo
	if cacheMissing {
		out.Warnings = []string{"corp cache is missing; run `opendart call cache.refresh`"}
		return out, nil
	}

	listedCount := len(listed)
	out.ListedCorps = intPointer(listedCount)
	jobs := BackfillJobs(listed, LatestYear(now))
	tier1Total, tier1Complete, allComplete := 0, 0, 0
	for _, job := range jobs {
		complete, err := store.HasResult(job.CorpCode, job.Op, job.Year)
		if err != nil {
			return Status{}, fmt.Errorf("check result %s/%s/%s: %w", job.CorpCode, job.Op, job.Year, err)
		}
		if job.Tier == TierLatest {
			tier1Total++
			if complete {
				tier1Complete++
			}
		}
		if complete {
			allComplete++
		}
	}

	out.Tier1 = progressStatus(tier1Complete, tier1Total)
	out.Backfill = progressStatus(allComplete, len(jobs))
	remaining := len(jobs) - allComplete
	out.Remaining = intPointer(remaining)
	estimatedDays := 0
	if remaining > 0 {
		estimatedDays = (remaining + out.SyncQuota.Budget - 1) / out.SyncQuota.Budget
	}
	out.EstimatedDays = intPointer(estimatedDays)
	return out, nil
}

func loadCorpCacheStatus(cache *corpcache.Cache, now time.Time) ([]corpcache.Record, CorpCacheInfo, bool, error) {
	missing := CorpCacheInfo{Status: CorpCacheMissing}
	if cache == nil {
		return nil, missing, true, nil
	}
	records, fetchedAt, _ := cache.Status()
	if records == 0 && fetchedAt.IsZero() {
		if err := cache.Load(); err != nil {
			if errors.Is(err, corpcache.ErrEmpty) {
				return nil, missing, true, nil
			}
			return nil, CorpCacheInfo{}, false, fmt.Errorf("load corp cache: %w", err)
		}
		records, fetchedAt, _ = cache.Status()
	}
	status := CorpCacheReady
	if !fetchedAt.IsZero() && now.Sub(fetchedAt) > corpcache.TTL {
		status = CorpCacheStale
	}
	return cache.Listed(), CorpCacheInfo{Status: status, Records: records}, false, nil
}

func progressStatus(complete, total int) ProgressStatus {
	percent := 0.0
	if total > 0 {
		percent = math.Round(float64(complete)*10000/float64(total)) / 100
	}
	return ProgressStatus{
		Complete: intPointer(complete),
		Total:    intPointer(total),
		Percent:  floatPointer(percent),
	}
}

func intPointer(v int) *int           { return &v }
func floatPointer(v float64) *float64 { return &v }
func stringPointer(v string) *string  { return &v }
