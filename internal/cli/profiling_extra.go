package cli

import (
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
)

func startTrace(path string) (func() error, error) {
	if path == "" {
		return func() error { return nil }, nil
	}
	f, e := os.Create(path)
	if e != nil {
		return nil, fmt.Errorf("--trace: %w", e)
	}
	if e = trace.Start(f); e != nil {
		f.Close()
		return nil, fmt.Errorf("--trace: %w", e)
	}
	return func() error { trace.Stop(); return f.Close() }, nil
}
func startContentionProfiles(block, mutex string) func() error {
	if block != "" {
		runtime.SetBlockProfileRate(1)
	}
	old := -1
	if mutex != "" {
		old = runtime.SetMutexProfileFraction(1)
	}
	return func() error {
		var first error
		for _, v := range []struct{ name, path string }{{"block", block}, {"mutex", mutex}} {
			if v.path == "" {
				continue
			}
			f, e := os.Create(v.path)
			if e == nil {
				if p := pprof.Lookup(v.name); p != nil {
					e = p.WriteTo(f, 0)
				}
				if ce := f.Close(); e == nil {
					e = ce
				}
			}
			if e != nil && first == nil {
				first = fmt.Errorf("--%sprofile: %w", v.name, e)
			}
		}
		if block != "" {
			runtime.SetBlockProfileRate(0)
		}
		if old >= 0 {
			runtime.SetMutexProfileFraction(old)
		}
		return first
	}
}
