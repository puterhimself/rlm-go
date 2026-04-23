package repl

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoConstantine/rlm-go/pkg/core"
)

func TestREPLImportExportState(t *testing.T) {
	r := New(newMockClient())

	input := map[string]any{
		"shared":         map[string]any{"count": 3, "label": "alpha"},
		"messages":       []any{"first", "second"},
		"output_message": "done",
	}
	if err := r.ImportState(input); err != nil {
		t.Fatalf("ImportState() error: %v", err)
	}

	got, err := r.ExportState("shared", "messages", "output_message")
	if err != nil {
		t.Fatalf("ExportState() error: %v", err)
	}

	if !reflect.DeepEqual(got, input) {
		t.Fatalf("ExportState() = %#v, want %#v", got, input)
	}

	value, err := r.GetValue("output_message")
	if err != nil {
		t.Fatalf("GetValue() error: %v", err)
	}
	if value != "done" {
		t.Fatalf("GetValue(output_message) = %#v, want %q", value, "done")
	}
}

func TestREPLSubmitStructuredCompletion(t *testing.T) {
	r := New(newMockClient())

	result, err := r.Execute(context.Background(), `SUBMIT(map[string]any{"output_message": "done", "output_data": map[string]any{"count": 2}})`)
	if err != nil {
		t.Fatalf("Execute() error: %v", err)
	}
	if !strings.Contains(result.Stdout, "SUBMIT(") {
		t.Fatalf("stdout = %q, want SUBMIT marker", result.Stdout)
	}

	submission := r.GetSubmission()
	want := &core.Submission{
		OutputMessage: "done",
		OutputData:    map[string]any{"count": 2},
	}
	if !reflect.DeepEqual(submission, want) {
		t.Fatalf("GetSubmission() = %#v, want %#v", submission, want)
	}

	r.ClearSubmission()
	if got := r.GetSubmission(); got != nil {
		t.Fatalf("GetSubmission() after ClearSubmission() = %#v, want nil", got)
	}
}
