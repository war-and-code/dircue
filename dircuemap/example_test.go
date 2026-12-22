package dircuemap_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func ExampleBuild() {
	dir, err := os.MkdirTemp("", "dircue-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	options := dircuemap.DefaultOptions()
	options.Source = "directory"
	doc, err := dircuemap.Build(context.Background(), dir, options)
	if err != nil {
		panic(err)
	}
	fmt.Println(doc.Source.Mode)
	// Output: directory
}

func TestBuildCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := dircuemap.Build(ctx, t.TempDir(), dircuemap.Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}
