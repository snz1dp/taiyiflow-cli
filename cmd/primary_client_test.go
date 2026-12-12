package cmd

import (
	"context"
	"testing"
	"time"

	internalconfig "snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/config"
	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/workspaceinstance"
	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/wstest"
)

// TestPrimaryClientReadsFrameBufferedDuringHandshake 验证握手响应与首帧同批到达时
// 主 CLI 长连接仍能读到首帧。gobwas/ws 的 Dialer 会把此时已到达的帧字节读进它返回的
// bufio.Reader，若直接从 net.Conn 读取就会丢掉这一帧。
func TestPrimaryClientReadsFrameBufferedDuringHandshake(t *testing.T) {
	addr, accepted := wstest.HandshakeThenFrame(t, []byte(
		`{"type":"primary_cli","event":"primary_task.dispatch","payload":{"prompt":"请总结当前会话","session_id":"session-1"}}`,
	))
	dispatches := make(chan primaryTaskDispatch, 1)
	config := internalconfig.Default()
	config.BackendBaseURL = "http://" + addr
	config.AccessToken = "token-1"
	manager := newPrimaryClientManager(newPrimaryClientConfigRef(config), &workspaceinstance.Lease{InstanceID: "instance-1"}, "session-1", primaryClientOptions{
		PingInterval: time.Hour,
		OnDispatch: func(dispatch primaryTaskDispatch) {
			dispatches <- dispatch
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = manager.Run(ctx) }()

	select {
	case dispatch := <-dispatches:
		if dispatch.Prompt != "请总结当前会话" || dispatch.SessionID != "session-1" {
			t.Fatalf("unexpected dispatch: %+v", dispatch)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("握手后紧跟的首帧未被读取：5 秒内未收到主任务下发")
	}
	// 取走首次建连的记录，之后不应再有新的建连。
	<-accepted
	cancel()
	select {
	case <-time.After(500 * time.Millisecond):
	case <-accepted:
		t.Fatal("读到首帧后不应重连")
	}
}
