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

// 连接串 client_type 跟随客户端类型；任何类型都不声明待办与通知能力（后台按声明派发，CLI 未实现）。
func TestBuildCollaborationWorkerWebSocketURLClientTypeAndCapabilities(t *testing.T) {
	cases := []struct {
		name       string
		clientType string
		wantType   string
	}{
		{name: "人工终端默认 cli", clientType: "", wantType: provider.ClientTypeCLI},
		{name: "数字助理", clientType: provider.ClientTypeAssistant, wantType: provider.ClientTypeAssistant},
		{name: "非法值回落 cli", clientType: "desktop", wantType: provider.ClientTypeCLI},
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
			for _, undeclared := range []string{"task.todo.v1", "notification.v1"} {
				if strings.Contains(capabilities, undeclared) {
					t.Fatalf("capabilities = %q, must not declare %s", capabilities, undeclared)
				}
			}
			if !strings.Contains(capabilities, "task.remote_task.v1") || !strings.Contains(capabilities, "task.dialogue_subtask.v1") {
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
	config := headlessConfig(provider.ClientTypeAssistant, "tyac-abc")
	worker := newCollaborationWorker(nil, nil, &config, CollaborationWorkerOptions{Logf: func(string, ...any) {}})
	worker.recordPrincipalID(json.RawMessage(`{"foo": "bar"}`))
	worker.recordPrincipalID(json.RawMessage(`not-json`))
	worker.recordPrincipalID(nil)
	if got := worker.currentConfig().PrincipalID; got != "" {
		t.Fatalf("PrincipalID = %q, want empty", got)
	}
}
