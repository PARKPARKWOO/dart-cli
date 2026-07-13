// Package sync maintains the deterministic catalog and work ordering used by
// the local DART cache synchronizer.
package sync

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
)

const (
	// TierLatest builds a useful current snapshot before historical data.
	TierLatest = 1
	// TierHistory fills the four years preceding the latest business year.
	TierHistory = 2
)

var annualOperations = [...]string{
	"fs.full",
	"holder.major",
	"holder.majorChg",
	"report.auditOpinion",
	"report.capIncrease",
	"report.dividend",
	"report.employees",
	"report.execPayAll",
	"report.execPayIndividual",
	"report.execs",
	"report.minorityHolders",
	"report.otherInvestments",
	"report.payTop5",
	"report.stockTotal",
	"report.treasury",
}

var nonAnnualOperations = [...]string{
	"corp.profile",
	"holder.exec",
	"holder.mass",
}

// AnnualOperations returns the exact 15-operation annual catalog without
// exposing the package's canonical ordering to mutation.
func AnnualOperations() []string {
	return append([]string(nil), annualOperations[:]...)
}

// NonAnnualOperations returns the three current-snapshot operations without
// exposing the package's canonical ordering to mutation.
func NonAnnualOperations() []string {
	return append([]string(nil), nonAnnualOperations[:]...)
}

func isCatalogTarget(op, year string) bool {
	if year == "" {
		for _, candidate := range nonAnnualOperations {
			if op == candidate {
				return true
			}
		}
		return false
	}
	for _, candidate := range annualOperations {
		if op == candidate {
			return true
		}
	}
	return false
}

// LatestYear is the newest business year scheduled by a run. Callers pass the
// run-start snapshot so a long run never changes its year boundary midway.
func LatestYear(now time.Time) int { return now.Year() - 1 }

// Job identifies one cache target. Year is empty for current/nonannual data.
type Job struct {
	Tier     int
	CorpCode string
	Op       string
	Year     string
}

// BackfillJobs builds the deterministic two-tier, rolling-five-year queue.
// Callers normally pass Cache.Listed; records without a corp_code are ignored.
func BackfillJobs(corps []corpcache.Record, latestYear int) []Job {
	if latestYear <= 0 {
		return []Job{}
	}
	jobs := make([]Job, 0, len(corps)*78)
	for _, corp := range corps {
		if corp.CorpCode == "" {
			continue
		}
		for _, op := range nonAnnualOperations {
			jobs = append(jobs, Job{Tier: TierLatest, CorpCode: corp.CorpCode, Op: op})
		}
		for _, op := range annualOperations {
			jobs = append(jobs, Job{
				Tier: TierLatest, CorpCode: corp.CorpCode, Op: op,
				Year: strconv.Itoa(latestYear),
			})
		}
		for year := latestYear - 4; year < latestYear; year++ {
			for _, op := range annualOperations {
				jobs = append(jobs, Job{
					Tier: TierHistory, CorpCode: corp.CorpCode, Op: op,
					Year: strconv.Itoa(year),
				})
			}
		}
	}
	return SortJobs(jobs)
}

// SortJobs returns a sorted copy, leaving the caller's slice untouched.
func SortJobs(jobs []Job) []Job {
	out := append([]Job(nil), jobs...)
	sort.Slice(out, func(i, j int) bool { return jobLess(out[i], out[j]) })
	return out
}

func jobLess(a, b Job) bool {
	if a.Tier != b.Tier {
		return a.Tier < b.Tier
	}
	if a.CorpCode != b.CorpCode {
		return a.CorpCode < b.CorpCode
	}
	if a.Op != b.Op {
		return a.Op < b.Op
	}
	return a.Year < b.Year
}

// EventKind identifies which separately filtered filing stream produced an
// event. DART result rows do not echo these request filters.
type EventKind string

const (
	EventKindAnnual    EventKind = "A001"
	EventKindOwnership EventKind = "D"
)

// FilingEvent is the minimum disclosure metadata needed to choose refresh
// targets. ReportName is required for A001 and unused for D events.
type FilingEvent struct {
	Kind       EventKind
	CorpCode   string
	ReportName string
}

var (
	leadingReportPrefix = regexp.MustCompile(`^\[[^\[\]\r\n]+\]`)
	annualReportName    = regexp.MustCompile(`^사업보고서 \(([0-9]{4})\.(0[1-9]|1[0-2])\)$`)
)

// ParseAnnualReportYear strips any number of leading DART correction/
// attachment prefixes, then exactly matches 사업보고서 (YYYY.MM).
func ParseAnnualReportYear(reportName string) (int, error) {
	name := strings.TrimSpace(reportName)
	for {
		loc := leadingReportPrefix.FindStringIndex(name)
		if loc == nil {
			break
		}
		name = strings.TrimSpace(name[loc[1]:])
	}
	match := annualReportName.FindStringSubmatch(name)
	if match == nil {
		return 0, fmt.Errorf("invalid A001 report name %q: want 사업보고서 (YYYY.MM)", reportName)
	}
	year, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, fmt.Errorf("invalid A001 report year in %q: %w", reportName, err)
	}
	return year, nil
}

// JobsForEvents maps A001 and D filing events to refresh targets, discards
// annual targets outside the rolling five-year window, and collapses repeated
// filings for the same (corp, op, year|current) target.
func JobsForEvents(events []FilingEvent, latestYear int) ([]Job, error) {
	if latestYear <= 0 {
		return nil, fmt.Errorf("latest year must be positive, got %d", latestYear)
	}
	jobs := make([]Job, 0, len(events)*len(annualOperations))
	for _, event := range events {
		if event.CorpCode == "" {
			return nil, fmt.Errorf("%s event has empty corp code", event.Kind)
		}
		switch event.Kind {
		case EventKindAnnual:
			year, err := ParseAnnualReportYear(event.ReportName)
			if err != nil {
				return nil, err
			}
			if year < latestYear-4 || year > latestYear {
				continue
			}
			tier := TierHistory
			if year == latestYear {
				tier = TierLatest
			}
			for _, op := range annualOperations {
				jobs = append(jobs, Job{
					Tier: tier, CorpCode: event.CorpCode, Op: op,
					Year: strconv.Itoa(year),
				})
			}
		case EventKindOwnership:
			jobs = append(jobs,
				Job{Tier: TierLatest, CorpCode: event.CorpCode, Op: "holder.exec"},
				Job{Tier: TierLatest, CorpCode: event.CorpCode, Op: "holder.mass"},
			)
		default:
			return nil, fmt.Errorf("unsupported filing event kind %q", event.Kind)
		}
	}
	return DedupeJobs(jobs), nil
}

// DedupeJobs keeps one job per concrete cache target. If callers combine
// sources that assign different tiers, the earlier tier wins.
func DedupeJobs(jobs []Job) []Job {
	byTarget := make(map[string]Job, len(jobs))
	for _, job := range jobs {
		key := job.CorpCode + "\x00" + job.Op + "\x00" + job.Year
		old, exists := byTarget[key]
		if !exists || job.Tier < old.Tier {
			byTarget[key] = job
		}
	}
	out := make([]Job, 0, len(byTarget))
	for _, job := range byTarget {
		out = append(out, job)
	}
	return SortJobs(out)
}
