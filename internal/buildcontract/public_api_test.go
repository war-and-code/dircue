package buildcontract

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const modulePath = "github.com/war-and-code/dircue/v2"

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// Use the toolchain running these tests and the existing module cache.
// Neither a surrounding workspace nor a network fetch can satisfy an import.
func runGo(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GONOPROXY=none", "GOSUMDB=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v\n%s%s", strings.Join(args, " "), err, out, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func TestPublicPackages(t *testing.T) {
	want := map[string]string{
		modulePath:                 "main",
		modulePath + "/dircuemap":  "dircuemap",
		modulePath + "/pkg/mapdoc": "mapdoc",
		modulePath + "/schema":     "schema",
	}
	// Test-only directories have no importable Go sources. Check every other
	// library, including packages added outside pkg/ or inside tools and tests.
	const format = "{{if or .GoFiles .CgoFiles}}{{.ImportPath}} {{.Name}}{{end}}"
	packages := runGo(t, moduleRoot(t), "list", "-f", format, "./...")
	for line := range strings.Lines(packages) {
		path, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			t.Fatalf("unexpected go list output: %q", line)
		}
		if expected, supported := want[path]; supported {
			if name != expected {
				t.Errorf("%s declares package %s, want %s", path, name, expected)
			}
			delete(want, path)
		} else if name != "main" && !strings.Contains(path+"/", "/internal/") {
			t.Errorf("unexpected importable package %s", path)
		}
	}
	for path := range want {
		t.Errorf("missing public package %s", path)
	}
}

//go:embed testdata/consumer_test.go
var consumer []byte

func TestExternalConsumer(t *testing.T) {
	root := moduleRoot(t)
	dir := t.TempDir()
	rootMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	// A separate module path makes the compiler enforce Go's internal boundary.
	// Listing dircue's own requirements keeps Go from loading go.mod files that
	// building dircue never downloads, so this also passes on a fresh cache.
	requirements, ok := strings.CutPrefix(string(rootMod), "module "+modulePath+"\n")
	if !ok {
		t.Fatal("go.mod does not start with the expected module path")
	}
	mod := fmt.Sprintf("module example.com/consumer\n%s\nrequire %s v2.0.0\nreplace %s => %q\n",
		requirements, modulePath, modulePath, filepath.ToSlash(root))
	for name, data := range map[string][]byte{"go.mod": []byte(mod), "go.sum": sum, "consumer_test.go": consumer} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Only the temporary consumer's go.mod may change.
	runGo(t, dir, "test", "-mod=mod", "-count=1", ".")
}
