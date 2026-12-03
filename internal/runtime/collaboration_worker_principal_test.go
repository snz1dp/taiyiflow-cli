package runtime

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	internalconfig "snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/config"
	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/provider"
)

func headlessConfig(clientType, token string) internalconfig.Config {
	config := internalconfig.Default()
	config.BackendBaseURL = "https://example.invalid"
	config.ClientID = "client-1"
	config.DeviceID = "device-1"
	config.ClientType = clientType
	config.AccessToken = token
	return config
}

// 协同主体以接入凭证运行：连接串携带协同主体类型与待办/通知能力，人工终端不带。
func TestBuildCollaborationWorkerWebSocketURLClientTypeAndCapabilities(t *testing.T) {
	cases := []struct {
		name        string
		clientType  string
		wantType    string
		wantTodoCap bool
	}{
		{name: "人工终端默认 cli", clientType: "", wantType: provider.ClientTypeCLI, wantTodoCap: false},
		{name: "数字助理", clientType: provider.ClientTypeAssistant, wantType: provider.ClientTypeAssistant, wantTodoCap: true},
		{name: "智能体机器人", clientType: provider.ClientTypeAgentBot, wantType: provider.ClientTypeAgentBot, wantTodoCap: true},
		{name: "非法值回落 cli", clientType: "desktop", wantType: provider.ClientTypeCLI, wantTodoCap: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := buildCollaborationWorkerWebSocketURL(headlessConfig(tc.clientType, "tyac-abc"))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			parsed, err := url.Parse(raw)
			if err != nil {
				t.Fatalf("parse url: %v", err)
			}
			query := parsed.Query()
			if got := query.Get("client_type"); got != tc.wantType {
				t.Fatalf("client_type = %q, want %q", got, tc.wantType)
			}
			capabilities := query.Get("capabilities")
			hasTodo := strings.Contains(capabilities, "task.todo.v1") && strings.Contains(capabilities, "notification.v1")
			if hasTodo != tc.wantTodoCap {
				t.Fatalf("capabilities = %q, want todo cap %v", capabilities, tc.wantTodoCap)
			}
			if !strings.Contains(capabilities, "task.remote_task.v1") {
				t.Fatalf("基础能力丢失: %q", capabilities)
			}
		})
	}
}

// connection.ready 下发 principal_id 时回填配置，供后续运行请求使用。
func TestRecordPrincipalIDFillsConfig(t *testing.T) {
	config := headlessConfig(provider.ClientTypeAssistant, "tyac-abc")
	worker := newCollaborationWorker(nil, nil, &config, CollaborationWorkerOptions{Logf: func(string, ...any) {}})
	worker.recordPrincipalID(json.RawMessage(`{"principal_id": "principal-42"}`))
	if got := worker.currentConfig().PrincipalID; got != "principal-42" {
		t.Fatalf("PrincipalID = %q, want principal-42", got)
	}
}

// 人工终端（无凭证）或非接入凭证不回填主体。
func TestRecordPrincipalIDIgnoresNonCredential(t *testing.T) {
	cases := []struct {
		name   string
		config internalconfig.Config
	}{
		{"cli 不处理", headlessConfig("", "tyac-abc")},
		{"assistant 但令牌非凭证不处理", headlessConfig(provider.ClientTypeAssistant, "user-jwt")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := tc.config
			worker := newCollaborationWorker(nil, nil, &config, CollaborationWorkerOptions{Logf: func(string, ...any) {}})
			worker.recordPrincipalID(json.RawMessage(`{"principal_id": "principal-42"}`))
			if got := worker.currentConfig().PrincipalID; got != "" {
				t.Fatalf("PrincipalID = %q, want empty", got)
			}
		})
	}
}

// 负载缺 principal_id 或解析失败时静默忽略。
func TestRecordPrincipalIDInvalidPayload(t *testing.T) {
	config := headlessConfig(provider.ClientTypeAgentBot, "tyac-abc")
	worker := newCollaborationWorker(nil, nil, &config, CollaborationWorkerOptions{Logf: func(string, ...any) {}})
	worker.recordPrincipalID(json.RawMessage(`{"foo": "bar"}`))
	worker.recordPrincipalID(json.RawMessage(`not-json`))
	worker.recordPrincipalID(nil)
	if got := worker.currentConfig().PrincipalID; got != "" {
		t.Fatalf("PrincipalID = %q, want empty", got)
	}
}
