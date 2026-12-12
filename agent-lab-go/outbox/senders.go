package outbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"
)

// JSONLSender 是本地演示用的发送器：把"发出去的消息"追加到一个 JSONL 文件，按幂等键去重。
type JSONLSender struct{ Path string }

type sentLine struct {
	Key      string `json:"key"`
	RemoteID string `json:"remoteId"`
	Target   string `json:"target"`
	Body     string `json:"body"`
	At       string `json:"at"`
}

func (s JSONLSender) Send(_ context.Context, msg Message) (string, error) {
	f, err := os.OpenFile(s.Path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	count := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		count++
		var l sentLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return "", fmt.Errorf("%s 第 %d 行不是合法 JSON：%w", s.Path, count, err)
		}
		if l.Key == msg.IdempotencyKey {
			return l.RemoteID, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	remoteID := fmt.Sprintf("local-%d", count+1)
	line, err := json.Marshal(sentLine{Key: msg.IdempotencyKey, RemoteID: remoteID, Target: msg.Target, Body: msg.Body, At: time.Now().Format(time.RFC3339)})
	if err != nil {
		return "", err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return "", err
	}
	return remoteID, nil
}

// WebhookSender 接真实服务：POST 到一个 webhook（自动化平台、内部网关等），幂等键放在 Idempotency-Key 头里。
type WebhookSender struct{ URL string }

func (s WebhookSender) Send(ctx context.Context, msg Message) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	payload, err := json.Marshal(map[string]string{"target": msg.Target, "text": msg.Body})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", msg.IdempotencyKey)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return "", fmt.Errorf("webhook 返回 %d", res.StatusCode)
	}
	// 对方不一定返回 JSON、也不一定带消息 id，没有就用幂等键代替
	var data struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(res.Body).Decode(&data)
	if data.ID == "" {
		return msg.IdempotencyKey, nil
	}
	return data.ID, nil
}
