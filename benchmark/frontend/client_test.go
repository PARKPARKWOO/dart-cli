package frontend

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/benchmark/protocol"
)

func TestClientEnforcesResultLimitAfterEnvelopeDecode(t *testing.T) {
	client := &Client{responseLimit: 1024}
	result, _ := json.Marshal(strings.Repeat("x", 1100))
	line, _ := json.Marshal(protocol.Response{ID: "1", OK: true, Result: result})
	if _, err := client.decodeResponse("1", line); err == nil {
		t.Fatal("oversized result hidden inside protocol overhead was accepted")
	}
}

func TestClientRejectsMalformedResponseContracts(t *testing.T) {
	client := &Client{responseLimit: 4096}
	for _, line := range [][]byte{
		[]byte(`{"id":"wrong","ok":true,"result":{}}`),
		[]byte(`{"id":"1","ok":true,"error":"bad","result":{}}`),
		[]byte(`{"id":"1","ok":false}`),
		[]byte(`{"id":"1","ok":true,"result":{},"extra":1}`),
	} {
		if _, err := client.decodeResponse("1", line); err == nil {
			t.Fatalf("accepted %s", line)
		}
	}
}
