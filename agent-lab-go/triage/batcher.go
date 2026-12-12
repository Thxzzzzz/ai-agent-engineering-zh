package triage

import (
	"sync"
	"time"
)

// Batcher 去抖合批：同一个来源（同一个人、同一个会话）连续发来的几条，安静 QuietFor 后或攒满 MaxItems 条时合成一批处理。
// 人常常把一件事拆成好几条发，逐条分析既浪费又容易误判。onFlush 可能在计时器的 goroutine 里被调用。
type Batcher[T any] struct {
	quietFor time.Duration
	maxItems int
	onFlush  func(key string, items []T)

	mu      sync.Mutex
	pending map[string]*batch[T]
}

type batch[T any] struct {
	items []T
	timer *time.Timer
}

func NewBatcher[T any](quietFor time.Duration, maxItems int, onFlush func(key string, items []T)) *Batcher[T] {
	return &Batcher[T]{quietFor: quietFor, maxItems: maxItems, onFlush: onFlush, pending: map[string]*batch[T]{}}
}

func (b *Batcher[T]) Add(key string, item T) {
	b.mu.Lock()
	old := b.pending[key]
	var items []T
	if old != nil {
		old.timer.Stop()
		items = old.items
	}
	items = append(items, item)
	if len(items) >= b.maxItems {
		delete(b.pending, key)
		b.mu.Unlock()
		b.onFlush(key, items)
		return
	}
	next := &batch[T]{items: items}
	// 计时器回调只处理自己这一批：Stop 不一定拦得住已经触发、正在等锁的旧回调
	next.timer = time.AfterFunc(b.quietFor, func() { b.flush(key, next) })
	b.pending[key] = next
	b.mu.Unlock()
}

// Flush 立刻处理 key 攒着的消息。
func (b *Batcher[T]) Flush(key string) { b.flush(key, nil) }

// FlushAll 退出前调用，别把攒着的消息丢了。
func (b *Batcher[T]) FlushAll() {
	b.mu.Lock()
	keys := make([]string, 0, len(b.pending))
	for k := range b.pending {
		keys = append(keys, k)
	}
	b.mu.Unlock()
	for _, k := range keys {
		b.Flush(k)
	}
}

// only 非 nil 时，只有 key 当前的批次还是它才处理。onFlush 在锁外调用，回调里再 Add 不会死锁。
func (b *Batcher[T]) flush(key string, only *batch[T]) {
	b.mu.Lock()
	cur := b.pending[key]
	if cur == nil || (only != nil && cur != only) {
		b.mu.Unlock()
		return
	}
	cur.timer.Stop()
	delete(b.pending, key)
	b.mu.Unlock()
	b.onFlush(key, cur.items)
}
