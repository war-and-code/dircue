package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMapLibraryCLIParity(t *testing.T) {
	cases := []struct {
		name    string
		files   map[string]string
		args    []string
		options func(*dircuemap.Options)
	}{
		{name: "ecosystem_limits", files: map[string]string{"a/package.json": "{}", "b/package.json": "{}", "a/.npmrc": "", "b/.npmrc": ""}, args: []string{"--set", "declarations.documents=1", "--set", "declarations.input_bytes=1KiB", "--set", "registries.max_configurations=1"}, options: func(o *dircuemap.Options) {
			o.DeclarationMaxDocuments = 1
			o.DeclarationMaxInputBytes = 1024
			o.RegistryMaxConfigurations = 1
		}},
		{name: "go", files: map[string]string{"go.mod": "module example.org/demo\n\ngo 1.22\n", "main.go": "package main\nfunc main() {}\n", "Dockerfile": "FROM scratch\n"}},
		{name: "node_bounded", files: map[string]string{"package.json": "{\"name\":\"demo\",\"version\":\"1.0.0\"}", "app.js": "console.log('hello')\n"}, args: []string{"--budget-files", "1", "--set", "source.digest=off"}, options: func(o *dircuemap.Options) { o.MaxFiles = 1; o.DigestScope = "off" }},
		{name: "raw_sha256_settings", files: map[string]string{"package.json": "{\"name\":\"demo\"}", "app.js": strings.Repeat("x", 1<<20+1)}, args: []string{"--workers", "1", "--set", "source.digest=raw", "--set", "source.digest_format=sha256", "--set", "source.digest_bytes=0", "--set", "content.summarize_trees=off"}, options: func(o *dircuemap.Options) {
			o.Workers = 1
			o.DigestScope = "raw"
			o.DigestFormat = "sha256"
			o.DigestBytes = -1
			o.DisableTreeSummary = true
		}},
		{name: "resolution_units", files: map[string]string{
			"pom.xml":     "<project><modules><module>app</module></modules></project>",
			"app/pom.xml": "<project><artifactId>app</artifactId></project>",
		}, args: []string{"--resolution-units"}, options: func(o *dircuemap.Options) { o.ResolutionUnits = true }},
		{name: "resolution_budget", files: map[string]string{
			"pom.xml":     "<project><modules><module>app</module></modules></project>",
			"app/pom.xml": "<project><artifactId>app</artifactId></project>",
		}, args: []string{"--resolution-units", "--set", "resolution.work=1"}, options: func(o *dircuemap.Options) { o.ResolutionUnits = true; o.ResolutionWork = 1 }},
		{name: "resolution_manifest_bytes", files: map[string]string{"package.json": `{"name":"demo"}`}, args: []string{"--resolution-units", "--set", "resolution.max_bytes=1"}, options: func(o *dircuemap.Options) { o.ResolutionUnits = true; o.ResolutionMaxBytes = 1 }},
		{name: "resolution_lockfile_bytes", files: map[string]string{"package.json": `{"name":"demo"}`, "package-lock.json": `{"name":"demo","lockfileVersion":3,"packages":{}}`}, args: []string{"--resolution-units", "--set", "resolution.lockfile_bytes=1"}, options: func(o *dircuemap.Options) { o.ResolutionUnits = true; o.ResolutionLockfileBytes = 1 }},
		{name: "resolution_adapter_limits", files: map[string]string{
			"package.json": `{"name":"demo"}`, "package-lock.json": `{"name":"demo","lockfileVersion":3,"packages":{}}`, "nested/package.json": `{"name":"nested"}`,
		}, args: []string{"--resolution-units", "--set", "resolution.max_files=1", "--set", "resolution.max_bytes=64KiB", "--set", "resolution.lockfile_bytes=1KiB"}, options: func(o *dircuemap.Options) {
			o.ResolutionUnits = true
			o.ResolutionMaxFiles = 1
			o.ResolutionMaxBytes = 64 << 10
			o.ResolutionLockfileBytes = 1 << 10
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, contents := range tc.files {
				p := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(contents), 0644); err != nil {
					t.Fatal(err)
				}
			}
			opts := dircuemap.DefaultOptions()
			opts.Source = "directory"
			if tc.options != nil {
				tc.options(&opts)
			}
			doc, err := dircuemap.Build(context.Background(), root, opts)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "resolution_budget" {
				limited := false
				if doc.ResolutionUnits != nil {
					for _, u := range doc.ResolutionUnits.Units {
						limited = limited || slices.Contains(u.ReasonCodes, "resolution_limit")
					}
					for _, u := range doc.ResolutionUnits.Unassigned {
						limited = limited || u.Reason == "resolution_limit"
					}
				}
				if !limited {
					t.Fatalf("budget did not mark incomplete results: %+v", doc.ResolutionUnits)
				}
			}
			want, err := mapdoc.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			args := append([]string{"map", "--json", "--source", "directory"}, tc.args...)
			args = append(args, root)
			if err := Execute(context.Background(), args, &out, &stderr); err != nil {
				t.Fatalf("CLI: %v; stderr: %s", err, stderr.String())
			}
			if !bytes.Equal(mapFacts(t, out.String()), want) {
				t.Fatalf("library and CLI differ:\nlibrary: %s\nCLI: %s", want, out.Bytes())
			}
		})
	}
}

func TestMapLibraryCLIGitParity(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/git\n\ngo 1.22\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "go.mod"}, {"-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	options := dircuemap.DefaultOptions()
	options.Source = "git"
	doc, err := dircuemap.Build(context.Background(), root, options)
	if err != nil {
		t.Fatal(err)
	}
	want, err := mapdoc.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := Execute(context.Background(), []string{"map", "--json", "--source", "git", root}, &out, &stderr); err != nil {
		t.Fatalf("CLI: %v: %s", err, stderr.String())
	}
	if !bytes.Equal(mapFacts(t, out.String()), want) {
		t.Fatal("Git map differs between library and CLI")
	}
}

func TestForestResidualObservations(t *testing.T) {
	root := t.TempDir()
	for name, data := range map[string]string{
		"RUN.jcl":      "//JOB1 JOB (ACCT)\n",
		"Dockerfile":   "FROM scratch\n",
		"package.json": `{"name":"app","dependencies":{"pg":"8.0.0"}}`,
		"app.js":       "console.log('app');\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out, stderr, err := invoke("map", "--forest", "--source", "directory", "--json", root)
	if err != nil {
		t.Fatalf("%v: %s", err, stderr)
	}
	var forest ForestDocument
	if err := json.Unmarshal([]byte(out), &forest); err != nil {
		t.Fatal(err)
	}
	if forest.Residual == nil {
		t.Fatal("missing residual map")
	}
	deployed, capable, job := false, false, false
	for _, n := range forest.Residual.Nodes {
		job = job || n.Properties["role"] == "mainframe_job"
		deployed = deployed || n.Kind == mapdoc.NodeDeployable
		capable = capable || n.Kind == mapdoc.NodeCapability
	}
	if !deployed || !capable || !job {
		t.Fatalf("deployable=%v capability=%v job=%v", deployed, capable, job)
	}
}
