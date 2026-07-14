package clilauncher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/PARKPARKWOO/dart-cli/benchmark/policy"
	"github.com/PARKPARKWOO/dart-cli/domains"
)

type recordingInvoker struct {
	op   string
	args map[string]any
	out  any
}

func (i *recordingInvoker) Invoke(_ context.Context, op string, args map[string]any) (any, error) {
	i.op, i.args = op, args
	return i.out, nil
}

func TestCLIHasNoMCPCommandAndL1CatalogIsExact(t *testing.T) {
	domains.RegisterAll()
	surface, err := policy.Validate([]string{"corp.find"})
	if err != nil {
		t.Fatal(err)
	}
	root := newRoot("test", &recordingInvoker{}, surface)
	if command, _, err := root.Find([]string{"mcp"}); err == nil && command.Name() == "mcp" {
		t.Fatal("CLI frontend exposed MCP command")
	}
	stdout := &bytes.Buffer{}
	root.SetOut(stdout)
	root.SetArgs([]string{"ops"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	var catalog []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &catalog); err != nil || len(catalog) != 1 || catalog[0]["name"] != "corp.find" {
		t.Fatalf("catalog=%s err=%v", stdout.Bytes(), err)
	}
	if bytes.HasSuffix(stdout.Bytes(), []byte("\n")) {
		t.Fatalf("L1 catalog has newline: %q", stdout.Bytes())
	}
}

func TestL1CLIUsesTypedArgsAndByteEqualCanonicalPayload(t *testing.T) {
	domains.RegisterAll()
	surface, err := policy.Validate([]string{"corp.find"})
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]any{"candidates": []any{}, "count": 0}
	invoker := &recordingInvoker{out: result}
	root := newRoot("test", invoker, surface)
	stdout := &bytes.Buffer{}
	root.SetOut(stdout)
	root.SetArgs([]string{"call", "corp.find", "-p", "query=삼성전자", "-p", "limit=5", "-p", "listedFirst=true"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if invoker.args["limit"] != 5 || invoker.args["listedFirst"] != true {
		t.Fatalf("typed args=%+v", invoker.args)
	}
	want, _ := json.Marshal(result) // same canonical bytes used by MCP resultJSON
	if !bytes.Equal(stdout.Bytes(), want) {
		t.Fatalf("CLI/MCP payload differs:\ncli=%q\nmcp=%q", stdout.Bytes(), want)
	}
}

func TestL2CatalogIncludesButPolicyDeniesCacheRefresh(t *testing.T) {
	domains.RegisterAll()
	surface, err := policy.Validate(policy.ReadOperationNames())
	if err != nil {
		t.Fatal(err)
	}
	invoker := &recordingInvoker{}
	root := newRoot("test", invoker, surface)
	stdout := &bytes.Buffer{}
	root.SetOut(stdout)
	root.SetArgs([]string{"ops"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(stdout.Bytes(), []byte(`"name":"cache.refresh"`)) {
		t.Fatalf("L2 catalog hid policy entry: %s", stdout.Bytes())
	}
	root = newRoot("test", invoker, surface)
	root.SetArgs([]string{"call", "cache.refresh"})
	if err := root.ExecuteContext(context.Background()); err == nil || err.Error() != "operation denied by benchmark policy" {
		t.Fatalf("cache.refresh error=%v", err)
	}
	if invoker.op != "" {
		t.Fatalf("denied operation reached gateway: %q", invoker.op)
	}
}

func TestParseParamsRejectsMalformedObjects(t *testing.T) {
	for _, input := range []string{"null", `[]`, `{} {`} {
		if _, err := parseParams(nil, input); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
	var usage *usageError
	root := newRoot("test", &recordingInvoker{}, policy.Surface{Mode: policy.L1, Allowed: map[string]struct{}{"corp.find": {}}})
	root.SetArgs([]string{"call", "corp.find", "-p", "limit=not-int", "-p", "query=x"})
	if err := root.ExecuteContext(context.Background()); err == nil || !errors.As(err, &usage) {
		t.Fatalf("typed usage error=%v", err)
	}
}
