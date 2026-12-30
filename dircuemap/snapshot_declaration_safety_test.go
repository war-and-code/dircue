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
