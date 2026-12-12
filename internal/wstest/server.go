// Package wstest 提供复现「WebSocket 首帧与握手响应同批到达」场景的测试服务端。
package wstest

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/gobwas/ws/wsutil"
)

// HandshakeThenFrame 启动原始 TCP 服务端：读完握手请求后，把 101 响应与 payloads 对应的
// 文本帧用一次写入发出，使客户端在同一次读取里拿到握手响应和这些帧。
// 返回服务地址，以及每次建连都会收到信号的通道。
func HandshakeThenFrame(t testing.TB, payloads ...[]byte) (string, <-chan struct{}) {
	t.Helper()
	var frames bytes.Buffer
	for _, payload := range payloads {
		if err := wsutil.WriteServerText(&frames, payload); err != nil {
			t.Fatalf("build frame failed: %v", err)
		}
	}

	accepted := make(chan struct{}, 16)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			accepted <- struct{}{}
			go func() {
				defer conn.Close()
				response := append([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+handshakeAcceptKey(conn)+"\r\n\r\n"), frames.Bytes()...)
				_, _ = conn.Write(response)
				// 等待客户端关闭连接，避免关闭与读取竞争导致用例本身不稳定。
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return listener.Addr().String(), accepted
}

// handshakeAcceptKey 读取客户端的握手请求并返回对应的 Sec-WebSocket-Accept 值。
func handshakeAcceptKey(conn net.Conn) string {
	reader := bufio.NewReader(conn)
	sum := sha1.Sum([]byte("258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			break
		}
		if line == "\r\n" || line == "\n" {
			break
		}
		name, value, found := strings.Cut(line, ":")
		if found && strings.EqualFold(strings.TrimSpace(name), "Sec-WebSocket-Key") {
			sum = sha1.Sum([]byte(strings.TrimSpace(value) + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		}
	}
	return base64.StdEncoding.EncodeToString(sum[:])
}
