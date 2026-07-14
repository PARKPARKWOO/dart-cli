package broker

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestReadLineHandlesFragmentsAndLimit(t *testing.T) {
	payload := strings.Repeat("x", 130<<10)
	reader := bufio.NewReaderSize(strings.NewReader(payload+"\n"), 1024)
	got, err := readLine(reader, int64(len(payload)))
	if err != nil || string(got) != payload {
		t.Fatalf("len=%d err=%v", len(got), err)
	}

	reader = bufio.NewReaderSize(strings.NewReader(payload+"!\n"), 1024)
	if _, err := readLine(reader, int64(len(payload))); !errors.Is(err, errLineTooLarge) {
		t.Fatalf("oversize error=%v", err)
	}
}

func TestWriteAllWritesCompletePayload(t *testing.T) {
	raw := []byte(strings.Repeat("payload", 1000))
	var out bytes.Buffer
	if err := writeAll(&out, raw); err != nil || !bytes.Equal(out.Bytes(), raw) {
		t.Fatalf("bytes=%d err=%v", out.Len(), err)
	}
}
