package formats

import (
	"encoding/json"
	"github.com/war-and-code/dircue/v2/internal/declarations"
)

// Count only complete, duplicate-free notebook observations. Never retain cell
// source, output payloads, metadata or execution values.
func inspectNotebook(data []byte, complete bool) *NotebookSignals {
	out := &NotebookSignals{Status: "partial"}
	if !complete {
		return out
	}
	root, err := declarations.ValidateJSON(data)
	if err != nil {
		return out
	}
	version, ok := root["nbformat"].(json.Number)
	if !ok || version.String() != "4" {
		return out
	}
	cells, ok := root["cells"].([]any)
	if !ok {
		return out
	}
	for _, raw := range cells {
		cell, ok := raw.(map[string]any)
		if !ok {
			return &NotebookSignals{Status: "partial"}
		}
		typ, ok := cell["cell_type"].(string)
		if !ok {
			return &NotebookSignals{Status: "partial"}
		}
		switch typ {
		case "code":
			out.CodeCells++
			outputs, exists := cell["outputs"]
			if !exists {
				return &NotebookSignals{Status: "partial"}
			}
			values, ok := outputs.([]any)
			if !ok {
				return &NotebookSignals{Status: "partial"}
			}
			for _, v := range values {
				item, ok := v.(map[string]any)
				if !ok {
					return &NotebookSignals{Status: "partial"}
				}
				out.OutputItems++
				if _, ok := item["data"]; ok {
					out.EmbeddedDataItems++
				}
			}
		case "markdown":
			out.MarkdownCells++
		default:
			out.OtherCells++
		}
	}
	out.Status = "complete"
	return out
}
