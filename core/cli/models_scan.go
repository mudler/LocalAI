package cli

import (
	"fmt"

	cliContext "github.com/mudler/LocalAI/core/cli/context"
	"github.com/mudler/LocalAI/pkg/modelscan"
)

// ModelsScan is "local-ai models scan": a static scan of local GGUF files. It
// reads the file but never loads or runs it. Exit codes follow gguf-radar:
// 0 all files CLEAN, 2 a file is SUSPICIOUS or MALICIOUS, 1 a file could not
// be scanned and nothing was flagged.
type ModelsScan struct {
	Paths []string `arg:"" name:"paths" help:"GGUF files to scan"`
	JSON  bool     `name:"json" help:"Print the reports as JSON"`
}

func (ms *ModelsScan) Run(_ *cliContext.Context) error {
	reports := make([]*modelscan.Report, 0, len(ms.Paths))
	for _, p := range ms.Paths {
		reports = append(reports, modelscan.ScanFile(p))
	}
	if ms.JSON {
		out, err := modelscan.ReportsJSON(reports)
		if err != nil {
			return err
		}
		fmt.Println(string(out))
	} else {
		for _, r := range reports {
			fmt.Printf("%s: %s\n", r.Path, r.Verdict)
			for _, f := range r.Findings {
				fmt.Printf("  [%s] %s: %s\n", f.Severity, f.ID, f.Message)
			}
			if r.Error != "" {
				fmt.Printf("  error: %s\n", r.Error)
			}
		}
	}
	if code := modelscan.ExitCode(reports); code != modelscan.ExitClean {
		return ExitCodeError{Code: code}
	}
	return nil
}
