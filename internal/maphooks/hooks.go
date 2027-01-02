// Package maphooks provides CLI-only instrumentation for map builds.
package maphooks

import (
	"context"

	"github.com/war-and-code/dircue/v2/internal/factcache"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/scanner"
)

type Hooks struct {
	CountLines bool
	FactCache  *factcache.Store
	Counters   *scanner.RunCounters
	GitMetrics *scanner.GitReadMetrics
	AfterScan  func(*profile.Report) error
}
type key struct{}

func With(ctx context.Context, hooks *Hooks) context.Context {
	return context.WithValue(ctx, key{}, hooks)
}

func From(ctx context.Context) *Hooks { h, _ := ctx.Value(key{}).(*Hooks); return h }
