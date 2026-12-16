package openresponses

import (
	"strings"

	"github.com/mudler/LocalAI/core/config"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/pkg/functions"
)

// checkToolCalls checks the tool calls against funcs, whether they came from
// the C++ autoparser (fromDeltas) or from Go-side text parsing, unless
// LocalAI sent its own grammar (see functions.ValidatesToolCalls). A call to
// a declared tool is returned even when its arguments do not fit, so the
// client can refuse it; a call to an undeclared tool is dropped. Calls of
// tools exec runs (MCP and add-on tools) are left to the executor.
//
// droppedAll reports that calls were dropped and no real call is left; the
// response must then answer with answer: content when set, else the model's
// output, else a sentence saying the tool is not available.
func checkToolCalls(calls []functions.FuncCallResults, fromDeltas bool, content, output string, cfg *config.ModelConfig, funcs functions.Functions, noAction string, exec mcpTools.ToolExecutor) (valid []functions.FuncCallResults, answer string, droppedAll bool) {
	if len(calls) == 0 || !functions.ValidatesToolCalls(cfg.Grammar, cfg.FunctionsConfig, funcs) {
		return calls, content, false
	}
	source := functions.DropSourceText
	if fromDeltas {
		source = functions.DropSourceAutoparser
	}
	valid, dropped := functions.SplitFuncCallsFor(functions.DropContext{Model: cfg.Name, Source: source}, calls, funcs, noAction, serverSideTool(exec))
	if len(dropped) == 0 {
		return valid, content, false
	}
	for _, c := range valid {
		if c.Name != noAction {
			return valid, content, false
		}
	}
	if strings.TrimSpace(content) == "" {
		content = output
	}
	if strings.TrimSpace(content) == "" {
		content = functions.UnavailableToolText(dropped)
	}
	return valid, content, true
}

// serverSideTool reports the tools LocalAI runs itself through exec.
func serverSideTool(exec mcpTools.ToolExecutor) func(string) bool {
	if exec == nil {
		return nil
	}
	return exec.IsTool
}
