package rlm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/XiaoConstantine/rlm-go/pkg/core"
	"github.com/XiaoConstantine/rlm-go/pkg/parsing"
)

// EpisodeRequest describes a single host-managed RLM episode.
type EpisodeRequest struct {
	Query   string
	Context any
	State   map[string]any
	Limits  EpisodeLimits
}

// EpisodeLimits contains per-episode runtime limits.
type EpisodeLimits struct {
	MaxIterations int
	MaxTokens     int
	Timeout       time.Duration
	MaxDepth      int
}

// EpisodeResult is the normalized result returned to the embedding host.
type EpisodeResult struct {
	OutputMessage string          `json:"output_message"`
	OutputData    map[string]any  `json:"output_data,omitempty"`
	State         map[string]any  `json:"state,omitempty"`
	Iterations    int             `json:"iterations"`
	Usage         core.UsageStats `json:"usage"`
	Termination   string          `json:"termination"`
}

// Host allows the episode runner to delegate host-managed operations.
// Host callbacks are intentionally optional in the first integration pass.
type Host interface {
	Call(ctx context.Context, name string, input map[string]any) (map[string]any, error)
	// HostCall makes a synchronous call to the host (e.g. for tools, prompts)
	HostCall(name string, input map[string]any) (map[string]any, error)
}

type stateCarrier interface {
	ExportState(names ...string) (map[string]any, error)
	ImportState(state map[string]any) error
}

type submissionCarrier interface {
	GetSubmission() *core.Submission
	ClearSubmission()
}

// RunEpisode runs a single host-managed episode and returns a normalized result.
func (r *RLM) RunEpisode(ctx context.Context, req EpisodeRequest, host Host) (*EpisodeResult, error) {
	_ = host

	if strings.TrimSpace(req.Query) == "" {
		return nil, fmt.Errorf("episode query is required")
	}

	run := r.withEpisodeLimits(req.Limits)
	if run.config.CompactHistory != nil && run.config.CompactHistory.Enabled {
		return nil, fmt.Errorf("RunEpisode does not yet support compact history mode")
	}

	execEnv, err := run.createExecutionEnvironment()
	if err != nil {
		return nil, fmt.Errorf("failed to create execution environment: %w", err)
	}
	defer execEnv.Close()

	if err := execEnv.LoadContext(req.Context); err != nil {
		return nil, fmt.Errorf("failed to load context: %w", err)
	}
	if err := importExecutionState(execEnv, req.State); err != nil {
		return nil, err
	}
	if err := run.runREPLSetup(execEnv); err != nil {
		return nil, err
	}

	messages := run.buildInitialMessagesFromEnv(execEnv, req.Query)
	contextSize := getContextSize(req.Context)
	maxIterations := run.computeMaxIterations(contextSize)
	state := newIterationState(contextSize, maxIterations)
	if run.limitConfigErr != nil {
		return nil, run.limitConfigErr
	}

	for i := 0; i < maxIterations; i++ {
		iterStart := time.Now()

		if err := run.checkCancellation(ctx, state); err != nil {
			return nil, err
		}
		if err := run.checkTimeout(state, i); err != nil {
			return nil, err
		}

		currentMessages := run.appendIterationPrompt(messages, i, req.Query)
		callCtx, cancelCall, err := run.withRemainingTimeout(ctx, state, i)
		if err != nil {
			return nil, err
		}
		llmResp, err := run.completeWithOptionalStreaming(callCtx, currentMessages)
		cancelCall()
		if err != nil {
			wrappedErr := run.wrapCallError(err, state, i)
			if wrappedErr != err {
				return nil, wrappedErr
			}
			return nil, fmt.Errorf("iteration %d: llm completion failed: %w", i, err)
		}
		response := llmResp.Content

		if run.config.OnProgress != nil {
			run.config.OnProgress(IterationProgress{
				CurrentIteration:  i + 1,
				MaxIterations:     maxIterations,
				ConfidenceSignals: state.confidenceSignals,
				HasFinalAttempt:   false,
				ContextSize:       contextSize,
				RootPromptTokens:  llmResp.PromptTokens,
			})
		}

		state.aggregateTokens(llmResp)
		state.recordLatestPartial(response, i+1)
		run.logCacheStats(llmResp, state)

		codeBlocks := parsing.FindCodeBlocks(response)
		execResult := run.executeCodeBlocks(ctx, execEnv, codeBlocks, req.Context)
		llmCalls := execEnv.GetLLMCalls()
		rlmCalls := convertCallsToLoggerEntries(llmCalls)
		state.aggregateLLMCallTokens(llmCalls)
		if err := run.updateIterationStateAndCheckLimits(state, execResult.execResults, i+1); err != nil {
			return nil, err
		}

		locals := execEnv.GetLocals()
		if detectConfidence(response) {
			state.confidenceSignals++
		}

		if submission := getExecutionSubmission(execEnv); submission != nil {
			if run.config.Logger != nil {
				_ = run.config.Logger.LogIteration(i+1, currentMessages, response, execResult.execResults, rlmCalls, locals, map[string]any{
					"output_message": submission.OutputMessage,
					"output_data":    submission.OutputData,
				}, time.Since(iterStart))
			}
			return run.buildEpisodeResult(execEnv, state.buildResult(submission.OutputMessage, i+1), submission.OutputData, "submit")
		}

		if final := parsing.FindFinalAnswer(execResult.allOutput.String()); final != nil {
			if run.config.Logger != nil {
				_ = run.config.Logger.LogIteration(i+1, currentMessages, response, execResult.execResults, rlmCalls, locals, final.Content, time.Since(iterStart))
			}
			return run.buildEpisodeResult(execEnv, state.buildResult(final.Content, i+1), nil, "final")
		}

		if len(codeBlocks) == 0 {
			if final := parsing.FindFinalAnswer(response); final != nil {
				finalAnswer, resultResponse, _ := run.processFinalAnswer(final, execEnv)
				if run.config.Logger != nil {
					_ = run.config.Logger.LogIteration(i+1, currentMessages, response, execResult.execResults, rlmCalls, locals, finalAnswer, time.Since(iterStart))
				}
				return run.buildEpisodeResult(execEnv, state.buildResult(resultResponse, i+1), nil, "final")
			}
		}

		if run.config.Logger != nil {
			_ = run.config.Logger.LogIteration(i+1, currentMessages, response, execResult.execResults, rlmCalls, locals, nil, time.Since(iterStart))
		}

		if run.shouldTerminateEarly(state.confidenceSignals, len(codeBlocks)) {
			completion, err := run.forceDefaultAnswer(ctx, messages, state, i+1)
			if err != nil {
				return nil, err
			}
			return run.buildEpisodeResult(execEnv, completion, nil, "early_termination")
		}

		messages = run.appendIterationToHistory(messages, response, execResult.execResults)
		if run.config.HistoryCompression != nil && run.config.HistoryCompression.Enabled {
			messages = run.compressHistory(messages, i+1)
		}
	}

	completion, err := run.forceDefaultAnswer(ctx, messages, state, maxIterations)
	if err != nil {
		return nil, err
	}
	return run.buildEpisodeResult(execEnv, completion, nil, "max_iterations")
}

func (r *RLM) withEpisodeLimits(limits EpisodeLimits) *RLM {
	clone := *r
	cfg := r.config
	if limits.MaxIterations > 0 {
		cfg.MaxIterations = limits.MaxIterations
	}
	if limits.MaxTokens > 0 {
		cfg.MaxTokens = limits.MaxTokens
	}
	if limits.Timeout > 0 {
		cfg.MaxTimeout = limits.Timeout
	}
	if limits.MaxDepth > 0 {
		if cfg.Recursion == nil {
			cfg.Recursion = &RecursionConfig{}
		}
		cfg.Recursion.MaxDepth = limits.MaxDepth
	}
	clone.config = cfg
	clone.limitConfigErr = validateLimitConfig(cfg)
	return &clone
}

func (r *RLM) buildEpisodeResult(execEnv ExecutionEnvironment, result *core.CompletionResult, outputData map[string]any, termination string) (*EpisodeResult, error) {
	state, err := exportExecutionState(execEnv)
	if err != nil {
		return nil, err
	}

	return &EpisodeResult{
		OutputMessage: result.Response,
		OutputData:    cloneOutputData(outputData),
		State:         state,
		Iterations:    result.Iterations,
		Usage:         result.Usage,
		Termination:   termination,
	}, nil
}

func importExecutionState(execEnv ExecutionEnvironment, state map[string]any) error {
	if len(state) == 0 {
		return nil
	}
	carrier, ok := execEnv.(stateCarrier)
	if !ok {
		return fmt.Errorf("execution environment does not support state import")
	}
	return carrier.ImportState(state)
}

func exportExecutionState(execEnv ExecutionEnvironment) (map[string]any, error) {
	carrier, ok := execEnv.(stateCarrier)
	if !ok {
		return nil, nil
	}
	return carrier.ExportState()
}

func getExecutionSubmission(execEnv any) *core.Submission {
	carrier, ok := execEnv.(submissionCarrier)
	if !ok {
		return nil
	}
	return carrier.GetSubmission()
}

func cloneOutputData(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	result := make(map[string]any, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}
