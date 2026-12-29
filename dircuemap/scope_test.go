package dircuemap_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/maphooks"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestScopeEnclosingInputsAndGitRange(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"Directory.Build.props": "<Project/>", "src/App.csproj": "<Project/>", "other/Other.csproj": "<Project/>", "App.slnx": `<Solution><Project Path="src/App.csproj"/></Solution>`, "README.md": "initial"})
	scope := func(q dircuemap.ScopeRequest) dircuemap.ScopeReport {
		t.Helper()
		r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, q := range []dircuemap.ScopeRequest{{Subtree: "src"}, {Solution: "App.slnx"}} {
		r := scope(q)
		if len(r.After.Units) != 1 || !slices.ContainsFunc(r.After.Units[0].Inputs, func(in mapdoc.ResolutionInput) bool { return in.Path == "Directory.Build.props" }) || r.After.Source.Digest != nil {
			t.Fatalf("scope %+v: %+v", q, r)
		}
	}
	for _, q := range []dircuemap.ScopeRequest{{}, {Subtree: ".."}, {Solution: "/App.sln"}, {Subtree: "a\\b"}, {Head: "HEAD"}, {Subtree: "src", Solution: "App.slnx"}} {
		if _, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q); err == nil {
			t.Fatalf("accepted %+v", q)
		}
	}
	git := scopeGitFixture(t, root)
	pair := dircuemap.ScopeRequest{Base: "HEAD~1", Head: "HEAD"}
	writeInventoryFiles(t, root, map[string]string{"README.md": "edited"})
	git("commit", "-qam", "readme")
	r := scope(pair)
	if len(r.After.Units)+len(r.Before.Units) != 0 || !slices.Equal(r.ChangedPaths, []string{"README.md"}) {
		t.Fatal("unrelated change selected units")
	}
	if err := os.Remove(filepath.Join(root, "Directory.Build.props")); err != nil {
		t.Fatal(err)
	}
	git("commit", "-qam", "remove shared settings")
	writeInventoryFiles(t, root, map[string]string{"Directory.Build.props": "dirty", "new/Untracked.csproj": "<Project/>"})
	r = scope(pair)
	if len(r.Before.Units) != 2 || len(r.After.Units) != 2 || !slices.Equal(r.ChangedPaths, []string{"Directory.Build.props"}) || r.Before.Source.Commit == r.After.Source.Commit {
		t.Fatalf("lost shared input fanout: %+v", r)
	}
	git("rm", "-q", "src/App.csproj")
	git("commit", "-qm", "remove project")
	r = scope(pair)
	if len(r.Before.Units) != 1 || len(r.After.Units) != 0 {
		t.Fatalf("lost deleted project: %+v", r)
	}
}

func scopeGitFixture(t *testing.T, root string) func(...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git fixture unavailable")
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, b)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "base")
	return git
}

func TestScopeResolutionParityAndReadCost(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"Directory.Build.props":            "<Project/>",
		"Directory.Packages.props":         "<Project/>",
		"NuGet.Config":                     "<configuration/>",
		"global.json":                      `{"sdk":{"version":"8.0.100"}}`,
		"src/App.csproj":                   "<Project/>",
		"src-other/Other.csproj":           "<Project/>",
		"js/package.json":                  `{"name":"one","version":"1.0.0"}`,
		".npmrc":                           "registry=https://example.com/\n",
		"java/pom.xml":                     "<project><groupId>org.example</groupId><artifactId>one</artifactId><version>1</version></project>",
		"settings.xml":                     "<settings><mirrors><mirror><id>mirror</id><url>https://example.com/maven</url></mirror></mirrors></settings>",
		"gradle/settings.gradle":           "include ':app'\n",
		"gradle/app/build.gradle":          "plugins { id 'java' }\n",
		"gradle/gradle/libs.versions.toml": "[versions]\nx='1'\n",
		"README.md":                        strings.Repeat("words ", 1024),
		"src/main.go":                      "package main\nfunc main() {}\n",
	})
	opts := dircuemap.Options{Source: "directory", NamespacePatterns: []string{"maven:org.example.*"}}
	full := buildInventory(t, root, opts)
	counters := &scanner.RunCounters{}
	ctx := maphooks.With(t.Context(), &maphooks.Hooks{Counters: counters})
	r, err := dircuemap.Scope(ctx, root, opts, dircuemap.ScopeRequest{Subtree: "."})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.After.Units) < 5 || !reflect.DeepEqual(r.After.Units, full.ResolutionUnits.Units) {
		t.Fatalf("scope drifted from resolution inventory: %+v vs %+v", r.After.Units, full.ResolutionUnits.Units)
	}
	if counters.FilesContentRead.Load() != 0 || counters.WorkerSourceReads.Load() != 0 {
		t.Fatal("scope read files for content classification")
	}
	for subtree, want := range map[string][]string{
		"src":        {"Directory.Build.props", "Directory.Packages.props", "NuGet.Config", "global.json"},
		"js":         {".npmrc"},
		"gradle/app": {"gradle/settings.gradle", "gradle/gradle/libs.versions.toml"},
	} {
		r, err := dircuemap.Scope(t.Context(), root, opts, dircuemap.ScopeRequest{Subtree: subtree})
		if err != nil || len(r.After.Units) != 1 {
			t.Fatalf("%s: %v %+v", subtree, err, r)
		}
		for _, name := range want {
			if !slices.ContainsFunc(r.After.Units[0].Inputs, func(in mapdoc.ResolutionInput) bool { return in.Path == name }) {
				t.Errorf("missing %s for %s: %+v", name, subtree, r.After.Units[0])
			}
		}
	}
	for _, q := range []dircuemap.ScopeRequest{{Subtree: "src/App.csproj"}, {Subtree: "missing"}, {Solution: "missing.slnx"}} {
		r, err := dircuemap.Scope(t.Context(), root, opts, q)
		if err != nil || r.Status != "partial" || len(r.After.Units) != 0 || !slices.Contains(r.After.ReasonCodes, "no_matching_units") {
			t.Errorf("unexpected coverage for %+v: %v %+v", q, err, r)
		}
	}
}

func TestScopeGitContextOwnershipAndBinding(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"pom.xml":              "<project><artifactId>root</artifactId><modules><module>app</module></modules></project>",
		"app/pom.xml":          "<project><artifactId>app</artifactId></project>",
		"other/pom.xml":        "<project><artifactId>other</artifactId></project>",
		"client/Client.csproj": "<Project/>",
		"server/Server.csproj": "<Project/>",
		"App.slnx":             `<Solution><Project Path="client/Client.csproj"/></Solution>`,
	})
	git := scopeGitFixture(t, root)
	q := dircuemap.ScopeRequest{Base: "HEAD~1", Head: "HEAD"}
	check := func(paths, before, after []string) {
		t.Helper()
		r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q)
		if err != nil {
			t.Fatal(err)
		}
		ids := func(inv dircuemap.ScopedInventory) []string {
			if inv.Source.Mode != "git" || len(inv.Source.Commit) != 40 || len(inv.Source.Tree) != 40 {
				t.Errorf("missing committed binding %+v", inv.Source)
			}
			var ids []string
			for _, u := range inv.Units {
				ids = append(ids, u.ID)
			}
			return ids
		}
		if !slices.Equal(paths, r.ChangedPaths) || !slices.Equal(before, ids(*r.Before)) || !slices.Equal(after, ids(r.After)) {
			t.Fatalf("unexpected range: %v, %v -> %v", r.ChangedPaths, ids(*r.Before), ids(r.After))
		}
	}
	writeInventoryFiles(t, root, map[string]string{"app/.mvn/settings.xml": "<settings/>"})
	git("add", ".")
	git("commit", "-qm", "add scoped settings")
	check([]string{"app/.mvn/settings.xml"}, []string{"maven:pom.xml"}, []string{"maven:pom.xml"})
	writeInventoryFiles(t, root, map[string]string{"pom.xml": "<project><artifactId>root</artifactId></project>"})
	git("commit", "-qam", "split reactor")
	check([]string{"pom.xml"}, []string{"maven:pom.xml"}, []string{"maven:app/pom.xml", "maven:pom.xml"})
	writeInventoryFiles(t, root, map[string]string{"App.slnx": `<Solution><Project Path="server/Server.csproj"/></Solution>`})
	git("commit", "-qam", "change solution")
	managed := []string{"nuget:client/Client.csproj", "nuget:server/Server.csproj"}
	check([]string{"App.slnx"}, managed, managed)
	q.Base = "HEAD"
	check([]string{}, nil, nil)
	for _, limit := range []int{1, 7} {
		if _, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{MaxFiles: limit}, q); err == nil {
			t.Errorf("range accepted incomplete path inventory at %d", limit)
		}
	}
	if _, err := dircuemap.Scope(t.Context(), filepath.Join(root, "app"), dircuemap.Options{}, q); err == nil {
		t.Fatal("scope discovered a parent repository")
	}
	outside := t.TempDir()
	writeInventoryFiles(t, outside, map[string]string{".git": "gitdir: " + filepath.Join(root, ".git") + "\n"})
	if _, err := dircuemap.Scope(t.Context(), outside, dircuemap.Options{}, q); err == nil {
		t.Fatal("scope followed an external gitdir")
	}
	bare := t.TempDir()
	git("clone", "--bare", "--no-local", "-q", root, bare)
	if r, err := dircuemap.Scope(t.Context(), bare, dircuemap.Options{}, dircuemap.ScopeRequest{Subtree: "."}); err != nil || r.Status != "partial" || !slices.Contains(r.After.ReasonCodes, "git_bare_directory") {
		t.Fatalf("bare directory fallback: %v %+v", err, r)
	}
	if r, err := dircuemap.Scope(t.Context(), bare, dircuemap.Options{}, q); err != nil || len(r.ChangedPaths) != 0 || r.Before == nil || len(r.Before.Source.Commit) != 40 {
		t.Fatalf("bare range %v %+v", err, r)
	}
}

func TestScopeGitAncestorChangesAndReadErrors(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"src/App.csproj":                   "<Project/>",
		"api/Api.csproj":                   "<Project/>",
		"api/global.json":                  `{"sdk":{"version":"8.0.100"}}`,
		"global.json":                      `{"sdk":{"version":"8.0.100"}}`,
		"web/package.json":                 `{"name":"app","version":"1.0.0"}`,
		".npmrc":                           "registry=https://example.com/\n",
		"gradle/settings.gradle":           "include ':app'\n",
		"gradle/app/build.gradle":          "plugins { id 'java' }\n",
		"gradle/gradle/libs.versions.toml": "[versions]\nx='1'\n",
	})
	git := scopeGitFixture(t, root)
	writeInventoryFiles(t, root, map[string]string{
		"global.json":                      `{"sdk":{"version":"9.0.100"}}`,
		".npmrc":                           "registry=https://mirror.example.com/\n",
		"gradle/gradle/libs.versions.toml": "[versions]\nx='2'\n",
	})
	git("commit", "-qam", "update shared inputs")
	q := dircuemap.ScopeRequest{Base: "HEAD^", Head: "HEAD"}
	r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, inv := range []dircuemap.ScopedInventory{*r.Before, r.After} {
		var ids []string
		for _, u := range inv.Units {
			ids = append(ids, u.ID)
		}
		if !slices.Equal(ids, []string{"gradle:gradle/settings.gradle", "npm:web/package.json", "nuget:src/App.csproj"}) {
			t.Fatalf("unexpected ancestor fanout: %v", ids)
		}
	}
	if !slices.Equal(r.ChangedPaths, []string{".npmrc", "global.json", "gradle/gradle/libs.versions.toml"}) {
		t.Fatal(r.ChangedPaths)
	}
	oid := git("rev-parse", "HEAD:global.json")
	if len(oid) != 40 {
		t.Fatal(oid)
	}
	if err := os.Remove(filepath.Join(root, ".git", "objects", oid[:2], oid[2:])); err != nil {
		t.Fatal(err)
	}
	if _, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q); err == nil {
		t.Fatal("missing object accepted")
	}
	partial, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{ErrorPolicy: "continue"}, q)
	if err != nil || !slices.Equal(r.ChangedPaths, partial.ChangedPaths) || partial.Status != "partial" || !slices.Contains(partial.After.ReasonCodes, "missing_git_object") {
		t.Fatalf("lost path or coverage: %v %+v", err, partial)
	}
}

func TestScopeGitGradleBuildSrcChanges(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"android/settings.gradle":  "include ':app'\n",
		"android/app/build.gradle": "plugins { id 'java' }\n",
		"other/settings.gradle":    "include ':lib'\n",
		"other/lib/build.gradle":   "plugins { id 'java' }\n",
	})
	git := scopeGitFixture(t, root)
	const plugin = "android/buildSrc/src/main/kotlin/Plugin.kt"
	rangeScope := func() dircuemap.ScopeReport {
		t.Helper()
		git("add", "-A")
		git("commit", "-qm", "edit convention code")
		r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, dircuemap.ScopeRequest{Base: "HEAD^", Head: "HEAD"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	check := func(before, after bool) {
		t.Helper()
		r := rangeScope()
		if !slices.Equal(r.ChangedPaths, []string{plugin}) || r.Status != "partial" {
			t.Fatalf("missing buildSrc change: %v %s", r.ChangedPaths, r.Status)
		}
		for side, want := range map[*dircuemap.ScopedInventory]bool{r.Before: before, &r.After: after} {
			if len(side.Units) != 1 || side.Units[0].ID != "gradle:android/settings.gradle" || slices.Contains(side.Units[0].ReasonCodes, "gradle_buildsrc_uninspected") != want {
				t.Fatalf("wrong buildSrc association: %+v", side.Units)
			}
		}
	}
	writeInventoryFiles(t, root, map[string]string{plugin: "class Plugin\n"})
	check(false, true)
	writeInventoryFiles(t, root, map[string]string{plugin: "class UpdatedPlugin\n"})
	check(true, true)
	writeInventoryFiles(t, root, map[string]string{"android/buildSrc-other/Plugin.kt": "class Unrelated\n"})
	if r := rangeScope(); len(r.Before.Units) != 0 || len(r.After.Units) != 0 {
		t.Fatal("buildSrc prefix sibling selected")
	}
	if err := os.Remove(filepath.Join(root, plugin)); err != nil {
		t.Fatal(err)
	}
	check(true, false)
}

func TestScopeGitIndirectBOMAmbiguity(t *testing.T) {
	root := t.TempDir()
	const bom = "<project><groupId>org.example</groupId><artifactId>shared</artifactId><version>1</version><packaging>pom</packaging></project>"
	writeInventoryFiles(t, root, map[string]string{
		"shared/pom.xml":  bom,
		"service/pom.xml": "<project><groupId>org.example</groupId><artifactId>service</artifactId><version>1</version><dependencyManagement><dependencies><dependency><groupId>org.example</groupId><artifactId>shared</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency></dependencies></dependencyManagement></project>",
		"sibling/pom.xml": "<project><groupId>org.example</groupId><artifactId>unrelated</artifactId><version>1</version></project>",
	})
	git := scopeGitFixture(t, root)
	writeInventoryFiles(t, root, map[string]string{"duplicate/pom.xml": bom})
	git("add", "duplicate/pom.xml")
	git("commit", "-qm", "add second matching BOM")
	for _, q := range []dircuemap.ScopeRequest{{Base: "HEAD^", Head: "HEAD"}, {Base: "HEAD", Head: "HEAD^"}} {
		r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, side := range []*dircuemap.ScopedInventory{r.Before, &r.After} {
			var ids []string
			for _, u := range side.Units {
				ids = append(ids, u.ID)
			}
			want := []string{"maven:service/pom.xml"}
			if side.Source.Revision == "HEAD" {
				want = []string{"maven:duplicate/pom.xml", "maven:service/pom.xml"}
			}
			if !slices.Equal(ids, want) {
				t.Fatalf("revision %s: got %v, want %v", side.Source.Revision, ids, want)
			}
		}
	}
}

func TestScopeSubtreeSolutions(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{
		"dotnet/App.sln":            "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{GUID}\") = \"Svc\", \"Svc/Svc.csproj\", \"{A}\"\nProject(\"{GUID}\") = \"Native\", \"Native.vcxproj\", \"{B}\"\n",
		"dotnet/Svc/Svc.csproj":     "<Project/>",
		"dotnet/Native.vcxproj":     "<Project/>",
		"dotnet/other/Library.slnx": `<Solution><Project Path="../../lib/Lib.csproj"/></Solution>`,
		"dotnet/Service.slnf":       `{"solution":{"path":"App.sln","projects":["Svc/Svc.csproj"]}}`,
		"lib/Lib.csproj":            "<Project/>",
		"dotnet-other/Other.slnx":   `<Solution><Project Path="../dotnet/Svc/Svc.csproj"/></Solution>`,
	})
	scope := func(q dircuemap.ScopeRequest) dircuemap.ScopedInventory {
		t.Helper()
		r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{Source: "directory"}, q)
		if err != nil {
			t.Fatal(err)
		}
		return r.After
	}
	sub := scope(dircuemap.ScopeRequest{Subtree: "dotnet"})
	if len(sub.Groups) != 3 || sub.Groups[0].Path != "dotnet/App.sln" || sub.Groups[1].Base != "dotnet/App.sln" || sub.Groups[2].Path != "dotnet/other/Library.slnx" ||
		!slices.Contains(sub.Groups[0].Reasons, "mixed_project_unmodeled") || !slices.Contains(sub.ReasonCodes, "solution_incomplete") {
		t.Fatalf("lost in-scope solution evidence: %+v, %v", sub.Groups, sub.ReasonCodes)
	}
	if len(sub.Units) != 1 || sub.Units[0].ID != "nuget:dotnet/Svc/Svc.csproj" {
		t.Fatalf("solution metadata expanded the subtree: %+v", sub.Units)
	}
	explicit := scope(dircuemap.ScopeRequest{Solution: "dotnet/other/Library.slnx"})
	if len(explicit.Units) != 1 || explicit.Units[0].ID != "nuget:lib/Lib.csproj" || !reflect.DeepEqual(explicit.Groups, sub.Groups[2:]) {
		t.Fatalf("explicit solution lost remote member: %+v", explicit)
	}
	if all := scope(dircuemap.ScopeRequest{Subtree: "."}); len(all.Groups) != 4 || len(all.Units) != 2 {
		t.Fatalf("root subtree omitted evidence: %+v", all)
	}
}

func TestScopeGitGradleCompositeChanges(t *testing.T) {
	root := t.TempDir()
	const plugin = "gradle/build-logic/src/main/kotlin/Conv.kt"
	writeInventoryFiles(t, root, map[string]string{
		"gradle/settings.gradle.kts":                        `pluginManagement { includeBuild("build-logic") }`,
		"gradle/build-logic/settings.gradle.kts":            `includeBuild("../../shared")`,
		"gradle/build-logic/build.gradle.kts":               "",
		"gradle/build-logic/gradle/libs.versions.toml":      "[versions]\n",
		"gradle/build-logic/standalone/settings.gradle.kts": "",
		"tools/settings.gradle.kts":                         "",
		"tools/buildSrc/settings.gradle.kts":                `includeBuild("../../shared")`,
		"shared/build.gradle.kts":                           "",
		"other/settings.gradle":                             "includeBuild '../shared'\n",
		plugin:                                              "class Conv\n",
	})
	git := scopeGitFixture(t, root)
	edit := func(name, content string, want ...string) {
		t.Helper()
		writeInventoryFiles(t, root, map[string]string{name: content})
		git("add", ".")
		git("commit", "-qm", "edit source")
		r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, dircuemap.ScopeRequest{Base: "HEAD^", Head: "HEAD"})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.ChangedPaths, []string{name}) || len(want) != 0 && r.Status != "partial" {
			t.Fatalf("%s: got paths=%v, status=%s", name, r.ChangedPaths, r.Status)
		}
		for _, side := range []*dircuemap.ScopedInventory{r.Before, &r.After} {
			var ids []string
			for _, u := range side.Units {
				ids = append(ids, u.ID)
			}
			if !slices.Equal(ids, want) {
				t.Errorf("%s at %s selected %v, want %v", name, side.Source.Revision, ids, want)
			}
		}
	}
	const logic, app = "gradle:gradle/build-logic/settings.gradle.kts", "gradle:gradle/settings.gradle.kts"
	edit(plugin, "class UpdatedConv\n", logic, app)
	edit("shared/src/main/groovy/Convention.groovy", "class Convention {}\n", logic, app, "gradle:other/settings.gradle", "gradle:shared/build.gradle.kts", "gradle:tools/settings.gradle.kts")
	edit("gradle/build-logic-other/src/main/kotlin/Other.kt", "class Other\n")
	edit("gradle/build-logic/standalone/src/main/kotlin/Other.kt", "class Other\n")
	edit("gradle/src/main/kotlin/App.kt", "class App\n")
}

func TestScopeGradleCompositeLayouts(t *testing.T) {
	for _, tc := range []struct {
		name, settings, target, script, source string
	}{
		{"parent", "app/settings.gradle.kts", "..", "settings.gradle.kts", "src/Plugin.kt"},
		{"build script only", "settings.gradle.kts", "logic", "logic/build.gradle.kts", "logic/src/Plugin.kt"},
		{"unobserved", "settings.gradle.kts", "logic", "", "logic/src/Plugin.kt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{tc.settings: "includeBuild(\"" + tc.target + "\")"}
			if tc.script != "" {
				files[tc.script] = ""
			}
			writeInventoryFiles(t, root, files)
			git := scopeGitFixture(t, root)
			writeInventoryFiles(t, root, map[string]string{tc.source: "class Plugin\n"})
			git("add", ".")
			git("commit", "-qm", "add source")
			r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, dircuemap.ScopeRequest{Base: "HEAD^", Head: "HEAD"})
			if err != nil || r.Status != "partial" {
				t.Fatalf("coverage: %s, %v", r.Status, err)
			}
			for _, side := range []*dircuemap.ScopedInventory{r.Before, &r.After} {
				if tc.script == "" {
					if !slices.Contains(side.ReasonCodes, "gradle_composite_uninspected") {
						t.Errorf("missing composite not qualified: %v", side.ReasonCodes)
					}
				} else if len(side.Units) != 2 || slices.Contains(side.ReasonCodes, "unassigned_manifests") {
					t.Errorf("expected included build and consumer, got %+v", side)
				}
			}
		})
	}
}
