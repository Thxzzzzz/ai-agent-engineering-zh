// Package store 打开 SQLite 数据库并执行迁移。驱动是纯 Go 的 modernc.org/sqlite，不需要 cgo。
package store

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // 注册驱动名 "sqlite"
)

// Open 打开（必要时创建）数据库并执行迁移。path 为 ":memory:" 时是内存库，测试用。
// PRAGMA 写在 DSN 里，驱动对每个新连接都会执行：
// WAL 让 CLI 和后台进程可以同时读写同一个库；busy_timeout 让写冲突时等一会儿而不是立刻报错；
// _txlock=immediate 让事务一开始就拿写锁，避免两个进程都先读后写、升级写锁时互相卡死。
func Open(path string) (*sql.DB, error) {
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite 同一时刻只有一个写者；只开一个连接，内存库也不会因为换了连接而变成另一个空库。
	// 代价：事务进行中不能再用 db 发查询（会一直等这个连接），事务里的读写一律走 tx。
	db.SetMaxOpenConns(1)
	if err := migrate(context.Background(), db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// DBTX 是 *sql.DB 和 *sql.Tx 的共同部分：同一个函数既能单独执行，也能放进调用方的事务里。
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// InTx 在一个事务里执行 fn：fn 返回错误就整个回滚，否则提交。
func InTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// 每个迁移在一个事务里执行，失败就整个回滚，user_version 也不会前进。
func migrate(ctx context.Context, db *sql.DB) error {
	var current int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	for v := current; v < len(migrations); v++ {
		err := InTx(ctx, db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", v+1))
			return err
		})
		if err != nil {
			return fmt.Errorf("执行第 %d 个迁移失败：%w", v+1, err)
		}
	}
	return nil
}
