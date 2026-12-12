package evals

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
)

// 判官对齐：拿人工标注检验 LLM 判官靠不靠谱。命令行入口是 cmd/evals-align。
// 两个文件每行 {"key": "任务id#试验#失败模式", "verdict": "pass" | "fail" | "unknown"}，前者是人标的，后者是判官给的。
type Row struct {
	Key     string  `json:"key"`
	Verdict Verdict `json:"verdict"`
}

type Confusion struct {
	TP int `json:"tp"` // 人判通过，判官也判通过
	FN int `json:"fn"` // 人判通过，判官判失败
	TN int `json:"tn"` // 人判失败，判官也判失败
	FP int `json:"fp"` // 人判失败，判官判通过（最危险：放过了真问题）
}

type Alignment struct {
	TPR       float64 // 真通过里被判通过的比例；没有样本时为 NaN
	TNR       float64 // 真失败里被判失败的比例；没有样本时为 NaN
	Confusion Confusion
	Unknown   int
	Missing   int
}

func Align(human, judge []Row) Alignment {
	j := make(map[string]Verdict, len(judge))
	for _, r := range judge {
		j[r.Key] = r.Verdict
	}
	var a Alignment
	c := &a.Confusion
	for _, h := range human {
		if h.Verdict == Unknown {
			continue
		}
		v, ok := j[h.Key]
		switch {
		case !ok:
			a.Missing++
		case v == Unknown:
			a.Unknown++
		case h.Verdict == Pass && v == Pass:
			c.TP++
		case h.Verdict == Pass:
			c.FN++
		case v == Fail:
			c.TN++
		default:
			c.FP++
		}
	}
	a.TPR, a.TNR = ratio(c.TP, c.TP+c.FN), ratio(c.TN, c.TN+c.FP)
	return a
}

func ratio(a, b int) float64 {
	if b == 0 {
		return math.NaN()
	}
	return float64(a) / float64(b)
}

// String 是命令行打印的结论。
func (a Alignment) String() string {
	confusion, _ := json.Marshal(a.Confusion)
	s := fmt.Sprintf("TPR（真通过被判通过）%.1f%%  TNR（真失败被判失败）%.1f%%\n混淆：%s  判官无法判断 %d  缺少判官结果 %d",
		a.TPR*100, a.TNR*100, confusion, a.Unknown, a.Missing)
	if a.Confusion.FP > 0 {
		s += "\n注意：有真失败被判官放过（fp），先读这些样本，补充失败模式的定义与例子。"
	}
	return s
}

func ReadRows(path string) ([]Row, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []Row
	for i, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r Row
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("%s 第 %d 行：%w", path, i+1, err)
		}
		rows = append(rows, r)
	}
	return rows, nil
}
