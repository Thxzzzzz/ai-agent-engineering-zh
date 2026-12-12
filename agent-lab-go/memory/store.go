// Package memory 是 P4 的长期记忆：带出处与有效期的事实条目、检索打分、写入时的去重与冲突处理、人物档案与反思。
package memory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"

	"agentlab/store"
)

type Origin string

const (
	OriginAuto   Origin = "auto"   // 从对话里自动抽取
	OriginManual Origin = "manual" // 人手写的，自动流程不改
)

// Memory 对应 memories 表的一行；时间都是 Unix 毫秒，可为 NULL 的列用指针。
type Memory struct {
	ID              string  `json:"id"`
	Subject         string  `json:"subject"`
	Content         string  `json:"content"`
	SourceMessageID string  `json:"source_message_id"`
	Importance      int     `json:"importance"`
	Origin          Origin  `json:"origin"`
	CreatedAt       int64   `json:"created_at"`
	LastAccessedAt  int64   `json:"last_accessed_at"`
	ValidFrom       int64   `json:"valid_from"`
	ValidTo         *int64  `json:"valid_to"`
	Supersedes      *string `json:"supersedes"`
}

// NewMemory 是写入一条记忆需要的字段。ValidFrom 为零值表示从 now 起成立；Supersedes 为空表示不取代任何记忆。
type NewMemory struct {
	Subject         string
	Content         string
	SourceMessageID string
	Importance      int
	Origin          Origin
	ValidFrom       time.Time
	Supersedes      string
}

const columns = "id, subject, content, source_message_id, importance, origin, created_at, last_accessed_at, valid_from, valid_to, supersedes"

// Insert 写入一条记忆，连同全文索引，放在一个事务里。
func Insert(ctx context.Context, db *sql.DB, m NewMemory, now time.Time) (Memory, error) {
	var out Memory
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		out, err = insert(ctx, tx, m, now)
		return err
	})
	return out, err
}

// insert 是 Insert 的事务内版本：调用方要把它和别的写操作放进同一个事务时用。
func insert(ctx context.Context, db store.DBTX, m NewMemory, now time.Time) (Memory, error) {
	id := strings.ToLower(rand.Text()[:8])
	validFrom := m.ValidFrom
	if validFrom.IsZero() {
		validFrom = now
	}
	var supersedes any
	if m.Supersedes != "" {
		supersedes = m.Supersedes
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO memories (id, subject, content, source_message_id, importance, origin, created_at, last_accessed_at, valid_from, supersedes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, m.Subject, m.Content, m.SourceMessageID, m.Importance, m.Origin, now.UnixMilli(), now.UnixMilli(), validFrom.UnixMilli(), supersedes)
	if err != nil {
		return Memory{}, err
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO memories_fts (memory_id, subject, content) VALUES (?, ?, ?)", id, m.Subject, m.Content); err != nil {
		return Memory{}, err
	}
	return Get(ctx, db, id)
}

// Get 取一条记忆；不存在时返回 sql.ErrNoRows。
func Get(ctx context.Context, db store.DBTX, id string) (Memory, error) {
	return scan(db.QueryRowContext(ctx, "SELECT "+columns+" FROM memories WHERE id = ?", id))
}

func scan(row interface{ Scan(...any) error }) (Memory, error) {
	var m Memory
	err := row.Scan(&m.ID, &m.Subject, &m.Content, &m.SourceMessageID, &m.Importance, &m.Origin,
		&m.CreatedAt, &m.LastAccessedAt, &m.ValidFrom, &m.ValidTo, &m.Supersedes)
	return m, err
}

// Invalidate 让一条记忆失效而不是删除：旧事实留着，标明它到什么时候为止成立。"以前谁负责"这类问题还答得上来，出错也能追查。
// 返回 false 表示它不存在或早已失效。
func Invalidate(ctx context.Context, db store.DBTX, id string, at time.Time) (bool, error) {
	res, err := db.ExecContext(ctx, "UPDATE memories SET valid_to = ? WHERE id = ? AND valid_to IS NULL", at.UnixMilli(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Valid 按成立时间列出一个对象仍然有效的记忆。
func Valid(ctx context.Context, db store.DBTX, subject string) ([]Memory, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+columns+" FROM memories WHERE subject = ? AND valid_to IS NULL ORDER BY valid_from", subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Memory
	for rows.Next() {
		m, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

var separators = regexp.MustCompile(`[\s\p{P}\p{S}]+`)

// FTSQuery 把查询拆成三字片段再 OR 起来（trigram 分词），命中的片段越多 bm25 越靠前。中文不需要额外的分词器。
// 拆不出任何片段（查询太短）时返回空字符串。
func FTSQuery(text string) string {
	var grams []string
	seen := map[string]bool{}
	for _, word := range separators.Split(text, -1) {
		chars := []rune(word)
		for i := 0; i+3 <= len(chars); i++ {
			g := string(chars[i : i+3])
			if !seen[g] {
				seen[g] = true
				grams = append(grams, g)
			}
		}
	}
	if len(grams) > 64 {
		grams = grams[:64]
	}
	for i, g := range grams {
		grams[i] = `"` + strings.ReplaceAll(g, `"`, `""`) + `"`
	}
	return strings.Join(grams, " OR ")
}

// Candidate 是全文检索的一条命中；BM25 越小越相关（SQLite 的 bm25() 返回负数）。
type Candidate struct {
	Memory
	BM25 float64 `json:"bm25"`
}

type SearchOptions struct {
	Subject string // 空表示不限对象
	Limit   int    // 0 表示默认 20
}

// Search 按关键词找仍然有效的相似记忆（只看有效的：失效的事实不该再影响判断）。
func Search(ctx context.Context, db store.DBTX, text string, opts SearchOptions) ([]Candidate, error) {
	q := FTSQuery(text)
	if q == "" {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	where, args := "", []any{q}
	if opts.Subject != "" {
		where, args = "AND m.subject = ?", append(args, opts.Subject)
	}
	rows, err := db.QueryContext(ctx, fmt.Sprintf(
		`SELECT m.id, m.subject, m.content, m.source_message_id, m.importance, m.origin, m.created_at, m.last_accessed_at,
		        m.valid_from, m.valid_to, m.supersedes, bm25(memories_fts) AS bm25
		 FROM memories_fts f JOIN memories m ON m.id = f.memory_id
		 WHERE memories_fts MATCH ? AND m.valid_to IS NULL %s
		 ORDER BY bm25 LIMIT ?`, where), append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		m := &c.Memory
		if err := rows.Scan(&m.ID, &m.Subject, &m.Content, &m.SourceMessageID, &m.Importance, &m.Origin,
			&m.CreatedAt, &m.LastAccessedAt, &m.ValidFrom, &m.ValidTo, &m.Supersedes, &c.BM25); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Forget 在用户要求"忘掉某人"时真删除：记忆、索引、档案一起删。（自动更新用失效，用户删除用删除，两件事别混。）
// 返回删掉的记忆条数。
func Forget(ctx context.Context, db *sql.DB, subject string) (int, error) {
	var n int64
	err := store.InTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM memories_fts WHERE subject = ?", subject); err != nil {
			return err
		}
		// 别人的记忆可能取代过这个人的记忆：先断开引用，否则外键会挡住删除
		if _, err := tx.ExecContext(ctx, "UPDATE memories SET supersedes = NULL WHERE supersedes IN (SELECT id FROM memories WHERE subject = ?)", subject); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM memories WHERE subject = ?", subject)
		if err != nil {
			return err
		}
		if n, err = res.RowsAffected(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM profiles WHERE subject = ?", subject)
		return err
	})
	return int(n), err
}
