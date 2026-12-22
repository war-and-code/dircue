package formats

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNotebookSignalsSeparateCodeAndOutput(t *testing.T) {
	data := []byte(`{"nbformat":4,"cells":[{"cell_type":"code","source":["secret source"],"outputs":[{"output_type":"display_data","data":{"image/png":"secret image"}},{"output_type":"stream","text":"secret output"}]},{"cell_type":"markdown","source":"text"}]}`)
	got := inspect("x.ipynb", data, true).Notebook
	if got == nil || got.Status != "complete" || got.CodeCells != 1 || got.MarkdownCells != 1 || got.OutputItems != 2 || got.EmbeddedDataItems != 1 {
		t.Fatalf("%+v", got)
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "secret") {
		t.Fatal("content leaked")
	}
	if got := inspect("x.ipynb", data, false).Notebook; got == nil || got.Status != "partial" || got.CodeCells != 0 {
		t.Fatalf("prefix counts: %+v", got)
	}
	if got := inspect("x.ipynb", []byte(`{"nbformat":4,"cells":[],"cells":[]}`), true).Notebook; got.Status != "partial" {
		t.Fatal("duplicate keys accepted")
	}
}
