package corpcache

import (
	"regexp"
	"sort"
	"strings"
)

// 법인 형태 접미사·접두사 — 유사도 비교 전 제거
var corpSuffix = regexp.MustCompile(`(주식회사|유한회사|유한책임회사|합자회사|합명회사|\(주\)|㈜)`)

var (
	stockCodeRe = regexp.MustCompile(`^\d{6}$`)
	corpCodeRe  = regexp.MustCompile(`^\d{8}$`)
)

// Find runs the 5-stage cascade:
// stock exact → corp_code exact → name exact → substring → fuzzy (Dice ≥ 0.3).
// Never prompts; ambiguity is returned as multiple candidates.
func (c *Cache) Find(query string, limit int, listedFirst bool) []Record {
	q := strings.TrimSpace(query)
	if q == "" || len(c.records) == 0 {
		return []Record{}
	}
	if limit <= 0 {
		limit = 10
	}
	// 1) 종목코드 정확 (6자리 숫자)
	if stockCodeRe.MatchString(q) {
		if i, ok := c.byStock[q]; ok {
			return []Record{c.records[i]}
		}
	}
	// 2) corp_code 정확 (8자리 숫자)
	if corpCodeRe.MatchString(q) {
		if i, ok := c.byCode[q]; ok {
			return []Record{c.records[i]}
		}
	}
	// 3) 이름 정확 (case-fold)
	if idxs, ok := c.byName[strings.ToLower(q)]; ok {
		return c.take(idxs, limit, listedFirst)
	}
	// 4) 부분문자열
	var subs []int
	ql := strings.ToLower(q)
	for i, r := range c.records {
		if strings.Contains(strings.ToLower(r.CorpName), ql) {
			subs = append(subs, i)
		}
	}
	if len(subs) > 0 {
		return c.take(subs, limit, listedFirst)
	}
	// 5) 접미사 제거 + rune bigram Dice
	qn := normalize(q)
	type scored struct {
		idx   int
		score float64
	}
	var hits []scored
	for i, r := range c.records {
		s := dice(qn, normalize(r.CorpName))
		if s >= 0.3 {
			hits = append(hits, scored{i, s})
		}
	}
	sort.Slice(hits, func(a, b int) bool { return hits[a].score > hits[b].score })
	idxs := make([]int, 0, len(hits))
	for _, h := range hits {
		idxs = append(idxs, h.idx)
	}
	return c.take(idxs, limit, listedFirst)
}

func (c *Cache) take(idxs []int, limit int, listedFirst bool) []Record {
	out := make([]Record, 0, len(idxs))
	for _, i := range idxs {
		out = append(out, c.records[i])
	}
	if listedFirst {
		sort.SliceStable(out, func(a, b int) bool {
			return out[a].StockCode != "" && out[b].StockCode == ""
		})
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func normalize(s string) string {
	s = corpSuffix.ReplaceAllString(s, "")
	return strings.ToLower(strings.Join(strings.Fields(s), ""))
}

// dice computes the Sørensen–Dice coefficient over rune bigrams.
func dice(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < 2 || len(rb) < 2 {
		if a == b && a != "" {
			return 1
		}
		return 0
	}
	grams := map[string]int{}
	for i := 0; i+1 < len(ra); i++ {
		grams[string(ra[i:i+2])]++
	}
	inter := 0
	for i := 0; i+1 < len(rb); i++ {
		g := string(rb[i : i+2])
		if grams[g] > 0 {
			grams[g]--
			inter++
		}
	}
	return 2 * float64(inter) / float64(len(ra)-1+len(rb)-1)
}
