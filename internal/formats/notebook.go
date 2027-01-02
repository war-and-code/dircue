package formats

import (
	"encoding/json"

	"mime"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/jsontext"
)

// Count only complete, duplicate-free notebook observations. Never retain cell
// source, output payloads, metadata or execution values.
func inspectNotebook(data []byte) *NotebookSignals {
	out := &NotebookSignals{Status: "partial"}
	root, err := jsontext.DecodeObject(data, MaxNotebookBytes, MaxTokens, int(MaxNotebookBytes))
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
		if _, exists := cell["outputs"]; typ != "code" && exists {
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
				kind, ok := item["output_type"].(string)
				if !ok {
					return &NotebookSignals{Status: "partial"}
				}
				switch kind {
				case "display_data", "execute_result":
					if !validMIMEBundle(item["data"]) {
						return &NotebookSignals{Status: "partial"}
					}
					out.EmbeddedDataItems++
				case "stream", "error":
					if _, exists := item["data"]; exists {
						return &NotebookSignals{Status: "partial"}
					}
				default:
					return &NotebookSignals{Status: "partial"}
				}
				out.OutputItems++
			}
		case "markdown":
			out.MarkdownCells++
		case "raw":
			out.OtherCells++
		default:
			return &NotebookSignals{Status: "partial"}
		}
	}
	out.Status = "complete"
	return out
}

// JSON MIME payloads may be arbitrary JSON; other payloads must be text or
// lists of text fragments. This inspects shape only, never payload content.
func validMIMEBundle(value any) bool {
	bundle, ok := value.(map[string]any)
	if !ok || len(bundle) == 0 {
		return false
	}
	for key, value := range bundle {
		mediaType, params, err := mime.ParseMediaType(key)
		if err != nil || len(params) != 0 || !strings.Contains(mediaType, "/") {
			return false
		}
		if strings.HasSuffix(mediaType, "/json") || strings.HasSuffix(mediaType, "+json") {
			continue
		}
		switch v := value.(type) {
		case string:
		case []any:
			for _, fragment := range v {
				if _, ok := fragment.(string); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
