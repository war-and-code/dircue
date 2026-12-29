package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/internal/providerjoin"
)

// Check output aliases before any profiler can truncate another output or input.
func validateDiagnosticFiles(cmd *cobra.Command, attachments []providerjoin.Attachment, forest bool) error {
	type file struct {
		flag, path string
		info       os.FileInfo
	}
	var outputs []file
	for _, name := range []string{"stats-json", "cpuprofile", "memprofile", "trace", "blockprofile", "mutexprofile"} {
		if !cmd.Flags().Changed(name) {
			continue
		}
		if forest {
			return fmt.Errorf("--%s requires a single map", name)
		}
		path, err := cmd.Flags().GetString(name)
		if err != nil || path == "" {
			return fmt.Errorf("--%s requires a path", name)
		}
		outputs = append(outputs, file{flag: name, path: path})
	}
	// No filesystem calls for a lone stats or profile destination.
	if len(outputs) == 0 || len(outputs)+len(attachments) == 1 {
		return nil
	}
	files := outputs
	for _, a := range attachments {
		files = append(files, file{flag: "attach", path: a.Path})
	}
	for i := range files {
		f := &files[i]
		abs, err := filepath.Abs(f.path)
		if err != nil {
			return fmt.Errorf("--%s: cannot resolve path", f.flag)
		}
		f.info, _ = os.Stat(f.path)
		if f.info == nil {
			// Different parent aliases can point to the same future file.
			if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
				abs = filepath.Join(dir, filepath.Base(abs))
			}
		}
		f.path = abs
		for _, out := range files[:min(i, len(outputs))] {
			if out.path == f.path || f.info != nil && out.info != nil && os.SameFile(f.info, out.info) {
				return fmt.Errorf("--%s and --%s require distinct paths", out.flag, f.flag)
			}
		}
	}
	return nil
}

// The runtime ignores trace writer errors. Keep the first one until Stop
// has drained the trace writer goroutine.
type traceWriter struct {
	out io.Writer
	err error
}

func (w *traceWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.out.Write(p)
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, err
}

func startTrace(path string) (func() error, error) {
	if path == "" {
		return func() error { return nil }, nil
	}
	f, e := os.Create(path)
	if e != nil {
		return nil, fmt.Errorf("--trace: %w", e)
	}
	w := &traceWriter{out: f}
	if e = trace.Start(w); e != nil {
		f.Close()
		return nil, fmt.Errorf("--trace: %w", e)
	}
	return func() error {
		trace.Stop()
		if err := errors.Join(w.err, f.Close()); err != nil {
			return fmt.Errorf("--trace: %w", err)
		}
		return nil
	}, nil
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
