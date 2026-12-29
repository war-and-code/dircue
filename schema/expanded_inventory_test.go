package schema_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandedInventoryContracts(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"Makefile":           "obj-y += lib/\nall: run\n",
		"lib/Kbuild":         "obj-y += foo.o\n",
		"app/CMakeLists.txt": "add_library(util STATIC a.c)\nadd_executable(tool b.c)\ntarget_link_libraries(tool PRIVATE util)\n",
		"bazel/BUILD": `cc_library(name="a",srcs=["a.c"],deps=[":b"])
cc_library(name="b",srcs=["b.c"])`,
		"test.ipynb": `{"nbformat":4,"cells":[{"cell_type":"code","source":["1"],"outputs":[{"output_type":"display_data","data":{"image/png":"` + strings.Repeat("A", 70<<10) + `"}}]}]}`,
		"mixed.slnx": `<Solution><Project Path="Mixed.csproj"/><Project Path="Native.vcxproj"/></Solution>`, "Mixed.csproj": "<Project/>", "Native.vcxproj": "<Project/>",
		"App.slnx": `<Solution><Project Path="App.csproj"/></Solution>`, "App.csproj": "<Project/>",
		"Cargo.toml": "[package]\nname='example'\nversion='1.0.0'\n", "composer.json": "{}", "main.tf": "terraform {}", "Chart.yaml": "name: test\n",
		"example.cbl": "       IDENTIFICATION DIVISION.\n       PROGRAM-ID. SAMPLE.\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"profile", []string{"analyze", "all", "--assessment", "--formats", "--declarations"}},
		{"map", []string{"map", "--resolution-units"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, compiled := compileExportPair(t, tc.name)
			v := exportCLIValue(t, append(tc.args, "--source", "directory", "--json", root)...)
			if err := compiled.Validate(v); err != nil {
				t.Fatal(err)
			}
		})
	}
}
