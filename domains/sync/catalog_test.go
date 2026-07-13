package sync

import (
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/PARKPARKWOO/dart-cli/core/corpcache"
)

func TestOperationCatalog(t *testing.T) {
	wantAnnual := []string{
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
	wantNonAnnual := []string{"corp.profile", "holder.exec", "holder.mass"}
	if got := AnnualOperations(); !reflect.DeepEqual(got, wantAnnual) {
		t.Fatalf("annual operations:\nwant %v\n got %v", wantAnnual, got)
	}
	if got := NonAnnualOperations(); !reflect.DeepEqual(got, wantNonAnnual) {
		t.Fatalf("nonannual operations:\nwant %v\n got %v", wantNonAnnual, got)
	}

	got := AnnualOperations()
	got[0] = "mutated"
	if AnnualOperations()[0] != "fs.full" {
		t.Fatal("AnnualOperations did not return a defensive copy")
	}
}

func TestLatestYear(t *testing.T) {
	if got := LatestYear(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)); got != 2025 {
		t.Fatalf("want 2025, got %d", got)
	}
}

func TestBackfillJobsCountsAndDeterministicOrder(t *testing.T) {
	corps := []corpcache.Record{
		{CorpCode: "00000002", StockCode: "000002"},
		{CorpCode: "00000001", StockCode: "000001"},
	}
	jobs := BackfillJobs(corps, 2025)
	if len(jobs) != 2*78 {
		t.Fatalf("want 156 jobs, got %d", len(jobs))
	}
	if !sort.SliceIsSorted(jobs, func(i, j int) bool { return jobLess(jobs[i], jobs[j]) }) {
		t.Fatal("jobs are not sorted by (tier, corp_code, op, year)")
	}

	counts := map[int]int{}
	perCorp := map[string]int{}
	for _, job := range jobs {
		counts[job.Tier]++
		perCorp[job.CorpCode]++
	}
	if counts[TierLatest] != 2*18 || counts[TierHistory] != 2*60 {
		t.Fatalf("tier counts=%v", counts)
	}
	if perCorp["00000001"] != 78 || perCorp["00000002"] != 78 {
		t.Fatalf("per-corp counts=%v", perCorp)
	}

	first := jobs[0]
	if first != (Job{Tier: TierLatest, CorpCode: "00000001", Op: "corp.profile"}) {
		t.Fatalf("unexpected first job: %+v", first)
	}
	lastTierOne := jobs[35]
	if lastTierOne.Tier != TierLatest || lastTierOne.CorpCode != "00000002" {
		t.Fatalf("unexpected tier-one boundary: %+v", lastTierOne)
	}
}

func TestBackfillJobsOneCompanyHas78Jobs(t *testing.T) {
	jobs := BackfillJobs([]corpcache.Record{{CorpCode: "00126380", StockCode: "005930"}}, 2025)
	if len(jobs) != 78 {
		t.Fatalf("want 78 jobs, got %d", len(jobs))
	}
	var latest, history int
	for _, job := range jobs {
		switch job.Tier {
		case TierLatest:
			latest++
		case TierHistory:
			history++
		default:
			t.Fatalf("unknown tier in %+v", job)
		}
	}
	if latest != 18 || history != 60 {
		t.Fatalf("latest=%d history=%d", latest, history)
	}
}

func TestParseAnnualReportYearPrefixesAndNonDecemberFiscalYear(t *testing.T) {
	for _, tc := range []struct {
		name string
		year int
	}{
		{"사업보고서 (2025.12)", 2025},
		{"사업보고서 (2025.03)", 2025},
		{"[기재정정]사업보고서 (2024.06)", 2024},
		{"[첨부정정] [첨부추가] 사업보고서 (2023.09)", 2023},
		{"[기재정정][첨부정정][첨부추가]사업보고서 (2022.12)", 2022},
	} {
		got, err := ParseAnnualReportYear(tc.name)
		if err != nil || got != tc.year {
			t.Errorf("ParseAnnualReportYear(%q)=(%d,%v), want (%d,nil)", tc.name, got, err, tc.year)
		}
	}
}

func TestAnnualEventMappingRangeAndInvalidName(t *testing.T) {
	jobs, err := JobsForEvents([]FilingEvent{{
		Kind: EventKindAnnual, CorpCode: "00126380", ReportName: "[기재정정]사업보고서 (2024.03)",
	}}, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 15 {
		t.Fatalf("want 15 annual refresh jobs, got %d", len(jobs))
	}
	for _, job := range jobs {
		if job.CorpCode != "00126380" || job.Year != "2024" || job.Tier != TierHistory {
			t.Fatalf("bad annual job: %+v", job)
		}
	}

	jobs, err = JobsForEvents([]FilingEvent{{
		Kind: EventKindAnnual, CorpCode: "00126380", ReportName: "사업보고서 (2020.12)",
	}}, 2025)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("out-of-range event: jobs=%v err=%v", jobs, err)
	}

	for _, bad := range []string{
		"반기보고서 (2025.06)",
		"사업보고서 (2025.13)",
		"사업보고서 (2025.12) extra",
	} {
		if _, err := JobsForEvents([]FilingEvent{{Kind: EventKindAnnual, CorpCode: "00126380", ReportName: bad}}, 2025); err == nil {
			t.Errorf("want error for %q", bad)
		}
	}
}

func TestEventJobsDeduplicateAnnualAndOwnershipTargets(t *testing.T) {
	events := []FilingEvent{
		{Kind: EventKindAnnual, CorpCode: "00126380", ReportName: "사업보고서 (2025.12)"},
		{Kind: EventKindAnnual, CorpCode: "00126380", ReportName: "[첨부정정]사업보고서 (2025.12)"},
		{Kind: EventKindOwnership, CorpCode: "00126380"},
		{Kind: EventKindOwnership, CorpCode: "00126380"},
	}
	jobs, err := JobsForEvents(events, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 17 {
		t.Fatalf("want 15 annual + 2 ownership targets, got %d: %+v", len(jobs), jobs)
	}
	seen := map[string]bool{}
	for _, job := range jobs {
		key := job.CorpCode + "\x00" + job.Op + "\x00" + job.Year
		if seen[key] {
			t.Fatalf("duplicate target: %+v", job)
		}
		seen[key] = true
	}
	for _, op := range []string{"holder.exec", "holder.mass"} {
		if !seen["00126380\x00"+op+"\x00"] {
			t.Errorf("missing ownership target %s", op)
		}
	}
}
