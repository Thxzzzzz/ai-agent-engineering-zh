package outbox

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// DeliveredMessage 是对方实际收到的一条消息。
type DeliveredMessage struct {
	Target, Body, RemoteID string
}

// FakeMessageAPI 模拟一个支持幂等键的外部消息服务：同一个键只投递一次，重复请求返回第一次的结果。
// 还能模拟两种故障：前 FailNext 次直接失败；"其实发出去了，但响应在路上丢了"（LoseResponseNext）。
type FakeMessageAPI struct {
	mu               sync.Mutex
	delivered        []DeliveredMessage
	byKey            map[string]string
	FailNext         int
	LoseResponseNext int
}

func (a *FakeMessageAPI) Send(_ context.Context, msg Message) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.FailNext > 0 {
		a.FailNext--
		return "", errors.New("503 Service Unavailable")
	}
	if a.byKey == nil {
		a.byKey = map[string]string{}
	}
	remoteID, ok := a.byKey[msg.IdempotencyKey]
	if !ok {
		remoteID = fmt.Sprintf("m%d", len(a.delivered)+1)
		a.byKey[msg.IdempotencyKey] = remoteID
		a.delivered = append(a.delivered, DeliveredMessage{Target: msg.Target, Body: msg.Body, RemoteID: remoteID})
	}
	if a.LoseResponseNext > 0 {
		a.LoseResponseNext--
		return "", errors.New("连接超时（对方其实已经收到）")
	}
	return remoteID, nil
}

// Delivered 返回对方实际收到的消息（副本）。
func (a *FakeMessageAPI) Delivered() []DeliveredMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]DeliveredMessage(nil), a.delivered...)
}
