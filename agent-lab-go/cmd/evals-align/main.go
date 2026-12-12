// 判官对齐：go run ./cmd/evals-align evals/labels.jsonl evals/judged.jsonl
package main

import (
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
	if len(os.Args) != 3 {
		return fmt.Errorf("用法：go run ./cmd/evals-align <人工标注.jsonl> <判官结果.jsonl>")
	}
	human, err := evals.ReadRows(os.Args[1])
	if err != nil {
		return err
	}
	judge, err := evals.ReadRows(os.Args[2])
	if err != nil {
		return err
	}
	fmt.Println(evals.Align(human, judge))
	return nil
}
