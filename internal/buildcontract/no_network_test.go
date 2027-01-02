// Package buildcontract tests the binary dependencies and Go API of dircue.
package buildcontract

import (
	"strings"
	"testing"
)

// TestNoNetworkDeps guards the CLI against pulling in network transports,
// including through either the embedded or upstream go-git packages.
func TestNoNetworkDeps(t *testing.T) {
	deps := runGo(t, moduleRoot(t), "list", "-deps", ".")
	forbidden := []string{
		modulePath + "/internal/third_party/go-git/plumbing/transport",
		"github.com/go-git/go-git/v5/plumbing/transport",
		"net/http", "crypto/tls", "golang.org/x/crypto/ssh", "net/rpc", "net/smtp",
	}
	for dep := range strings.FieldsSeq(deps) {
		for _, pkg := range forbidden {
			if dep == pkg || strings.HasPrefix(dep, pkg+"/") {
				t.Errorf("dircue transitively imports forbidden network package %s", dep)
			}
		}
	}
}
