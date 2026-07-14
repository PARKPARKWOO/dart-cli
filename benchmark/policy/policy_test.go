package policy

import (
	"testing"

	"github.com/PARKPARKWOO/dart-cli/domains"
)

func TestModeValidationAndCatalogContracts(t *testing.T) {
	domains.RegisterAll()
	l1, err := Validate([]string{"corp.find"})
	if err != nil || l1.Mode != L1 || len(Catalog(l1)) != 1 || Catalog(l1)[0].Name != "corp.find" {
		t.Fatalf("l1=%+v err=%v catalog=%v", l1, err, Catalog(l1))
	}
	l2, err := Validate(ReadOperationNames())
	if err != nil || l2.Mode != L2 {
		t.Fatalf("l2=%+v err=%v", l2, err)
	}
	foundDenied := false
	for _, op := range Catalog(l2) {
		if op.Name == DeniedOperation {
			foundDenied = true
		}
	}
	if !foundDenied || l2.Allows(DeniedOperation) {
		t.Fatalf("cache.refresh visibility/deny contract failed")
	}
	if _, err := Validate([]string{"corp.find", "corp.profile"}); err == nil {
		t.Fatal("partial L2 allowlist accepted")
	}
}
