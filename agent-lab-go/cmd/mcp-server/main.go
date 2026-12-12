// 日程 MCP 服务（stdio 传输）：go run ./cmd/mcp-server
// 一般不用手动启动：MCP 客户端会把它作为子进程拉起来。
package main

import (
	"context"
	"log"
	"os"
	"os/signal"

	"agentlab/mcpserver"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := mcpserver.Serve(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err) // log 默认写 stderr，不会污染协议通道
	}
}
