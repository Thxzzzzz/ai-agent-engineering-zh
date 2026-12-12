package memory

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"time"

	"agentlab/store"
)

type Weights struct {
	Recency    float64 `json:"recency"`
	Importance float64 `json:"importance"`
	Relevance  float64 `json:"relevance"`
}

// Embedder 把文本转成向量。接真实的向量模型时实现它；不给就用关键词相关性。
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float64, error)
}

type Scored struct {
	Candidate
	Score float64 `json:"score"`
	Parts Weights `json:"parts"` // 三项各自归一后的分数，用于展示打分明细
}

type RetrieveOptions struct {
	Subject  string    // 空表示不限对象
	Limit    int       // 0 表示默认 5
	Weights  Weights   // 零值表示三项权重都是 1
	Embedder Embedder  // nil 表示用 bm25 当相关性
	Now      time.Time // 零值表示 time.Now()
	Decay    float64   // 每小时的衰减系数，0 表示默认 0.995
}

// Retrieve 是检索打分（思路来自 Generative Agents）：最近性 + 重要性 + 相关性，三项各自归一到 0~1 后加权求和。
// 先用全文检索粗筛，再在候选里打分；给了 Embedder 就用向量余弦替换关键词相关性。
func Retrieve(ctx context.Context, db *sql.DB, query string, opts RetrieveOptions) ([]Scored, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	w := opts.Weights
	if w == (Weights{}) {
		w = Weights{Recency: 1, Importance: 1, Relevance: 1}
	}
	decay := opts.Decay
	if decay == 0 {
		decay = 0.995
	}
	candidates, err := Search(ctx, db, query, SearchOptions{Subject: opts.Subject, Limit: 30})
	if err != nil || len(candidates) == 0 {
		return nil, err
	}

	recency := make([]float64, len(candidates))
	importance := make([]float64, len(candidates))
	relevance := make([]float64, len(candidates))
	for k, m := range candidates {
		hours := float64(now.UnixMilli()-m.LastAccessedAt) / float64(time.Hour.Milliseconds())
		recency[k] = math.Pow(decay, hours)
		importance[k] = float64(m.Importance) / 10
		relevance[k] = -m.BM25
	}
	if opts.Embedder != nil {
		if relevance, err = cosineScores(ctx, opts.Embedder, query, candidates); err != nil {
			return nil, err
		}
	}

	r, i, v := normalize(recency), normalize(importance), normalize(relevance)
	scored := make([]Scored, len(candidates))
	for k, m := range candidates {
		p := Weights{Recency: r[k], Importance: i[k], Relevance: v[k]}
		scored[k] = Scored{Candidate: m, Parts: p, Score: w.Recency*p.Recency + w.Importance*p.Importance + w.Relevance*p.Relevance}
	}
	slices.SortStableFunc(scored, func(a, b Scored) int { return cmp.Compare(b.Score, a.Score) })
	limit := opts.Limit
	if limit <= 0 {
		limit = 5
	}
	scored = scored[:min(limit, len(scored))]

	// 被检索到也算一次"想起"：刷新最近访问时间，常用的记忆不容易沉底
	err = store.InTx(ctx, db, func(tx *sql.Tx) error {
		for _, m := range scored {
			if _, err := tx.ExecContext(ctx, "UPDATE memories SET last_accessed_at = ? WHERE id = ?", now.UnixMilli(), m.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return scored, err
}

func normalize(xs []float64) []float64 {
	lo, hi := slices.Min(xs), slices.Max(xs)
	out := make([]float64, len(xs))
	for k, x := range xs {
		if hi == lo {
			out[k] = 1
		} else {
			out[k] = (x - lo) / (hi - lo)
		}
	}
	return out
}

func cosineScores(ctx context.Context, e Embedder, query string, cs []Candidate) ([]float64, error) {
	texts := []string{query}
	for _, c := range cs {
		texts = append(texts, c.Content)
	}
	vecs, err := e.Embed(ctx, texts)
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(texts) {
		return nil, fmt.Errorf("向量模型返回了 %d 个向量，期望 %d 个", len(vecs), len(texts))
	}
	dot := func(a, b []float64) float64 {
		s := 0.0
		for k := range min(len(a), len(b)) {
			s += a[k] * b[k]
		}
		return s
	}
	norm := func(a []float64) float64 {
		if n := math.Sqrt(dot(a, a)); n > 0 {
			return n
		}
		return 1
	}
	q := vecs[0]
	out := make([]float64, len(cs))
	for k, v := range vecs[1:] {
		out[k] = dot(q, v) / (norm(q) * norm(v))
	}
	return out, nil
}
