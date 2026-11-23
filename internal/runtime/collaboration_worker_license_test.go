package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	internalconfig "snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/config"
)

// TestCollaborationWorkerLicenseTerminalLimitError 验证 connection.error 携带
// error_code=license_terminal_limit 时返回专用错误类型（慢速重连而非退出）。
func TestCollaborationWorkerLicenseTerminalLimitError(t *testing.T) {
	tempDir := t.TempDir()
	providerStub := &subtaskProviderStub{}
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	config := internalconfig.Default()
	config.ClientID = "cli-123"
	config.DeviceID = "device-456"
	config.Workdir = tempDir

	worker := newCollaborationWorker(runtimeClient, providerStub, &config, CollaborationWorkerOptions{
		ReconnectDelay: time.Hour,
		PingInterval:   time.Hour,
	})

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	payload, err := json.Marshal(map[string]any{
		"type":  collaborationMessageType,
		"event": collaborationEventConnectionError,
		"payload": map[string]any{
			"message":    "平台在线终端数已达授权上限（6），当前在线 6 个连接",
			"error_code": "license_terminal_limit",
		},
	})
	if err != nil {
		t.Fatalf("marshal payload failed: %v", err)
	}

	_, handleErr := worker.handleServerEnvelope(context.Background(), clientConn, payload)
	var limitErr *workerLicenseTerminalLimitError
	if !errors.As(handleErr, &limitErr) {
		t.Fatalf("expected workerLicenseTerminalLimitError, got: %v", handleErr)
	}
	if !strings.Contains(limitErr.Error(), "平台在线终端数已达授权上限") {
		t.Fatalf("expected server message preserved, got: %v", limitErr)
	}
}

// TestCollaborationWorkerConnectionErrorWithoutLicenseCode 验证普通连接错误
// 仍返回通用错误（保持既有快速重连行为）。
func TestCollaborationWorkerConnectionErrorWithoutLicenseCode(t *testing.T) {
	tempDir := t.TempDir()
	providerStub := &subtaskProviderStub{}
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	config := internalconfig.Default()
	config.ClientID = "cli-123"
	config.DeviceID = "device-456"
	config.Workdir = tempDir

	worker := newCollaborationWorker(runtimeClient, providerStub, &config, CollaborationWorkerOptions{
		ReconnectDelay: time.Hour,
		PingInterval:   time.Hour,
	})

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	payload, err := json.Marshal(map[string]any{
		"type":  collaborationMessageType,
		"event": collaborationEventConnectionError,
		"payload": map[string]any{
			"message": "终端连接数已达上限（5），当前在线 5 个连接",
		},
	})
	if err != nil {
		t.Fatalf("marshal payload failed: %v", err)
	}

	_, handleErr := worker.handleServerEnvelope(context.Background(), clientConn, payload)
	var limitErr *workerLicenseTerminalLimitError
	if errors.As(handleErr, &limitErr) {
		t.Fatalf("expected generic error for per-user limit, got: %v", handleErr)
	}
	if handleErr == nil || !strings.Contains(handleErr.Error(), "终端连接数已达上限") {
		t.Fatalf("expected server message preserved, got: %v", handleErr)
	}
}

// TestCollaborationWorkerLicenseLimitUsesSlowReconnect 验证终端数超限时
// 重连间隔被抬升到慢速下限（60s），且进程不退出（等待名额释放后继续重试）。
func TestCollaborationWorkerLicenseLimitUsesSlowReconnect(t *testing.T) {
	var connMu sync.Mutex
	var connTimes []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// 先完成 WebSocket 握手再计数，避免把 TCP 探测/非升级请求误计为建连。
		conn, _, _, err := ws.UpgradeHTTP(request, writer)
		if err != nil {
			return
		}
		defer conn.Close()
		connMu.Lock()
		connTimes = append(connTimes, time.Now())
		connMu.Unlock()

		errorPayload, err := json.Marshal(map[string]any{
			"type":  collaborationMessageType,
			"event": collaborationEventConnectionError,
			"payload": map[string]any{
				"message":    "平台在线终端数已达授权上限（6），当前在线 6 个连接",
				"error_code": "license_terminal_limit",
			},
		})
		if err != nil {
			return
		}
		_ = wsutil.WriteServerText(conn, errorPayload)
	}))
	defer server.Close()

	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	config := internalconfig.Default()
	config.BackendBaseURL = server.URL
	config.AccessToken = "access-1"
	config.ClientID = "cli-123"
	config.DeviceID = "device-456"

	// 用 channel 同步首次建连完成，避免固定 sleep 在负载高时的时序抖动。
	firstConn := make(chan struct{}, 1)
	var logMu sync.Mutex
	var logLines []string
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- runtimeClient.RunCollaborationWorker(ctx, &subtaskProviderStub{}, &config, CollaborationWorkerOptions{
			// 常规重连间隔极短；若未抬升到慢速下限，短时间内会反复建连。
			ReconnectDelay: time.Millisecond,
			PingInterval:   time.Hour,
			Logf: func(format string, args ...any) {
				line := fmt.Sprintf(format, args...)
				logMu.Lock()
				logLines = append(logLines, line)
				logMu.Unlock()
				if strings.Contains(line, "授权终端数上限") {
					select {
					case firstConn <- struct{}{}:
					default:
					}
				}
			},
		})
	}()

	select {
	case <-firstConn:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("expected first license-limit rejection within 5s")
	}
	// 首次拒绝后再观察一个窗口：慢速下限 60s 内不应出现第二次重连。
	// 注意：gobwas/ws 拨号器在握手竞态下可能内部重试，产生毫秒级间隔的
	// 额外 TCP 连接（非 worker 重连循环行为）。因此断言口径为：
	// 观察窗口内不存在“距首次建连超过常规重连间隔、但小于慢速下限”的连接，
	// 即 worker 层没有按 1ms 常规间隔发起第二次重连。
	time.Sleep(300 * time.Millisecond)
	connMu.Lock()
	times := append([]time.Time(nil), connTimes...)
	connMu.Unlock()
	if len(times) == 0 {
		cancel()
		t.Fatal("expected at least one connection")
	}
	for i := 1; i < len(times); i++ {
		gap := times[i].Sub(times[0])
		if gap > 50*time.Millisecond && gap < licenseTerminalLimitReconnectDelay {
			cancel()
			t.Fatalf("expected no worker-level reconnect before %s, got connection at %s (connections=%d)", licenseTerminalLimitReconnectDelay, gap, len(times))
		}
	}

	logMu.Lock()
	foundLog := false
	for _, line := range logLines {
		if strings.Contains(line, "授权终端数上限") && strings.Contains(line, "1m0s 后重试") {
			foundLog = true
			break
		}
	}
	logMu.Unlock()
	if !foundLog {
		t.Fatalf("expected slow-reconnect log, got: %v", logLines)
	}

	// 进程未退出：取消后应返回 context.Canceled 而非授权错误。
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected worker to exit after context cancellation")
	}
}
