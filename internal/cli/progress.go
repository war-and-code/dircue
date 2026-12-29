package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/war-and-code/dircue/v2/internal/scanner"
)

type progressEvent struct {
	Event string `json:"event"`
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
}

func startProgress(w io.Writer, format string, c *scanner.RunCounters) func(string) error {
	if format == "" {
		return func(string) error { return nil }
	}
	var err error
	emit := func(event string) {
		if err != nil {
			return
		}
		p := progressEvent{event, c.FilesContentRead.Load(), c.BytesRequested.Load()}
		if format == "json" {
			err = json.NewEncoder(w).Encode(p)
		} else {
			_, err = fmt.Fprintf(w, "progress: %s files=%d bytes=%d\n", p.Event, p.Files, p.Bytes)
		}
	}
	emit("start")
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				emit("update")
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func(event string) error {
		once.Do(func() {
			close(done)
			wg.Wait()
			emit(event)
		})
		return err
	}
}
