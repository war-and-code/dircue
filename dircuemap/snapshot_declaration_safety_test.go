package dircuemap_test

import (
	"bytes"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestSnapshotWithholdsNuGetIDLists(t *testing.T) {
	opts := snapshotOptions()
	opts.Projects = true
	data := saveFixture(t, map[string]string{
		"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="A;B" Version="1.0.0"/><PackageReference Include="Single" Version="1.0.0"/></ItemGroup></Project>`,
	}, opts)
	s, err := dircuemap.ReadSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("A;B")) || !bytes.Contains(data, []byte("nuget-id-list-withheld")) {
		t.Fatal("the ID list survived as one package or its diagnostic was omitted")
	}
	links := s.Map.ResolutionUnits.Units[0].NuGetLinks
	if links == nil || links.Status != "partial" || len(links.Links) != 1 || links.Links[0].PackageID != "Single" {
		t.Fatalf("expected partial links with the unrelated package retained: %+v", links)
	}
}

func TestSnapshotWithholdsCredentialBearingVersions(t *testing.T) {
	opts := snapshotOptions()
	opts.Projects = true
	opts.Map.NamespacePatterns = []string{"maven:org.example", "gradle:org.example"}
	data := saveFixture(t, map[string]string{
		"pom.xml": `<project><groupId>g</groupId><artifactId>app</artifactId><version>password=SECRET_ROOT</version>
        <properties><lib.version>ghp_SECRET_RESOLVED</lib.version></properties><dependencies>
        <dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>password=SECRET_DEP</version></dependency>
        <dependency><groupId>org.example</groupId><artifactId>other</artifactId><version>${lib.version}</version></dependency>
        <dependency><groupId>org.example</groupId><artifactId>sk-normal</artifactId><version>1.2.3</version></dependency>
        </dependencies></project>`,
		"App.csproj":                `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="Bad" Version="token=SECRET_REF"/><PackageReference Include="Good" Version="1.0.0"/></ItemGroup></Project>`,
		"global.json":               `{"sdk":{"version":"password=SECRET_SDK"}}`,
		"packages.lock.json":        `{"version":1,"dependencies":{"net8.0":{"Good":{"type":"Direct","requested":"[1.0.0, )","resolved":"token=SECRET_LOCK"}}}}`,
		"package.json":              `{"name":"app","dependencies":{"dep":"password=SECRET_NPM","plain":"^1.0.0"}}`,
		"requirements.txt":          "hidden==ghp_SECRET_PY\nFlask==3.0.0\n",
		"Cargo.toml":                "[package]\nname='example'\nversion='1.0.0'\n[dependencies]\nfoo='password=SECRET_RUST1'\n",
		"build.gradle":              "dependencies {\n  implementation 'org.example:foo:ghp_SECRET_GRADLE'\n}\n",
		"gradle/libs.versions.toml": "[libraries]\nlib='org.example:foo:token=SECRET_CATALOG'\n",
	}, opts)
	if bytes.Contains(data, []byte("SECRET_")) || !bytes.Contains(data, []byte("version-withheld")) {
		t.Fatal("sensitive declaration retained or qualification missing")
	}
	for _, value := range []string{"org.example:sk-normal:1.2.3", "plain@^1.0.0", "Flask==3.0.0", "Good@1.0.0"} {
		if !bytes.Contains(data, []byte(value)) {
			t.Errorf("unrelated declaration removed: %s", value)
		}
	}
}

func TestSnapshotWithholdsAdditionalProjectVersions(t *testing.T) {
	data := saveFixture(t, map[string]string{
		"php/composer.json":       `{"name":"vendor/app","version":"password=SECRET_PHP"}`,
		"deno/deno.json":          `{"name":"@demo/app","version":"token=SECRET_DENO"}`,
		"julia/Project.toml":      "name = 'Example'\nversion = 'password=SECRET_JULIA'\n",
		"scala/build.sbt":         "name := \"app\"\nversion := \"password=SECRET_SCALA\"\n",
		"dart/pubspec.yaml":       "name: demo\nversion: ghp_SECRET_DART\n",
		"ruby/app.gemspec":        "s.name = 'ruby'\ns.version = 'ghp_SECRET_RUBY'\n",
		"elixir/mix.exs":          `[app: :demo, version: "ghp_SECRET_ELIXIR"]`,
		"python/Pipfile":          "[requires]\npython_version='ghp_SECRET_PIPFILE'\n",
		"python/requirements.txt": "lib==1; password=SECRET_MARKER\nnormal==1; python_version == '3.12'\n",
		"ordinary/composer.json":  `{"name":"vendor/library","version":"3.1.4-beta.2"}`,
	}, snapshotOptions())
	if bytes.Contains(data, []byte("SECRET_")) {
		t.Fatal("version or marker exposed through snapshot evidence")
	}
	for _, want := range []string{"version-withheld", "unsupported-python-marker", "3.1.4-beta.2", "python_version == '3.12'"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
}

// A match or a version is not the only text that a declaration retains.
func TestSnapshotWithholdsCredentialLikeQualifiers(t *testing.T) {
	opts := snapshotOptions()
	opts.Projects = true
	dependency := func(artifact, qualifier string) string {
		return "<dependency><groupId>org.example</groupId><artifactId>" + artifact + "</artifactId><version>1</version>" + qualifier + "</dependency>"
	}
	data := saveFixture(t, map[string]string{
		"pom.xml": "<project><groupId>g</groupId><artifactId>app</artifactId><version>1</version><dependencies>" +
			dependency("a", "<classifier>ghp_SECRET_CLASSIFIER</classifier>") + dependency("b", "<type>token=SECRET_TYPE</type>") + dependency("c", "<scope>npm_SECRET_SCOPE</scope>") +
			dependency("d", "<classifier>sources</classifier><type>test-jar</type><scope>test</scope>") +
			"</dependencies><profiles><profile><id>ghp_SECRET_PROFILE</id><dependencies>" + dependency("e", "") + "</dependencies></profile><profile><id>release</id><dependencies>" + dependency("f", "") + "</dependencies></profile></profiles></project>",
		"settings.xml":     "<settings><profiles><profile><id>ghp_SECRET_SETTINGS</id></profile><profile><id>corporate</id></profile></profiles></settings>",
		"requirements.txt": "lib==1; extra == 'ghp_SECRET_MARKER'\nnormal==1; extra == 'npm'\n",
	}, opts)
	if bytes.Contains(data, []byte("SECRET_")) {
		t.Fatal("credential-like qualifier retained")
	}
	for _, want := range []string{"[value-withheld]", "Maven profile release", "corporate", `"sources"`, `"test-jar"`, "org.example:e:1", "extra == 'npm'", `"lib==1"`} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestSnapshotWithholdsNuGetSDKDetails(t *testing.T) {
	opts := snapshotOptions()
	opts.Lockfiles = true
	opts.Projects = true
	const lock = `{"version":1,"dependencies":{"net8.0":{}}}`
	data := saveFixture(t, map[string]string{
		"override/App.csproj":         `<Project Sdk="Microsoft.NET.Sdk"/>`,
		"override/global.json":        `{"msbuild-sdks":{"Microsoft.NET.Sdk":"password=SECRET_GLOBAL"}}`,
		"override/packages.lock.json": lock,
		"version/App.csproj":          `<Project Sdk="Microsoft.NET.Sdk/ghp_SECRET_SDK"/>`,
		"version/packages.lock.json":  lock,
		"ordinary/App.csproj":         `<Project Sdk="Demo.Sdk/1.2.3"/>`,
		"ordinary/packages.lock.json": lock,
	}, opts)
	if bytes.Contains(data, []byte("SECRET_")) {
		t.Fatal("SDK diagnostics exposed a version")
	}
	for _, want := range []string{"nuget-msbuild-input-unmodeled", "global.json selects project SDK Microsoft.NET.Sdk", "Demo.Sdk/1.2.3"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestSnapshotMavenArchiveCredentials(t *testing.T) {
	data := saveFixture(t, map[string]string{
		"app/pom.xml":      "<project><groupId>g</groupId><artifactId>app</artifactId><packaging>war</packaging><version>ghp_CANARY_APP</version></project>",
		"child/pom.xml":    "<project><parent><groupId>g</groupId><artifactId>base</artifactId><version>ghp_CANARY_BASE</version></parent><artifactId>child</artifactId><packaging>ear</packaging></project>",
		"custom/pom.xml":   `<project><groupId>g</groupId><artifactId>custom</artifactId><version>1</version><properties><revision>ghp_CANARY_REV</revision></properties><packaging>war</packaging><build><finalName>app-${revision}</finalName></build></project>`,
		"ordinary/pom.xml": "<project><groupId>g</groupId><artifactId>sk-normal</artifactId><packaging>war</packaging><version>1.0</version></project>",
	}, snapshotOptions())
	if bytes.Contains(data, []byte("CANARY_")) {
		t.Fatal("credential-like string retained in snapshot")
	}
	s, err := dircuemap.ReadSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	withheld := 0
	for _, n := range s.Map.Nodes {
		if n.Properties["provider"] == "maven" && n.Properties["kind"] == "archive" {
			switch n.Name {
			case "sk-normal-1.0.war":
			case "[value-withheld].war", "[value-withheld].ear":
				if n.Coverage.Status != "partial" {
					t.Fatal("withheld archive appears complete")
				}
				withheld++
			default:
				t.Fatal("unexpected archive name")
			}
		}
	}
	if withheld != 3 || !bytes.Contains(data, []byte("sk-normal-1.0.war")) {
		t.Fatal("missing archive or unrelated version")
	}
}

func TestSnapshotDeploymentURLPrivacy(t *testing.T) {
	data := saveFixture(t, map[string]string{
		"main.tf":       "module \"app\" {\n  source = \"git::https://ghp_CANARY_DOT.dot/part@github.com/org/repo.git?ref=main\"\n}\n",
		"jwt.tf":        "module \"lib\" {\n  source = \"https://eyJhbGci.eyJzdWI.CANARY_JWT?x=1@github.com/org/repo.git\"\n}\n",
		"compose.yaml":  "services:\n  app:\n    build:\n      context: https://token.dot/CANARY_PART@github.com/org/repo.git#main\n    image: https://reg.example.com/app:1.0?token=CANARY_IMAGE\n",
		"skaffold.yaml": "apiVersion: skaffold/v4beta1\nkind: Config\nbuild:\n  artifacts:\n  - image: https://user:CANARY_USER@reg.example.com/demo:1.0#CANARY_FRAGMENT\n",
	}, snapshotOptions())
	if bytes.Contains(data, []byte("CANARY_")) {
		t.Fatal("snapshot retained a credential marker")
	}
	for _, want := range []string{"[value-withheld]", "https://reg.example.com/app:1.0", "https://reg.example.com/demo:1.0"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("missing sanitized evidence %q", want)
		}
	}
}

func TestSnapshotCargoVersionMetadata(t *testing.T) {
	opts := snapshotOptions()
	opts.Projects = true
	data := saveFixture(t, map[string]string{
		"Cargo.toml":       "[workspace]\nmembers=['app','other']\n[workspace.package]\nversion='1.0.0+AKIA1234567890ABCDEF'\n",
		"app/Cargo.toml":   "[package]\nname='app'\nversion.workspace=true\n",
		"other/Cargo.toml": "[package]\nname='other'\nversion='1.0.0-glpat-CANARY'\n[dependencies]\nlib='=1.0.0-rc.xoxb-CANARY'\n",
		"safe/Cargo.toml":  "[package]\nname='safe'\nversion='1.2.3-sk-lang+build.7'\n",
	}, opts)
	if bytes.Contains(data, []byte("CANARY")) || bytes.Contains(data, []byte("AKIA1234567890ABCDEF")) {
		t.Fatal("sensitive Cargo metadata retained")
	}
	if !bytes.Contains(data, []byte("1.2.3-sk-lang+build.7")) || !bytes.Contains(data, []byte("invalid-cargo-declaration")) {
		t.Fatal("ordinary version or diagnostic missing")
	}
}

func TestSnapshotWithheldImagesCannotLinkDeployables(t *testing.T) {
	for _, tc := range []struct {
		name, producer, consumer string
		wantRuns                 int
	}{
		{"withheld", "https://token.dot/a@reg.test/one", "https://token.dot/b@reg.test/two", 0},
		{"visible", "reg.test/a:v1", "reg.test/a:v1", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := saveFixture(t, map[string]string{
				"go.mod":       "module example.org/demo\n\ngo 1.23\n",
				"compose.yaml": "services:\n  app:\n    build: .\n    image: " + tc.producer + "\n",
				"pod.yaml":     "apiVersion: v1\nkind: Pod\nmetadata:\n  name: app\nspec:\n  containers:\n    - name: demo\n      image: " + tc.consumer + "\n",
			}, snapshotOptions())
			s, err := dircuemap.ReadSnapshot(data)
			if err != nil {
				t.Fatal(err)
			}
			providers := map[string]string{}
			images, runs := 0, 0
			for _, n := range s.Map.Nodes {
				providers[n.ID] = n.Properties["provider"]
				for _, f := range n.Facts {
					if f.Kind == "deployable_reference" && f.Name == "image" {
						images++
						if tc.name == "withheld" && f.State != "withheld_value" {
							t.Errorf("image state %q", f.State)
						}
					}
				}
			}
			for _, e := range s.Map.Edges {
				if e.Type == "runs" && providers[e.From] == "kubernetes" {
					runs++
				}
			}
			if images != 2 || runs != tc.wantRuns {
				t.Fatalf("got %d images and %d Kubernetes runs edges", images, runs)
			}
		})
	}
}
