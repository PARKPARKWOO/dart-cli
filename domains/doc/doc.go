// Package doc registers disclosure original-document ops (document.xml —
// returns a ZIP of the filing's DSD/XML source; text is extracted locally).
// Shared helpers (Fetch/Decode/Tokenize) are reused by fs.audit.
package doc

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/PARKPARKWOO/dart-cli/core/registry"
	"golang.org/x/text/encoding/korean"
)

const documentPath = "/document.xml"

// File is one entry of the document ZIP, already read into memory.
type File struct {
	Name string
	Data []byte
}

// Fetch downloads the filing ZIP for rceptNo and returns its files.
func Fetch(ctx context.Context, env registry.Env, rceptNo string) ([]File, error) {
	raw, err := env.Client.GetRaw(ctx, documentPath, url.Values{"rcept_no": {rceptNo}})
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("document %s: not a zip (%d bytes): %w", rceptNo, len(raw), err)
	}
	var files []File
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("document %s: open %s: %w", rceptNo, f.Name, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, 64<<20))
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("document %s: read %s: %w", rceptNo, f.Name, err)
		}
		files = append(files, File{Name: f.Name, Data: data})
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("document %s: empty zip", rceptNo)
	}
	return files, nil
}

// Main picks the primary report file: exact "<rceptNo>.xml" if present,
// otherwise the largest *.xml, otherwise the largest file.
func Main(files []File, rceptNo string) File {
	for _, f := range files {
		if f.Name == rceptNo+".xml" {
			return f
		}
	}
	sorted := append([]File(nil), files...)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i].Data) > len(sorted[j].Data) })
	for _, f := range sorted {
		if strings.HasSuffix(strings.ToLower(f.Name), ".xml") {
			return f
		}
	}
	return sorted[0]
}

// Decode converts DART document bytes to UTF-8. DART filings are commonly
// EUC-KR; honor the XML declaration when present, otherwise fall back to
// UTF-8 validity.
func Decode(data []byte) []byte {
	head := strings.ToLower(string(data[:min(len(data), 200)]))
	eucDeclared := strings.Contains(head, "euc-kr") || strings.Contains(head, "ks_c_5601")
	if !eucDeclared && utf8.Valid(data) {
		return data
	}
	out, err := korean.EUCKR.NewDecoder().Bytes(data)
	if err != nil {
		return data
	}
	return out
}

// Line is one logical line of a document: table rows keep their cells,
// plain text becomes a single-cell line.
type Line struct {
	Cells []string
	Row   bool // true when it came from a <TR> table row
}

// Tokenize flattens DSD/XML markup into lines. It is deliberately not a
// strict XML parse: DART sources mix SGML-ish uppercase tags (TABLE, TR,
// TD, TE, TU, TITLE, P) with free text, and malformed fragments occur.
func Tokenize(data []byte) []Line {
	s := string(Decode(data))
	var (
		lines   []Line
		row     []string
		buf     strings.Builder
		inRow   bool
		i, n    = 0, len(s)
		cellTag = map[string]bool{"TD": true, "TE": true, "TU": true, "TH": true}
	)
	flushText := func() {
		t := clean(buf.String())
		buf.Reset()
		if t == "" {
			return
		}
		if inRow {
			row = append(row, t)
		} else {
			lines = append(lines, Line{Cells: []string{t}})
		}
	}
	flushRow := func() {
		flushText()
		if len(row) > 0 {
			lines = append(lines, Line{Cells: row, Row: true})
			row = nil
		}
		inRow = false
	}
	for i < n {
		c := s[i]
		if c != '<' {
			buf.WriteByte(c)
			i++
			continue
		}
		end := strings.IndexByte(s[i:], '>')
		if end < 0 {
			break
		}
		tag := s[i+1 : i+end]
		i += end + 1
		closing := strings.HasPrefix(tag, "/")
		name := strings.ToUpper(strings.TrimPrefix(tag, "/"))
		if sp := strings.IndexAny(name, " \t\r\n"); sp >= 0 {
			name = name[:sp]
		}
		switch {
		case name == "TR":
			if closing {
				flushRow()
			} else {
				flushRow() // unterminated previous row
				inRow = true
			}
		case cellTag[name]:
			if closing {
				t := clean(buf.String())
				buf.Reset()
				if inRow {
					row = append(row, t) // keep empty cells for column alignment
				} else if t != "" {
					lines = append(lines, Line{Cells: []string{t}})
				}
			}
		case name == "TABLE" || name == "TABLE-GROUP" || name == "P" || name == "TITLE" || name == "PGBRK":
			if closing || name == "PGBRK" {
				if inRow {
					flushRow()
				} else {
					flushText()
				}
			}
		}
	}
	flushRow()
	return lines
}

var entityReplacer = strings.NewReplacer(
	"&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ", "&cr;", " ", "&amp;", "&",
)

func clean(s string) string {
	return strings.Join(strings.Fields(entityReplacer.Replace(s)), " ")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func Register() {
	registry.Register(registry.Operation{
		Name: "doc.fetch", Summary: "공시 원문 다운로드·텍스트 추출 (사업보고서·감사보고서 등 전 공시)",
		KeyRequired: true,
		Params: []registry.Param{
			{Name: "rceptNo", In: "query", Type: "string", Required: true, Desc: "14자리 접수번호 (filing.list로 조회)"},
			{Name: "file", In: "query", Type: "string", Required: false, Desc: "ZIP 내 파일명 부분일치 선택 (기본: 본문 자동 선택)"},
			{Name: "maxChars", In: "query", Type: "int", Required: false, Desc: "텍스트 최대 길이 (기본 500000, 0=무제한)"},
		},
		Invoke: func(ctx context.Context, env registry.Env, in map[string]any) (any, error) {
			rcept := registry.Str(in, "rceptNo")
			files, err := Fetch(ctx, env, rcept)
			if err != nil {
				return nil, err
			}
			names := make([]map[string]any, 0, len(files))
			for _, f := range files {
				names = append(names, map[string]any{"name": f.Name, "bytes": len(f.Data)})
			}
			sel := Main(files, rcept)
			if want := registry.Str(in, "file"); want != "" {
				found := false
				for _, f := range files {
					if strings.Contains(f.Name, want) {
						sel, found = f, true
						break
					}
				}
				if !found {
					return nil, fmt.Errorf("document %s: no file matching %q", rcept, want)
				}
			}
			var b strings.Builder
			for _, ln := range Tokenize(sel.Data) {
				b.WriteString(strings.Join(ln.Cells, "\t"))
				b.WriteByte('\n')
			}
			text := b.String()
			maxChars := registry.Int(in, "maxChars")
			if _, given := in["maxChars"]; !given {
				maxChars = 500000
			}
			truncated := false
			if maxChars > 0 && len(text) > maxChars {
				text, truncated = text[:maxChars], true
			}
			return map[string]any{
				"rcept_no": rcept, "files": names, "selected": sel.Name,
				"text": text, "truncated": truncated,
				"viewer_url": "https://dart.fss.or.kr/dsaf001/main.do?rcpNo=" + rcept,
			}, nil
		},
	})
}
