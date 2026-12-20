package main

import (
	"fmt"
	"os"
	"time"

	"github.com/yosukeno/pogo/analyze"
	"github.com/yosukeno/pogo/session"
)

// analyzeToolErrorsDir reports how tool calls failed across a directory of
// sessions, per model and tool. It shares the window, format and output flags
// with the latency report.
func analyzeToolErrorsDir(dir string, days int, format, outputPath string) error {
	if dir == "sessions" {
		dir = session.DefaultDir()
	}
	if days < 0 {
		return fmt.Errorf("-analyze-days must not be negative")
	}
	var since int64
	if days > 0 {
		since = time.Now().AddDate(0, 0, -days).UnixMilli()
	}
	report, err := analyze.AnalyzeToolErrors(dir, since)
	if err != nil {
		return fmt.Errorf("failed to analyze sessions: %w", err)
	}
	var output string
	switch format {
	case "json":
		if output, err = analyze.FormatToolErrorsJSON(report); err != nil {
			return fmt.Errorf("failed to format JSON: %w", err)
		}
	case "text":
		output = analyze.FormatToolErrorsText(report)
	default:
		return fmt.Errorf("invalid format %q: use 'text' or 'json'", format)
	}
	if outputPath != "" {
		if err := os.WriteFile(outputPath, []byte(output), 0o644); err != nil {
			return fmt.Errorf("failed to write output file: %w", err)
		}
		fmt.Printf("Analysis written to %s\n", outputPath)
		return nil
	}
	fmt.Println(output)
	return nil
}
