package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/schema"
)

func TestSnapshotAncestorCoverage(t *testing.T) {
	const parent = "<groupId>g</groupId><artifactId>root</artifactId><version>1</version>"
	const nuget = `<Project><ItemGroup><PackageReference Include="Lib"/></ItemGroup></Project>`
	const props = `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Lib" Version="1.0.0"/></ItemGroup></Project>`
	const node = `{"name":"app","dependencies":{"lib":"1.0.0"}}`
	const module = "module example.org/app\n\ngo 1.21\n"
	const ancestor = "git_subtree_ancestor_inputs_uninspected"
	scoped := map[string]string{
		"m/pom.xml":                          "<project><parent>" + parent + "</parent><artifactId>app</artifactId></project>",
		"m/App.csproj":                       nuget,
		"m/Build.csproj":                     `<Project><ItemGroup><PackageReference Include="Lib" Version="$(LibVersion)"/></ItemGroup></Project>`,
		"m/central/App.csproj":               nuget,
		"m/central/Directory.Packages.props": strings.Replace(props, "1.0.0", "$(LibVersion)", 1),
		"m/missing/App.csproj":               nuget,
		"m/missing/Directory.Packages.props": strings.Replace(props, "Lib", "Other", 1),
		"m/package.json":                     node,
		"m/go.mod":                           module,
		"m/relative/package.json":            `{"name":"relative","dependencies":{"lib":"file:../../lib"}}`,
	}
	standalone := map[string]string{
		"pom.xml":                  "<project>" + parent + "</project>",
		"App.csproj":               nuget,
		"Directory.Packages.props": props,
		"package.json":             node,
		"go.mod":                   module,
	}
	for _, source := range []string{"git", "directory"} {
		for _, scope := range []string{"m", "."} {
			t.Run(source+"/"+scope, func(t *testing.T) {
				root, out := t.TempDir(), t.TempDir()
				run := historyGit(t, root)
				files := standalone
				if scope == "m" {
					files = scoped
				}
				writeCLILockfileFixture(t, root, files)
				subtree := source == "git" && scope == "m"
				disclosed := subtree || source == "directory"
				save := func(version string) string {
					t.Helper()
					if scope == "m" {
						writeCLILockfileFixture(t, root, map[string]string{
							"pom.xml":                  "<project>" + parent + "<properties><lib>" + version + "</lib></properties></project>",
							"Directory.Packages.props": strings.Replace(props, "1.0.0", version, 1),
							"Directory.Build.props":    "<Project><PropertyGroup><LibVersion>" + version + "</LibVersion></PropertyGroup></Project>",
							"package.json":             `{"name":"root","workspaces":["m"],"overrides":{"lib":"` + version + `"}}`,
							"go.work":                  "go 1.21\nuse ./m\nreplace example.org/lib => example.org/lib v" + version + "\n",
						})
					}
					run("add", ".")
					run("commit", "--allow-empty", "-qm", version)
					raw, stderr, err := invoke("snapshot", "--source", source, "--resolution-units", filepath.Join(root, scope))
					if err != nil {
						t.Fatalf("snapshot: %v %s", err, stderr)
					}
					var snap dircuemap.SnapshotReport
					if err := json.Unmarshal([]byte(raw), &snap); err != nil {
						t.Fatal(err)
					}
					if snap.Selection.AncestorInputsUninspected != disclosed {
						t.Errorf("selection: %+v", snap.Selection)
					}
					if subtree {
						for _, unit := range snap.Map.ResolutionUnits.Units {
							if unit.Fingerprint.Status != "partial" || unit.Fingerprint.Digest != "" || !slices.Contains(unit.ReasonCodes, ancestor) {
								t.Errorf("unsafe subtree fingerprint: %s %+v %v", unit.ID, unit.Fingerprint, unit.ReasonCodes)
							}
						}
					}
					file := filepath.Join(out, version+".json")
					if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
						t.Fatal(err)
					}
					return file
				}
				base, head := save("1.0.0"), save("2.0.0")
				raw, stderr, err := invoke("compare", "--json", base, head)
				if err != nil {
					t.Fatalf("compare: %v %s", err, stderr)
				}
				var value any
				if err := json.Unmarshal([]byte(raw), &value); err != nil {
					t.Fatal(err)
				}
				if err := schema.ValidateSnapshotComparison(value); err != nil {
					t.Fatal(err)
				}
				var report dircuemap.SnapshotComparison
				if err := json.Unmarshal([]byte(raw), &report); err != nil {
					t.Fatal(err)
				}
				md, stderr, err := invoke("compare", "--markdown", base, head)
				if err != nil {
					t.Fatalf("compare: %v %s", err, stderr)
				}
				if report.Base.Selection.AncestorInputsUninspected != disclosed || report.Head.Selection.AncestorInputsUninspected != disclosed ||
					strings.Contains(md, "Files above the scan root were not inspected.") != disclosed {
					t.Errorf("ancestor disclosure, want %v: %+v\n%s", disclosed, report.Base.Selection, md)
				}
				units := report.ResolutionUnits
				if scope == "." {
					if len(units.Units) != 4 || units.Coverage != "complete" {
						t.Errorf("unexpected root coverage: %+v", units.ComparisonCoverage)
					}
				} else if len(units.Units) != 8 || units.Coverage != "partial" {
					t.Errorf("unexpected scoped coverage: %+v (%d units)", units.ComparisonCoverage, len(units.Units))
				}
				for _, unit := range units.Units {
					if scope == "." {
						if unit.Status != "unchanged" || unit.DependencyDelta.Coverage != "complete" {
							t.Errorf("overqualified: %+v", unit)
						}
						continue
					}
					reason := ancestor
					if !subtree {
						switch unit.ID {
						case "maven:pom.xml":
							reason = "parent_outside_inventory"
						case "nuget:App.csproj", "nuget:missing/App.csproj":
							reason = "missing_central_package_input"
						case "nuget:Build.csproj", "nuget:central/App.csproj":
							reason = "msbuild_version_expression_unevaluated"
						case "npm:relative/package.json":
							reason = "outside_selected_inventory"
						default:
							continue // No evidence of an ancestor in a standalone directory.
						}
					}
					if unit.Status != "unmappable" || unit.Reason != reason || unit.DependencyDelta.Coverage != "partial" || !slices.Contains(unit.DependencyDelta.Reasons, reason) ||
						!strings.Contains(md, "- unmappable "+evidenceLabel(unit.ID)+" · declarations partial · "+evidenceLabel(reason)) {
						t.Errorf("missing ancestor qualification: %+v", unit)
					}
				}
			})
		}
	}
}
