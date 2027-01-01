package cli

import (
	"strings"
	"testing"
)

// A project file value can hold a credential wherever the build accepts text.
func TestProjectValuesAreWithheld(t *testing.T) {
	project := func(properties, rest string) string {
		return `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework>` + properties + `</PropertyGroup><ItemGroup><PackageReference Include="Kept.Package" Version="1.2.3" /></ItemGroup>` + rest + `</Project>`
	}
	url := "https://user:CANARY@example.invalid/a"
	root := stagedFixture(t, map[string]string{
		"url/A.csproj":                project("<NuGetLockFilePath>"+url+"/a.lock.json</NuGetLockFilePath>", ""),
		"query/A.csproj":              project("<NuGetLockFilePath>$(Root)/a.lock.json?token=CANARY</NuGetLockFilePath>", ""),
		"away/A.csproj":               project("<NuGetLockFilePath>../../CANARY/a.lock.json</NuGetLockFilePath>", ""),
		"token/A.csproj":              project("<NuGetLockFilePath>https://example.invalid/a.lock.json?token=CANARY</NuGetLockFilePath>", ""),
		"escaped/A.csproj":            project("<NuGetLockFilePath>https:%2F%2Fexample.invalid/a.lock.json%3Ftoken%3DCANARY</NuGetLockFilePath>", ""),
		"assign/A.csproj":             project("<NuGetLockFilePath>locks/secret=CANARY.lock</NuGetLockFilePath>", ""),
		"props/A.csproj":              project("", ""),
		"props/Directory.Build.props": `<Project><PropertyGroup><NuGetLockFilePath>https://example.invalid/a.lock.json?sig=CANARY</NuGetLockFilePath></PropertyGroup></Project>`,
		"import/A.csproj":             project("", `<Import Project="`+url+`.props" /><Import Project="$(Root)/u:CANARY@example.invalid/a.props" /><Import Project="a.props" Sdk="`+url+`" />`),
		"item/A.csproj":               project("", `<ItemGroup Condition="'$(Feed)' == '`+url+`'"><PackageReference Include="$(Root)`+url+`" /><PackageReference Include="Other" Version="`+url+`" /><PackageReference Include="Token" Version="ghp_CANARY" /></ItemGroup>`),
		"sdk/A.csproj":                `<Project Sdk="` + url + `/1.0"><Sdk Name="Extra" Version="1.0.0-ghp_CANARY" /></Project>`,
		"target/A.csproj":             project("", `<Target Name="`+url+`"><Exec Command="x"><Output TaskParameter="O" PropertyName="$(`+url+`)" ItemName="$(`+url+`)" /></Exec></Target>`),
		"g/global.json":               `{"msbuild-sdks":{"Microsoft.NET.Sdk":"` + url + `"}}`,
		"g/A.csproj":                  project("", ""),
		"image/Dockerfile":            "FROM user:CANARY@registry.example.invalid/app:1\n",
		"maven/pom.xml": `<project><parent><groupId>g</groupId><artifactId>p</artifactId><version>` + url + `</version><relativePath>` + url + `</relativePath></parent><artifactId>a</artifactId><profiles><profile><id>` + url + `</id><modules><module>user:CANARY@host/b</module></modules></profile></profiles><properties><v>` + url + `</v></properties>` +
			`<dependencies><dependency><groupId>g</groupId><artifactId>x</artifactId><version>${v}</version><scope>` + url + `</scope><type>` + url + `</type><classifier>` + url + `</classifier></dependency><dependency><groupId>g</groupId><artifactId>y</artifactId><version>user:CANARY@host</version></dependency></dependencies><modules><module>` + url + `</module></modules></project>`,
		"gradle/settings.gradle": "rootProject.name = '" + url + "'\ninclude '" + url + "'\n",
		"gradle/build.gradle":    "dependencies { implementation 'g:a:1.0@aar' }\napply from: '" + url + "'\n",
		"s/All.sln":              "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}\") = \"A\", \"" + url + ".csproj\", \"{1}\"\nEndProject\n",
		"s/All.slnf":             `{"solution":{"path":"All.sln","projects":["` + url + `.csproj"]}}`,
	})
	git := historyGit(t, root)
	git("add", ".")
	git("commit", "-qm", "fixture")
	for _, source := range []string{"directory", "git"} {
		for _, command := range [][]string{
			{"analyze", "projects"}, {"analyze", "lockfiles"}, {"analyze", "declarations"}, {"analyze", "assessment"},
			{"analyze", "all", "--projects", "--lockfiles", "--declarations", "--graph"}, {"map", "--resolution-units"},
			{"snapshot", "--resolution-units"}, {"snapshot", "--resolution-units", "--lockfiles", "--projects", "--assessment"},
		} {
			for _, format := range []string{"--json=true", "--json=false"} {
				if command[0] == "snapshot" && format == "--json=false" {
					continue // A snapshot is always JSON.
				}
				args := append(append([]string{}, command...), "--source", source, format, root)
				out, stderr, err := invoke(args...)
				if err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				if i := strings.Index(out+stderr, "CANARY"); i >= 0 {
					t.Errorf("%v repeats a withheld value: %.120q", args, (out + stderr)[max(0, i-80):])
				}
				if command[1] == "projects" && format == "--json=true" {
					for _, want := range []string{"Kept.Package@1.2.3", `"value-withheld"`, `"version-withheld"`, "[value-withheld]"} {
						if !strings.Contains(out, want) {
							t.Errorf("%v does not report %s", args, want)
						}
					}
				}
			}
		}
	}
}
