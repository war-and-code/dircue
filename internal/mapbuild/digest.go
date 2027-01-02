package mapbuild

import (
	"context"
	"os"

	"github.com/war-and-code/dircue/v2/internal/treehash"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// DirectoryDigest computes content identity for both standalone and forest maps.
// An unavailable digest qualifies the binding without discarding scan evidence.
func DirectoryDigest(ctx context.Context, dir string, mode string, opts treehash.Options) (*mapdoc.Digest, *mapdoc.Coverage, error) {
	if mode == "off" {
		return nil, &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"source_digest_disabled"}}, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{treehash.ReasonUnreadableEntry}}, nil
	}
	defer root.Close()
	opts.Scope = treehash.ScopeGit
	if mode == "raw" {
		opts.Scope = treehash.ScopeRaw
	}
	result, err := treehash.Compute(ctx, root, opts)
	if err != nil {
		return nil, nil, err
	}
	if result.Status == treehash.StatusUnavailable {
		return nil, &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: result.Reasons}, nil
	}
	d := &mapdoc.Digest{Algorithm: result.Algorithm, Scope: result.Scope.ScopeFilter(), Normalization: result.Scope.Normalization(), Value: result.TreeID}
	if result.Status == treehash.StatusPartial {
		return d, &mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: result.Reasons}, nil
	}
	return d, &mapdoc.Coverage{Status: mapdoc.CoverageComplete, Reasons: []string{}}, nil
}
