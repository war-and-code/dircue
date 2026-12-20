package resolution

import (
	"fmt"
	"strings"
	"testing"
)

func findReviewUnit(t *testing.T, files map[string]string, id string) Unit {
	t.Helper()
	units, _ := Adapters(adapterFiles(files), nil)
	for _, u := range units {
		if u.ID == id {
			return u
		}
	}
	t.Fatalf("missing %s: %+v", id, units)
	return Unit{}
}
func reviewRelation(u Unit, kind string) bool {
	for _, r := range u.Relationships {
		if r.Kind == kind {
			return true
		}
	}
	return false
}
func TestRubyDoesNotInferCallsFromStrings(t *testing.T) {
	for _, body := range []string{
		"# gemspec\n", "message = <<~TEXT\ngemspec\neval_gemfile 'sub/Gemfile'\nTEXT\n", "message = \"\ngemspec\n\"\n", "=begin\ngemspec\n=end\n", "source \"invalid'\ngemspec\n", "data = %q{\ngemspec\n}\n",
	} {
		files := map[string]string{"Gemfile": body, "a.gemspec": "Gem::Specification.new {}\n", "sub/Gemfile": "gem 'x'\n"}
		u := findReviewUnit(t, files, "ruby:Gemfile")
		if reviewRelation(u, "gemspec") || reviewRelation(u, "eval-gemfile") {
			t.Fatalf("invented call for %q: %+v", body, u)
		}
	}
}
func TestRubySupportedAndUninventoriedIncludes(t *testing.T) {
	files := map[string]string{"Gemfile": "source 'https://example.test'\neval_gemfile 'sub/Gemfile'\ngemspec\n", "a.gemspec": "Gem::Specification.new {}", "sub/Gemfile": "gem 'x'\n"}
	u := findReviewUnit(t, files, "ruby:Gemfile")
	if !reviewRelation(u, "gemspec") || !reviewRelation(u, "eval-gemfile") {
		t.Fatalf("supported calls lost: %+v", u)
	}
	u = findReviewUnit(t, map[string]string{"Gemfile": "eval_gemfile 'extra.rb'\n"}, "ruby:Gemfile")
	if len(u.ExternalReferences) != 1 || u.ExternalReferences[0].Reason != "unsupported_ruby_include_path" {
		t.Fatalf("unseen include not qualified: %+v", u)
	}
}
func TestPubAmbiguousWorkspaceMembership(t *testing.T) {
	for _, tc := range []struct{ name, root, a, b string }{
		{"missing resolution", "name: root\nworkspace: [a]\n", "name: a\n", ""},
		{"duplicate path", "name: root\nworkspace: [a, a]\n", "name: a\nresolution: workspace\n", ""},
		{"duplicate identity", "name: root\nworkspace: [a, b]\n", "name: same\nresolution: workspace\n", "name: same\nresolution: workspace\n"},
		{"missing identity", "name: root\nworkspace: [a]\n", "resolution: workspace\n", ""},
		{"invalid identity", "name: root\nworkspace: [a]\n", "name: bad-name\nresolution: workspace\n", ""},
		{"glob", "name: root\nworkspace: ['packages/*']\n", "", ""},
		{"self", "name: root\nworkspace: ['.']\n", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"pubspec.yaml": tc.root}
			if tc.a != "" {
				files["a/pubspec.yaml"] = tc.a
			}
			if tc.b != "" {
				files["b/pubspec.yaml"] = tc.b
			}
			u := findReviewUnit(t, files, "pub:pubspec.yaml")
			if u.Coverage.LocalMembership != "partial" || len(u.Members) != 1 {
				t.Fatalf("unqualified membership: %+v", u)
			}
		})
	}
}
func TestPubMissingAndUnreadableMember(t *testing.T) {
	for _, status := range []string{"missing", "unreadable"} {
		t.Run(status, func(t *testing.T) {
			files := adapterFiles(map[string]string{"pubspec.yaml": "name: root\nworkspace: [a]\n", "a/pubspec.yaml": "name: a\nresolution: workspace\n"})
			for i := range files {
				if files[i].Path == "a/pubspec.yaml" {
					files[i].Status = status
					files[i].Data = nil
				}
			}
			units, _ := Adapters(files, nil)
			for _, u := range units {
				if u.ID == "pub:pubspec.yaml" {
					if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" {
						t.Fatal(u)
					}
					return
				}
			}
			t.Fatal("missing root")
		})
	}
}
func TestRubyPubRepeatedInputsBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("name: root\nworkspace:\n")
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&b, " - a%d\n", i)
	}
	u := findReviewUnit(t, map[string]string{"pubspec.yaml": b.String()}, "pub:pubspec.yaml")
	if len(u.Inputs) > 129 || u.Coverage.LocalMembership != "partial" {
		t.Fatalf("unbounded or complete: %d %+v", len(u.Inputs), u.Coverage)
	}
}

func TestPubMalformedRootAndMemberDoNotEstablishMembership(t *testing.T) {
	for _, data := range []map[string]string{
		{"pubspec.yaml": "name: root\nworkspace: [a]\nworkspace: [b]\n", "a/pubspec.yaml": "name: a\nresolution: workspace\n"},
		{"pubspec.yaml": "name: root\nworkspace: [a]\n", "a/pubspec.yaml": "name: a\nresolution: workspace\nresolution: workspace\n"},
	} {
		u := findReviewUnit(t, data, "pub:pubspec.yaml")
		if u.Coverage.LocalMembership != "partial" || len(u.Members) != 1 {
			t.Fatalf("malformed YAML established membership: %+v", u)
		}
	}
}
