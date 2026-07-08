package opendart

import (
	"errors"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/core/transport"
)

func TestParseParamsMergesDataAndPairs(t *testing.T) {
	got, err := parseParams([]string{"query=쿠팡", "limit=5"}, `{"listedFirst":true,"limit":10}`)
	if err != nil {
		t.Fatal(err)
	}
	if got["query"] != "쿠팡" || got["listedFirst"] != true || got["limit"] != "5" {
		t.Fatalf("%+v", got)
	}
}

func TestExitCodes(t *testing.T) {
	if exitCode(&usageError{errors.New("x")}) != 3 {
		t.Fatal("usage → 3")
	}
	if exitCode(&transport.APIError{Status: "020", Message: "quota"}) != 4 {
		t.Fatal("quota → 4")
	}
	if exitCode(&transport.APIError{Status: "010", Message: "key"}) != 2 {
		t.Fatal("key → 2")
	}
	if exitCode(&transport.APIError{Status: "100", Message: "param"}) != 1 {
		t.Fatal("api → 1")
	}
}
