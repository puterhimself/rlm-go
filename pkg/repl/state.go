package repl

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"

	"github.com/XiaoConstantine/rlm-go/pkg/core"
	"github.com/traefik/yaegi/interp"
)

// SymbolInjector injects host-provided symbols into the REPL namespace.
type SymbolInjector interface {
	InjectSymbols(symbols map[string]reflect.Value) error
}

// GetValue retrieves a variable value from the interpreter.
func (r *REPL) GetValue(name string) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return evalValue(r.interp, name)
}

// SetValue stores a structured value in the interpreter.
func (r *REPL) SetValue(name string, value any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return setValue(r.interp, &r.injectedNames, name, value)
}

// ExportState exports named variables, or common locals when no names are provided.
func (r *REPL) ExportState(names ...string) (map[string]any, error) {
	if len(names) == 0 {
		return cloneMap(r.GetLocals()), nil
	}

	state := make(map[string]any, len(names))
	for _, name := range names {
		value, err := r.GetValue(name)
		if err != nil {
			return nil, err
		}
		state[name] = value
	}
	return state, nil
}

// ImportState loads structured values into the interpreter.
func (r *REPL) ImportState(state map[string]any) error {
	for name, value := range state {
		if err := r.SetValue(name, value); err != nil {
			return err
		}
	}
	return nil
}

// GetSubmission returns the latest structured submission, if any.
func (r *REPL) GetSubmission() *core.Submission {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cloneSubmission(r.submission)
}

// ClearSubmission clears the latest structured submission.
func (r *REPL) ClearSubmission() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submission = nil
}

func (r *REPL) submit(payload map[string]any) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submission = normalizeSubmission(payload)
	writeSubmissionMarker(r.stdout, r.submission)
	return payload
}

// GetValue retrieves a variable value from the recursive interpreter.
func (r *RecursiveREPL) GetValue(name string) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return evalValue(r.interp, name)
}

// SetValue stores a structured value in the recursive interpreter.
func (r *RecursiveREPL) SetValue(name string, value any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return setValue(r.interp, &r.injectedNames, name, value)
}

// ExportState exports named variables, or common locals when no names are provided.
func (r *RecursiveREPL) ExportState(names ...string) (map[string]any, error) {
	if len(names) == 0 {
		return cloneMap(r.GetLocals()), nil
	}

	state := make(map[string]any, len(names))
	for _, name := range names {
		value, err := r.GetValue(name)
		if err != nil {
			return nil, err
		}
		state[name] = value
	}
	return state, nil
}

// ImportState loads structured values into the recursive interpreter.
func (r *RecursiveREPL) ImportState(state map[string]any) error {
	for name, value := range state {
		if err := r.SetValue(name, value); err != nil {
			return err
		}
	}
	return nil
}

// GetSubmission returns the latest structured submission, if any.
func (r *RecursiveREPL) GetSubmission() *core.Submission {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cloneSubmission(r.submission)
}

// ClearSubmission clears the latest structured submission.
func (r *RecursiveREPL) ClearSubmission() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submission = nil
}

func (r *RecursiveREPL) submit(payload map[string]any) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submission = normalizeSubmission(payload)
	writeSubmissionMarker(r.stdout, r.submission)
	return payload
}

// InjectSymbols merges external symbols into the recursive REPL's namespace.
func (r *RecursiveREPL) InjectSymbols(symbols map[string]reflect.Value) error {
	if len(symbols) == 0 {
		return nil
	}

	for name := range symbols {
		if _, collision := r.injectedNames[name]; collision {
			return fmt.Errorf("inject symbols: %q collides with existing RLM builtin", name)
		}
	}

	exports := interp.Exports{
		"rlm/rlm": make(map[string]reflect.Value, len(symbols)),
	}
	for name, val := range symbols {
		exports["rlm/rlm"][name] = val
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.interp.Use(exports); err != nil {
		return fmt.Errorf("inject symbols: failed to merge symbols: %w", err)
	}
	if _, err := r.interp.Eval(`import . "rlm/rlm"`); err != nil {
		return fmt.Errorf("inject symbols: failed to refresh imports: %w", err)
	}
	for name := range symbols {
		r.injectedNames[name] = struct{}{}
	}

	return nil
}

func evalValue(i *interp.Interpreter, name string) (any, error) {
	if !isIdentifier(name) {
		return nil, fmt.Errorf("invalid variable name %q", name)
	}

	v, err := i.Eval(name)
	if err != nil {
		return nil, fmt.Errorf("variable %q not found: %w", name, err)
	}
	if !v.IsValid() {
		return nil, fmt.Errorf("variable %q is invalid", name)
	}
	return v.Interface(), nil
}

func setValue(i *interp.Interpreter, injectedNames *map[string]struct{}, name string, value any) error {
	if !isIdentifier(name) {
		return fmt.Errorf("invalid variable name %q", name)
	}

	if value == nil {
		assignCode := fmt.Sprintf("%s = interface{}(nil)", name)
		if _, err := i.Eval(assignCode); err == nil {
			return nil
		}
		declCode := fmt.Sprintf("var %s interface{} = nil", name)
		if _, err := i.Eval(declCode); err != nil {
			return fmt.Errorf("set value %q: %w", name, err)
		}
		return nil
	}

	symbolName := "__host_state_" + name + "_" + strconv.Itoa(len(*injectedNames)+1)
	exports := interp.Exports{
		"rlm/rlm": {
			symbolName: reflect.ValueOf(value),
		},
	}
	if err := i.Use(exports); err != nil {
		return fmt.Errorf("set value %q: failed to inject symbol: %w", name, err)
	}
	(*injectedNames)[symbolName] = struct{}{}
	if _, err := i.Eval(`import . "rlm/rlm"`); err != nil {
		return fmt.Errorf("set value %q: failed to refresh imports: %w", name, err)
	}

	assignCode := fmt.Sprintf("%s = %s", name, symbolName)
	if _, err := i.Eval(assignCode); err == nil {
		return nil
	}

	declCode := fmt.Sprintf("var %s = %s", name, symbolName)
	if _, err := i.Eval(declCode); err != nil {
		return fmt.Errorf("set value %q: %w", name, err)
	}
	return nil
}

func normalizeSubmission(payload map[string]any) *core.Submission {
	submission := &core.Submission{}
	if payload == nil {
		payload = map[string]any{}
	}
	if raw, ok := payload["output_message"]; ok {
		submission.OutputMessage = fmt.Sprintf("%v", raw)
	}
	if raw, ok := payload["output_data"]; ok {
		if data, ok := raw.(map[string]any); ok {
			submission.OutputData = cloneMap(data)
		}
	}
	if submission.OutputData == nil {
		submission.OutputData = map[string]any{}
	}
	return submission
}

func writeSubmissionMarker(stdout fmt.Stringer, submission *core.Submission) {
	buffer, ok := stdout.(interface{ Write([]byte) (int, error) })
	if !ok || submission == nil {
		return
	}
	encoded, err := json.Marshal(submission)
	if err != nil {
		_, _ = buffer.Write([]byte("\nSUBMIT()\n"))
		return
	}
	_, _ = buffer.Write([]byte("\nSUBMIT(" + string(encoded) + ")\n"))
}

func cloneSubmission(submission *core.Submission) *core.Submission {
	if submission == nil {
		return nil
	}
	clone := *submission
	clone.OutputData = cloneMap(submission.OutputData)
	return &clone
}

func cloneMap(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	result := make(map[string]any, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}

func isIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
				return false
			}
			continue
		}
		if r != '_' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}

var _ SymbolInjector = (*REPL)(nil)
var _ SymbolInjector = (*RecursiveREPL)(nil)
