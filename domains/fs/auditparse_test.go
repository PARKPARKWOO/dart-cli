package fs

import (
	"strings"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/domains/doc"
	"golang.org/x/text/encoding/korean"
)

// fixture mimics DART DSD markup: TOC mentions, unit declarations, 주석
// reference columns, paren negatives, and a 손실-named account.
const fixture = `<?xml version="1.0" encoding="utf-8"?>
<BODY>
<TITLE>목 차</TITLE>
<P>Ⅰ. 재무상태표</P>
<P>Ⅱ. 손익계산서</P>
<TITLE>재 무 상 태 표</TITLE>
<P>제 13 기 2025년 12월 31일 현재 (단위 : 백만원)</P>
<TABLE>
<TR><TD>과목</TD><TD>주석</TD><TD>제13기</TD><TD>제12기</TD></TR>
<TR><TD>Ⅰ. 유동자산</TD><TD>4,5</TD><TD>7,000,000</TD><TD>6,000,000</TD></TR>
<TR><TD>자 산 총 계</TD><TD></TD><TD>19,136,807</TD><TD>16,151,958</TD></TR>
<TR><TD>부채총계</TD><TD>23</TD><TD>15,262,050</TD><TD>12,578,451</TD></TR>
<TR><TD>자본총계</TD><TD></TD><TD>3,874,757</TD><TD>3,573,507</TD></TR>
</TABLE>
<TITLE>포 괄 손 익 계 산 서</TITLE>
<P>(단위 : 백만원)</P>
<TABLE>
<TR><TD>과목</TD><TD>주석</TD><TD>제13기</TD><TD>제12기</TD></TR>
<TR><TD>Ⅰ. 매출액</TD><TD>25</TD><TD>41,898,416</TD><TD>36,127,644</TD></TR>
<TR><TD>영업이익(손실)</TD><TD></TD><TD>1,636,870</TD><TD>(36,630)</TD></TR>
<TR><TD>당기순이익</TD><TD></TD><TD>1,486,870</TD><TD>784,963</TD></TR>
</TABLE>
<TITLE>주석</TITLE>
<TABLE><TR><TD>자산총계</TD><TD>999</TD><TD>888</TD></TR></TABLE>
</BODY>`

func parseFixture(t *testing.T, data []byte) auditResult {
	t.Helper()
	return parseAudit(doc.Tokenize(data))
}

func amount(t *testing.T, res auditResult, key string) (string, string) {
	t.Helper()
	for _, a := range res.Accounts {
		if a.Key == key {
			return a.Thstrm, a.Frmtrm
		}
	}
	t.Fatalf("account %s not found: %+v (missing %v)", key, res.Accounts, res.Missing)
	return "", ""
}

func TestParseAuditExtractsKeyAccounts(t *testing.T) {
	res := parseFixture(t, []byte(fixture))
	if len(res.Missing) != 0 {
		t.Fatalf("missing %v", res.Missing)
	}
	if res.UnitNote != "백만원" {
		t.Fatalf("unit %q", res.UnitNote)
	}
	cur, prev := amount(t, res, "자산총계")
	if cur != "19136807000000" || prev != "16151958000000" {
		t.Fatalf("자산총계 %s / %s", cur, prev)
	}
	cur, prev = amount(t, res, "매출액")
	if cur != "41898416000000" || prev != "36127644000000" {
		t.Fatalf("매출액 %s / %s", cur, prev)
	}
	cur, prev = amount(t, res, "영업이익")
	if cur != "1636870000000" || prev != "-36630000000" {
		t.Fatalf("영업이익 %s / %s (전기 괄호 음수)", cur, prev)
	}
}

// 주석 섹션의 동명 계정("자산총계 999")이 본문 값을 덮어쓰지 않아야 한다.
func TestParseAuditIgnoresNotesSection(t *testing.T) {
	res := parseFixture(t, []byte(fixture))
	cur, _ := amount(t, res, "자산총계")
	if strings.HasPrefix(cur, "999") {
		t.Fatalf("주석 값이 본문을 덮어씀: %s", cur)
	}
}

func TestParseAuditLossNamedAccountNegated(t *testing.T) {
	loss := strings.Replace(fixture,
		"<TR><TD>영업이익(손실)</TD><TD></TD><TD>1,636,870</TD><TD>(36,630)</TD></TR>",
		"<TR><TD>영업손실</TD><TD></TD><TD>39,624</TD><TD>75,408</TD></TR>", 1)
	res := parseFixture(t, []byte(loss))
	cur, prev := amount(t, res, "영업이익")
	if cur != "-39624000000" || prev != "-75408000000" {
		t.Fatalf("영업손실 부호 반전 실패: %s / %s", cur, prev)
	}
}

// 11번가 실사례: 계정명이 "Ⅲ.영업손실"이면서 금액도 괄호 음수 — 이중 반전으로
// 양수가 되면 안 된다(음수 유지).
func TestParseAuditLossNameWithParenAmountStaysNegative(t *testing.T) {
	loss := strings.Replace(fixture,
		"<TR><TD>영업이익(손실)</TD><TD></TD><TD>1,636,870</TD><TD>(36,630)</TD></TR>",
		"<TR><TD>Ⅲ.영업손실</TD><TD></TD><TD>(39,624)</TD><TD>(75,408)</TD></TR>", 1)
	res := parseFixture(t, []byte(loss))
	cur, prev := amount(t, res, "영업이익")
	if cur != "-39624000000" || prev != "-75408000000" {
		t.Fatalf("괄호 음수 + 손실 계정명 이중 반전: %s / %s", cur, prev)
	}
}

func TestParseAuditEUCKR(t *testing.T) {
	euc := strings.Replace(fixture, `encoding="utf-8"`, `encoding="euc-kr"`, 1)
	enc, err := korean.EUCKR.NewEncoder().Bytes([]byte(euc))
	if err != nil {
		t.Fatal(err)
	}
	res := parseFixture(t, enc)
	if len(res.Missing) != 0 {
		t.Fatalf("euc-kr missing %v", res.Missing)
	}
	cur, _ := amount(t, res, "당기순이익")
	if cur != "1486870000000" {
		t.Fatalf("당기순이익 %s", cur)
	}
}

func TestParseAmountRejectsNoteRefs(t *testing.T) {
	if v := parseAmount("4,5", 1); v != "" {
		t.Fatalf("주석 참조 '4,5'가 금액으로 파싱됨: %s", v)
	}
	if v := parseAmount("△1,234", 1000); v != "-1234000" {
		t.Fatalf("△ 음수 파싱: %s", v)
	}
}
