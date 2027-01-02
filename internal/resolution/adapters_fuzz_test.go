package resolution

import (
	"bytes"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// Exercise the full path from bounded adapter observations to a saved map.
// Unsupported declarations can yield partial evidence, but the evidence must
// still round-trip and must not depend on scanner arrival order.
func FuzzAdapterMapRoundTrip(f *testing.F) {
	seeds := []struct{ file, body string }{
		{"package.json", `{"workspaces":["a"],"dependencies":{"lib":"file:a"}}`},
		{"pnpm-workspace.yaml", "packages: ['a', '!other']\n"},
		{"pyproject.toml", "[project]\nname='app'\n[tool.uv.workspace]\nmembers=['a']\n"},
		{"requirements.txt", "-r a/base.in\n-c a/limits.txt\n"},
		{"pubspec.yaml", "name: app\nworkspace: [a]\n"},
		{"main.csproj", `<Project><Import Project="a/shared.props"/></Project>`},
		{"Gemfile", "eval_gemfile 'a/Gemfile'\n"},
		{"go.work", "go 1.23\nuse ./a\n"},
		{"settings.gradle", "include ':a'\n"},
		{"build.gradle.kts", `plugins { id("java") }
apply(plugin = "java-library")
dependencies { implementation("org.example:helper:1") }`},
		{"rush.json", `{"pnpmVersion":"9.0.0","projects":[{"projectFolder":"a"}]}`},
		{"deno.jsonc", `{"imports":{"a":"jsr:@a/b@1"},"lock":{"path":"x"},}`},
		{"environment.yml", "dependencies:\n- numpy\n"},
		{"Project.toml", "[deps]\nA = 'x'\n"},
		{"conanfile.py", "class A:\n    requires = 'zlib/1.3.1'\n"},
		{"stack.yaml", "resolver: lts-22.0\n"},
		{"Chart.yaml", "apiVersion: v1\nname: a\n"},
	}
	for i, seed := range seeds {
		f.Add(uint8(i), seed.body, uint16(1000))
	}
	f.Fuzz(func(t *testing.T, which uint8, content string, work uint16) {
		if len(content) > 64<<10 {
			t.Skip()
		}
		seed := seeds[int(which)%len(seeds)]
		files := adapterFiles(map[string]string{seed.file: content, "a/package.json": `{"name":"lib"}`, "a/build.gradle": "", "a/go.mod": "module example.org/lib\ngo 1.23\n"})
		encode := func() []byte {
			r := &Fragment{InventoryComplete: true, Version: Version, RuleSet: RuleSet, Units: []Unit{}, Unassigned: []Unassigned{}}
			Extend(r, files, nil, AdapterLimits{Work: int(work)})
			doc := mapdoc.Document{SchemaVersion: mapdoc.SchemaVersion, Kind: "map", Status: mapdoc.CoverageComplete, Source: mapdoc.Source{Mode: "directory"}, Coverage: []mapdoc.QuestionCoverage{{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"not_bound"}}}}, ResolutionUnits: r}
			data, err := mapdoc.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		first := encode()
		slices.Reverse(files)
		if !bytes.Equal(first, encode()) {
			t.Fatal("inventory changed after reversing observations")
		}
		if _, err := mapdoc.UnmarshalStrict(first); err != nil {
			t.Fatal(err)
		}
	})
}
