// 从 trace 生成候选任务：go run ./cmd/evals-from-traces traces/*.jsonl > evals/candidates.jsonl
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"agentlab/evals"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return fmt.Errorf("用法：go run ./cmd/evals-from-traces <trace.jsonl...>")
	}
	lines, err := evals.ReadTraces(os.Args[1:])
	if err != nil {
		return err
	}
	existing, err := evals.ExistingFingerprints("evals/tasks.jsonl")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	for _, c := range evals.PickCandidates(lines, existing) {
		if err := enc.Encode(c); err != nil {
			return err
		}
	}
	return nil
}
