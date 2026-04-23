package rlm

import (
	"context"
	"testing"

	"github.com/XiaoConstantine/rlm-go/pkg/core"
)

func TestRunEpisodeWithImportedStateAndSubmit(t *testing.T) {
	root := &mockLLMClient{
		completeFunc: func(ctx context.Context, messages []core.Message) (core.LLMResponse, error) {
			return core.LLMResponse{
				Content:          "```go\nshared[\"count\"] = 2\nSUBMIT(map[string]any{\"output_message\": fmt.Sprintf(\"shared=%v\", shared[\"count\"]), \"output_data\": map[string]any{\"count\": shared[\"count\"]}})\n```",
				PromptTokens:     10,
				CompletionTokens: 5,
			}, nil
		},
	}
	r := New(root, &mockREPLClient{}, WithMaxIterations(3))

	result, err := r.RunEpisode(context.Background(), EpisodeRequest{
		Query: "use imported state",
		State: map[string]any{
			"shared": map[string]any{"count": 1},
		},
	}, nil)
	if err != nil {
		t.Fatalf("RunEpisode() error: %v", err)
	}

	if result.OutputMessage != "shared=2" {
		t.Fatalf("OutputMessage = %q, want %q", result.OutputMessage, "shared=2")
	}
	if result.Termination != "submit" {
		t.Fatalf("Termination = %q, want %q", result.Termination, "submit")
	}
	if result.Iterations != 1 {
		t.Fatalf("Iterations = %d, want 1", result.Iterations)
	}
	if got := result.OutputData["count"]; got != 2 {
		t.Fatalf("OutputData[count] = %#v, want 2", got)
	}

	shared, ok := result.State["shared"].(map[string]any)
	if !ok {
		t.Fatalf("State[shared] type = %T, want map[string]any", result.State["shared"])
	}
	if got := shared["count"]; got != 2 {
		t.Fatalf("State[shared][count] = %#v, want 2", got)
	}
}

func TestCompleteDetectsSubmitFromCode(t *testing.T) {
	root := &mockLLMClient{
		completeFunc: func(ctx context.Context, messages []core.Message) (core.LLMResponse, error) {
			return core.LLMResponse{
				Content:          "```go\nSUBMIT(map[string]any{\"output_message\": \"done\", \"output_data\": map[string]any{\"ok\": true}})\n```",
				PromptTokens:     10,
				CompletionTokens: 5,
			}, nil
		},
	}
	r := New(root, &mockREPLClient{}, WithMaxIterations(3))

	result, err := r.Complete(context.Background(), "ctx", "query")
	if err != nil {
		t.Fatalf("Complete() error: %v", err)
	}
	if result.Response != "done" {
		t.Fatalf("Response = %q, want %q", result.Response, "done")
	}
	if result.Iterations != 1 {
		t.Fatalf("Iterations = %d, want 1", result.Iterations)
	}
}
