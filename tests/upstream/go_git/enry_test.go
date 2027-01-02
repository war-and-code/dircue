package upstreamaudit

import (
	upstream "github.com/go-enry/go-enry/v2"
	local "github.com/war-and-code/dircue/v2/internal/third_party/go-enry"
	"os"
	"testing"
)

func TestEnryReleasedCompatibilityProbe(t *testing.T) {
	tests := []struct{ name, path, input, want string }{{"modeline-first", "file.txt", "# -*- ruby -*-\n# -*- python -*-\n", "Ruby"}, {"vimball", "archive.vba", "\" Vimball Archiver\nUseVimball\nfinish\n\" vim:ft=help\n", "Vim script"}, {"shebang-flags", "tool", "#!/bin/sh\nexec jq -nef \"$0\" \"$@\"\ntrue\n", "Shell"}, {"generic-extension", "settings.app", `{"name":"settings","port":8080}`, local.OtherLanguage}}
	mismatch := 0
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := local.GetLanguage(tc.path, []byte(tc.input))
			b := upstream.GetLanguage(tc.path, []byte(tc.input))
			if a != tc.want {
				t.Fatalf("maintained=%q want=%q", a, tc.want)
			}
			if b != tc.want {
				mismatch++
				t.Logf("retained divergence: released=%q maintained=%q", b, a)
			}
		})
	}
	if mismatch > 0 && os.Getenv("DIRCUE_UPSTREAM_RETIREMENT_GATE") == "1" {
		t.Fatalf("%d released Enry divergences", mismatch)
	}
}
