package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestMapScopeSettingsAndValidation(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"one.csproj", "two.csproj"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("<Project/>"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) dircuemap.ScopeReport {
		t.Helper()
		out, stderr, err := invoke(append([]string{"map", "scope", "--subtree", ".", root}, args...)...)
		if err != nil {
			t.Fatalf("scope %v: %v (%s)", args, err, stderr)
		}
		var report dircuemap.ScopeReport
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	cpu := runtime.GOMAXPROCS(0)
	r := run("--on-error", "continue", "--preset", "low-memory", "--cpu-limit", "1", "--set", "inventory.files=1", "--budget-files", "10", "--namespace", "nuget:Example.*")
	if len(r.After.Units) != 2 || !r.After.InventoryComplete || r.After.Units[0].NamespaceEvidence == nil || runtime.GOMAXPROCS(0) != cpu {
		t.Fatalf("map settings did not apply and restore: %+v", r)
	}
	r = run("--set", "resolution.max_files=1")
	if r.After.InventoryComplete || r.Status != "partial" || !slices.Contains(r.After.ReasonCodes, "inventory_incomplete") {
		t.Fatalf("resolution limit was ignored: %+v", r)
	}
	out, stderr, err := invoke("map", "scope", "--subtree", ".", "--tree-size", "1", root)
	if err != nil || !strings.Contains(stderr, "tree_size_limit") || !strings.Contains(out, `"tree_size_limit"`) {
		t.Fatalf("missing inventory limit signal: %v, %q, %s", err, stderr, out)
	}
	for _, args := range [][]string{
		{"--source="}, {"--source=bad"}, {"--on-error=bad"}, {"--on-error="}, {"--tree-size=0"}, {"--budget-files=0"}, {"--budget-files=10", "--tree-size=10"},
		{"--rev="}, {"--solution="}, {"--tree="}, {"--set", "source.digest=raw"}, {"--set", "source.digest_bytes=1MiB"},
		{"--set", "attachment.record_limit=100"}, {"--set", "content.intent_observations=1"}, {"--breakdown"}, {"--strategies"},
		{"--base", "HEAD", "--head", "HEAD"}, {"--source", "directory", "--rev", "HEAD"}, {"--preset", "missing"},
	} {
		out, _, err := invoke(append([]string{"map", "scope", "--subtree", ".", root}, args...)...)
		if err == nil || out != "" {
			t.Errorf("accepted %v: %s", args, out)
		}
	}
}

func TestMapScopeHelpAndCapabilitiesAgree(t *testing.T) {
	help, _, err := invoke("map", "scope", "--help")
	if err != nil {
		t.Fatal(err)
	}
	catalog, _, err := invoke("capabilities", "--cli", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var c cliContract
	if err := json.Unmarshal([]byte(catalog), &c); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range c.Commands {
		if strings.Join(cmd.Path, " ") != "dircue map scope" {
			continue
		}
		for _, name := range []string{"breakdown", "strategies", "source", "workers", "budget-files", "set", "preset", "head", "solution"} {
			applicable := name != "breakdown" && name != "strategies"
			flag := "--" + name
			if strings.Contains(help, flag) != applicable || slices.Contains(cmd.RejectedFlags, flag) == applicable ||
				slices.ContainsFunc(cmd.Flags, func(f cliFlagContract) bool { return f.Name == name }) != applicable {
				t.Errorf("scope help or capabilities inaccurate for %s", flag)
			}
		}
		return
	}
	t.Fatal("missing scope contract")
}
