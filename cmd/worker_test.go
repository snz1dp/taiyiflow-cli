package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	internalconfig "snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/config"
)

// 配置为 agentbot 时 worker 直接拒绝，不进入身份探测或建连。
func TestRunWorkerRejectsAgentBot(t *testing.T) {
	cases := []struct {
		name       string
		clientType string
	}{
		{"agentbot", "agentbot"},
		{"大小写与空白", " AgentBot "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, config := newWorkerTestApp(t)
			config.ClientType = tc.clientType
			config.AccessToken = "tyac-abc"
			saveWorkerTestConfig(t, app, config)
			err := app.runWorker(context.Background(), nil)
			if err == nil || !strings.Contains(err.Error(), "不支持以智能体机器人") {
				t.Fatalf("runWorker() error = %v, want agentbot rejected", err)
			}
		})
	}
}

func newWorkerTestApp(t *testing.T) (*App, internalconfig.Config) {
	t.Helper()
	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	manager, err := internalconfig.NewManager()
	if err != nil {
		t.Fatalf("new manager failed: %v", err)
	}
	config := internalconfig.Default()
	config.BackendBaseURL = "https://example.invalid"
	app := &App{configManager: manager, stderr: &bytes.Buffer{}}
	return app, config
}

func saveWorkerTestConfig(t *testing.T, app *App, config internalconfig.Config) {
	t.Helper()
	if err := app.configManager.Save(config); err != nil {
		t.Fatalf("save config failed: %v", err)
	}
}
