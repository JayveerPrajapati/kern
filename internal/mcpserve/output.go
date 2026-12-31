package mcpserve

import "github.com/JayveerPrajapati/kern/internal/serveoutput"

// RecordToolCall delegates to the canonical serveoutput package.
func RecordToolCall(tool string, args map[string]any, tokensOut int, clientName string) {
	serveoutput.RecordToolCall(tool, args, tokensOut, clientName)
}

// CallOutputBudget delegates to the canonical serveoutput package.
func CallOutputBudget(tool string, args map[string]any) (int, error) {
	return serveoutput.CallOutputBudget(tool, args)
}

// OutputCut delegates to the canonical serveoutput package.
func OutputCut(text string, budget int) int {
	return serveoutput.OutputCut(text, budget)
}

// SandboxOutput delegates to the canonical serveoutput package.
func SandboxOutput(text string, budget int, tool string) string {
	return serveoutput.SandboxOutput(text, budget, tool)
}

// SandboxOutputRetained delegates to the canonical serveoutput package.
func SandboxOutputRetained(text string, budget int, tool, anchor string) string {
	return serveoutput.SandboxOutputRetained(text, budget, tool, anchor)
}

const defaultOutputBudget = serveoutput.DefaultOutputBudget

func outputBudget() int { return serveoutput.OutputBudget() }
