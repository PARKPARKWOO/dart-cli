package fs

// 감사보고서 원문(DSD/XML)에서 재무상태표·손익계산서 핵심 계정을 추출한다.
// 비상장 외감법인은 fnlttSinglAcntAll(fs.full)이 빈 응답이므로 원문 파싱이
// 유일한 정형화 경로다. 휴리스틱 파서 — 실패한 계정은 missing으로 정직하게
// 보고하고, 원문 검증용 viewer_url을 항상 동반한다.

import (
	"regexp"
	"strings"

	"github.com/PARKPARKWOO/dart-cli/domains/doc"
)

// AuditAccount is one extracted key account, amounts normalized to KRW 원.
type AuditAccount struct {
	SjDiv     string `json:"sj_div"`     // "BS" | "IS"
	Key       string `json:"key"`        // 표준 키: 자산총계·부채총계·자본총계·매출액·영업이익·당기순이익
	AccountNm string `json:"account_nm"` // 원문 계정명
	Thstrm    string `json:"thstrm_amount"`
	Frmtrm    string `json:"frmtrm_amount"`
}

type auditResult struct {
	Accounts []AuditAccount
	UnitNote string
	Missing  []string
}

var (
	numRe   = regexp.MustCompile(`^[(\-△▲]?\d{1,3}(,\d{3})*[)]?$|^[(\-△▲]?\d+[)]?$`)
	parenRe = regexp.MustCompile(`\([^)]*\)`)
	enumRe  = regexp.MustCompile(`^[ⅠⅡⅢⅣⅤⅥⅦⅧⅨⅩIVX0-9.\s]+`)
)

// aliases: 정규화된 계정명 → 표준 키. 섹션(BS/IS) 안에서 첫 매치만 취한다.
var bsAlias = map[string]string{
	"자산총계": "자산총계", "부채총계": "부채총계", "자본총계": "자본총계",
}
var isAlias = map[string]string{
	"매출액": "매출액", "영업수익": "매출액", "매출": "매출액", "매출수익": "매출액", "수익매출액": "매출액",
	"영업이익": "영업이익", "영업손실": "영업이익", "영업이익손실": "영업이익",
	"당기순이익": "당기순이익", "당기순손실": "당기순이익", "당기순손익": "당기순이익", "당기순이익손실": "당기순이익",
}

func normalizeAccount(s string) string {
	s = parenRe.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), "")
	s = enumRe.ReplaceAllString(s, "")
	return s
}

// parseAmount converts "1,234" / "(1,234)" / "△1,234" to a signed KRW string
// applying unitMul. Returns "" when the cell is not an amount.
func parseAmount(cell string, unitMul int64) string {
	cell = strings.TrimSpace(cell)
	if cell == "" || cell == "-" || !numRe.MatchString(cell) {
		return ""
	}
	neg := strings.HasPrefix(cell, "(") || strings.HasPrefix(cell, "-") ||
		strings.HasPrefix(cell, "△") || strings.HasPrefix(cell, "▲")
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, cell)
	if digits == "" {
		return ""
	}
	var v int64
	for _, r := range digits {
		v = v*10 + int64(r-'0')
	}
	v *= unitMul
	if neg {
		v = -v
	}
	out := ""
	if v < 0 {
		out = "-"
		v = -v
	}
	// int64 → decimal without strconv import churn kept simple:
	if v == 0 {
		return out + "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return out + string(b[i:])
}

func detectUnit(text string) (int64, string) {
	if !strings.Contains(text, "단위") {
		return 0, ""
	}
	switch {
	case strings.Contains(text, "백만원"):
		return 1_000_000, "백만원"
	case strings.Contains(text, "천원"):
		return 1_000, "천원"
	case strings.Contains(text, "원"):
		return 1, "원"
	}
	return 0, ""
}

// parseAudit walks tokenized lines and extracts key accounts.
func parseAudit(lines []doc.Line) auditResult {
	const (
		secNone = ""
		secBS   = "BS"
		secIS   = "IS"
	)
	section := secNone
	unitMul := int64(1)
	unitNote := ""
	found := map[string]AuditAccount{}

	sectionOf := func(t string) (string, bool) {
		n := strings.Join(strings.Fields(t), "")
		switch {
		case strings.Contains(n, "재무상태표") || strings.Contains(n, "대차대조표"):
			return secBS, true
		case strings.Contains(n, "손익계산서"): // 포괄손익계산서 포함
			return secIS, true
		case strings.Contains(n, "자본변동표") || strings.Contains(n, "현금흐름표") ||
			strings.Contains(n, "이익잉여금처분") || n == "주석":
			return secNone, true
		}
		return "", false
	}

	for _, ln := range lines {
		joined := strings.Join(ln.Cells, " ")
		// 섹션 헤더는 단독 라인 또는 표 첫 행 제목으로 등장한다. 숫자가 있는
		// 행(본문 데이터)은 헤더 후보에서 제외해 "목차/주석 내 언급" 오탐을 줄인다.
		if !ln.Row || len(ln.Cells) <= 2 {
			if sec, ok := sectionOf(joined); ok && !hasNumberCell(ln.Cells) {
				section = sec
				continue
			}
		}
		if mul, note := detectUnit(joined); mul > 0 {
			unitMul, unitNote = mul, note
			continue
		}
		if section == secNone || !ln.Row || len(ln.Cells) < 2 {
			continue
		}
		name := ln.Cells[0]
		if name == "" && len(ln.Cells) > 2 {
			name = ln.Cells[1]
		}
		norm := normalizeAccount(name)
		alias := bsAlias
		if section == secIS {
			alias = isAlias
		}
		key, ok := alias[norm]
		if !ok {
			continue
		}
		if _, dup := found[section+key]; dup {
			continue
		}
		amounts := amountCells(ln.Cells[1:], unitMul)
		if len(amounts) == 0 {
			continue
		}
		acc := AuditAccount{SjDiv: section, Key: key, AccountNm: name}
		acc.Thstrm = amounts[0]
		if len(amounts) > 1 {
			acc.Frmtrm = amounts[1]
		}
		// "영업손실"처럼 계정명 자체가 손실이면 값은 음수여야 한다. 양수 표기
		// 문서(부호 생략)와 괄호 음수 문서가 혼재하므로 "음수 강제"로 통일
		// (이미 음수면 그대로 — 이중 반전 금지).
		if strings.Contains(norm, "손실") && !strings.Contains(norm, "이익") && !strings.Contains(norm, "손익") {
			acc.Thstrm = forceNegative(acc.Thstrm)
			acc.Frmtrm = forceNegative(acc.Frmtrm)
		}
		found[section+key] = acc
	}

	order := []struct{ sec, key string }{
		{"BS", "자산총계"}, {"BS", "부채총계"}, {"BS", "자본총계"},
		{"IS", "매출액"}, {"IS", "영업이익"}, {"IS", "당기순이익"},
	}
	res := auditResult{UnitNote: unitNote}
	for _, o := range order {
		if acc, ok := found[o.sec+o.key]; ok {
			res.Accounts = append(res.Accounts, acc)
		} else {
			res.Missing = append(res.Missing, o.sec+":"+o.key)
		}
	}
	return res
}

// amountCells returns the last run of parseable amount cells, keeping
// left-to-right (당기, 전기) order. 주석 참조("4,5", "23")는 뒤에 더 큰 금액
// 열이 이어지므로 "마지막 2개"를 취하는 휴리스틱으로 걸러진다.
func amountCells(cells []string, unitMul int64) []string {
	var nums []string
	for _, c := range cells {
		if v := parseAmount(c, unitMul); v != "" {
			nums = append(nums, v)
		}
	}
	if len(nums) > 2 {
		nums = nums[len(nums)-2:]
	}
	return nums
}

func hasNumberCell(cells []string) bool {
	for _, c := range cells {
		if numRe.MatchString(strings.TrimSpace(c)) && len(c) > 3 {
			return true
		}
	}
	return false
}

func forceNegative(v string) string {
	if v == "" || v == "0" || strings.HasPrefix(v, "-") {
		return v
	}
	return "-" + v
}
