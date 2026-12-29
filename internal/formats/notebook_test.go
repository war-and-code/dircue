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

func TestNotebookUnsupportedStructuresClearCounts(t *testing.T) {
	for _, cell := range []string{
		`{"cell_type":"unknown"}`,
		`{"cell_type":"markdown","outputs":[]}`,
		`{"cell_type":"code","outputs":[{"output_type":"display_data","data":{}}]}`,
		`{"cell_type":"code","outputs":[{"output_type":"unknown"}]}`,
		`{"cell_type":"code","outputs":[{"output_type":"display_data","data":null}]}`,
		`{"cell_type":"code","outputs":[{"output_type":"display_data","data":{"image/png":42}}]}`,
		`{"cell_type":"code","outputs":[{"output_type":"display_data","data":{"image/png":["ok",3]}}]}`,
		`{"cell_type":"code","outputs":[{"output_type":"display_data","data":{"not-mime":"x"}}]}`,
		`{"cell_type":"code","outputs":[{"output_type":"stream","data":{}}]}`,
	} {
		data := []byte(`{"nbformat":4,"cells":[{"cell_type":"markdown"},` + cell + `]}`)
		got := inspectNotebook(data)
		if *got != (NotebookSignals{Status: "partial"}) {
			t.Fatalf("%s: %+v", cell, got)
		}
	}
}

func TestNotebookMIMEBundleShapes(t *testing.T) {
	data := []byte(`{"nbformat":4,"cells":[{"cell_type":"raw"},{"cell_type":"code","outputs":[{"output_type":"execute_result","data":{"application/json":{"ok":[1]},"image/png":["a","b"]}}]}]}`)
	got := inspectNotebook(data)
	if got.Status != "complete" || got.OtherCells != 1 || got.EmbeddedDataItems != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestNotebookRespectsJSONTokenBudget(t *testing.T) {
	// Empty arrays cost two tokens but only one value each.
	data := []byte(`{"nbformat":4,"cells":[{"cell_type":"markdown"}],"metadata":[` + strings.Repeat("[],", MaxTokens/2) + `0]}`)
	got := inspect("large.ipynb", data, true)
	if *got.Notebook != (NotebookSignals{Status: "partial"}) || len(got.Diagnostics) != 1 || got.Diagnostics[0] != "json_token_limit" {
		t.Fatalf("%+v %+v", got.Notebook, got.Diagnostics)
	}
}
