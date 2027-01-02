package dircuemap_test

import (
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestNamespaceSourcesSurviveStrictRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, id, pattern string
		files             map[string]string
		want              map[string]string
		partial           bool
	}{
		{"Go workspace", "go:go.work", "go:github.com/corp/*", map[string]string{
			"go.work":    "go 1.24\nuse ./app\nreplace github.com/public/pkg => github.com/corp/work-fork v1.2.3\n",
			"app/go.mod": "module example.org/app\n\ngo 1.24\nrequire github.com/corp/lib v1.0.0\nreplace github.com/public/tool v1.0.0 => github.com/corp/mod-fork v1.0.1\nreplace github.com/corp/removed => github.com/public/replacement v1.0.0\ntool github.com/corp/tools/cmd/gen\n",
		}, map[string]string{
			"github.com/corp/lib@v1.0.0":                                       "app/go.mod go-require",
			"github.com/public/pkg => github.com/corp/work-fork@v1.2.3":        "go.work go-remote-replacement",
			"github.com/public/tool@v1.0.0 => github.com/corp/mod-fork@v1.0.1": "app/go.mod go-remote-replacement",
			"github.com/corp/tools/cmd/gen":                                    "app/go.mod tool",
		}, false},
		{"NuGet", "nuget:App.csproj", "nuget:example.*", map[string]string{
			"App.csproj":               `<Project><itemgroup><packagereference include="Example.Lower"/><PackageDownload Include="Example.Download" Version="[1.0.0]"/><PackageReference Include="Example.Skip" exCLUDE="Example.Skip"/></itemgroup></Project>`,
			"Directory.Packages.props": `<Project><ITEMGROUP><GLOBALPACKAGEREFERENCE INCLUDE="Example.Global"/><packageversion include="Example.Managed"/></ITEMGROUP></Project>`,
			"packages.config":          `<PACKAGES><PACKAGE ID="Example.Legacy"/></PACKAGES>`,
		}, map[string]string{
			"Example.Lower": "App.csproj package-reference", "Example.Download": "App.csproj package-download",
			"Example.Global": "Directory.Packages.props global-package-reference", "Example.Managed": "Directory.Packages.props package-version",
			"Example.Legacy": "packages.config package-reference",
		}, true},
		{"npm URL and workspace", "npm:package.json", "npm:@corp/*", map[string]string{
			"package.json": `{"name":"app","dependencies":{"@corp/url":"https://user:secret@example.invalid/private.tgz","@corp/local":"workspace:*","@corp/alias":"npm:other@1"}}`,
		}, map[string]string{"@corp/url": "package.json npm-dependency", "@corp/local": "package.json npm-workspace-dependency"}, true},
		{"Cargo separators", "cargo:Cargo.toml", "cargo:corp-core", map[string]string{"Cargo.toml": "[package]\nname='app'\nversion='0.1.0'\n[dependencies]\ncorp_core='1'\n"}, map[string]string{"corp_core 1": "Cargo.toml cargo-dependency"}, false},
		{"Nested requirements", "python:requirements.txt", "pypi:corp.*", map[string]string{
			"requirements.txt": "--constraint=limits.txt\n--requirement=base.txt\n", "limits.txt": "-r pins.in\n-r common.in\n", "pins.in": "corp-pin==1\n", "base.txt": "-r common.in\n", "common.in": "Corp_Sdk==1.2.3\n",
		}, map[string]string{"Corp_Sdk==1.2.3": "common.in python-dependency"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeInventoryFiles(t, root, tc.files)
			var first *mapdoc.NamespaceEvidence
			for _, workers := range []int{1, 8} {
				doc := buildInventory(t, root, dircuemap.Options{Source: "directory", NamespacePatterns: []string{tc.pattern}, Workers: workers})
				ns := inventoryUnit(t, doc, tc.id).NamespaceEvidence
				wantStatus := "complete"
				if tc.partial {
					wantStatus = "partial"
				}
				if ns == nil || ns.Status != wantStatus || len(ns.Matches) != len(tc.want) {
					t.Fatalf("namespace evidence %+v", ns)
				}
				got := make(map[string]string)
				for _, m := range ns.Matches {
					got[m.Coordinate] = m.Manifest + " " + m.Kind
				}
				if !reflect.DeepEqual(got, tc.want) || first != nil && !reflect.DeepEqual(first, ns) {
					t.Fatalf("got %+v, want %+v", got, tc.want)
				}
				first = ns
			}
		})
	}
}

func TestNamespacePnpmLiteralWorkspaceKey(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"pnpm-workspace.yaml": "packages:\n  - 'packages/*'\n", "packages/app/package.json": `{"name":"app","dependencies":{"@corp/core":"workspace:*" }}`})
	doc := buildInventory(t, root, dircuemap.Options{Source: "directory", NamespacePatterns: []string{"npm:@corp/*"}})
	for _, u := range doc.ResolutionUnits.Units {
		if u.Ecosystem != "pnpm" {
			continue
		}
		ns := u.NamespaceEvidence
		if ns == nil || ns.Status != "partial" || len(ns.Matches) != 1 || ns.Matches[0].Manifest != "packages/app/package.json" || ns.Matches[0].Coordinate != "@corp/core" {
			t.Fatalf("%+v", ns)
		}
		return
	}
	t.Fatal("missing pnpm workspace")
}
