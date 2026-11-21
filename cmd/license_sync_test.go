package cmd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/provider"
)

// TestPrimaryClientLicenseTerminalLimitError 验证主 CLI 长连接 connection.error
// 携带 error_code=license_terminal_limit 时返回专用错误类型（慢速重连）。
func TestPrimaryClientLicenseTerminalLimitError(t *testing.T) {
	manager := newPrimaryClientManager(nil, nil, "", primaryClientOptions{})
	raw, err := json.Marshal(map[string]any{
		"type":  primaryClientMessageType,
		"event": primaryClientEventError,
		"payload": map[string]any{
			"message":    "平台在线终端数已达授权上限（6），当前在线 6 个连接",
			"error_code": "license_terminal_limit",
		},
	})
	if err != nil {
		t.Fatalf("marshal payload failed: %v", err)
	}
	handleErr := manager.handleServerEnvelope(nil, raw)
	var limitErr *licenseTerminalLimitError
	if !errors.As(handleErr, &limitErr) {
		t.Fatalf("expected licenseTerminalLimitError, got: %v", handleErr)
	}
	if !strings.Contains(limitErr.Error(), "平台在线终端数已达授权上限") {
		t.Fatalf("expected server message preserved, got: %v", limitErr)
	}
}

// TestPrimaryClientConnectionErrorWithoutLicenseCode 验证普通连接错误仍走通用错误。
func TestPrimaryClientConnectionErrorWithoutLicenseCode(t *testing.T) {
	manager := newPrimaryClientManager(nil, nil, "", primaryClientOptions{})
	raw, err := json.Marshal(map[string]any{
		"type":  primaryClientMessageType,
		"event": primaryClientEventError,
		"payload": map[string]any{
			"message": "终端连接数已达上限（5），当前在线 5 个连接",
		},
	})
	if err != nil {
		t.Fatalf("marshal payload failed: %v", err)
	}
	handleErr := manager.handleServerEnvelope(nil, raw)
	var limitErr *licenseTerminalLimitError
	if errors.As(handleErr, &limitErr) {
		t.Fatalf("expected generic error for per-user limit, got: %v", handleErr)
	}
	if handleErr == nil || !strings.Contains(handleErr.Error(), "终端连接数已达上限") {
		t.Fatalf("expected server message preserved, got: %v", handleErr)
	}
}

// TestIsAuthenticationErrorIgnoresLicense403 验证授权硬限制 403 不触发登录刷新/清理。
func TestIsAuthenticationErrorIgnoresLicense403(t *testing.T) {
	licenseErr := &provider.HTTPError{
		Prefix:     "请求失败",
		StatusCode: 403,
		Body:       `{"detail":"产品服务授权已到期，请联系厂商购买授权"}`,
	}
	if isAuthenticationError(licenseErr) {
		t.Fatal("license 403 must not be treated as authentication error")
	}
	if shouldClearPersistentLogin(licenseErr) {
		t.Fatal("license 403 must not clear persistent login")
	}

	authErr := &provider.HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"forbidden"}`}
	if !isAuthenticationError(authErr) {
		t.Fatal("generic 403 should still be treated as authentication error")
	}
}

// TestExplainBackendFailurePassesThroughLicenseDetail 验证授权 403 文案透传。
func TestExplainBackendFailurePassesThroughLicenseDetail(t *testing.T) {
	licenseErr := &provider.HTTPError{
		Prefix:     "发起对话失败",
		StatusCode: 403,
		Body:       `{"detail":"产品服务授权已到期，请联系厂商购买授权"}`,
	}
	if got := explainBackendFailure(licenseErr); got != "产品服务授权已到期，请联系厂商购买授权" {
		t.Fatalf("expected license detail passthrough, got %q", got)
	}

	notStartedErr := &provider.HTTPError{
		Prefix:     "发起对话失败",
		StatusCode: 403,
		Body:       `{"detail":"产品服务授权尚未生效，请核对授权开始时间"}`,
	}
	if got := explainBackendFailure(notStartedErr); got != "产品服务授权尚未生效，请核对授权开始时间" {
		t.Fatalf("expected not-started detail passthrough, got %q", got)
	}
}

// TestNormalizeStreamEventErrorLicensePassthrough 验证流式授权错误文案直接透传且不归类为可重试。
func TestNormalizeStreamEventErrorLicensePassthrough(t *testing.T) {
	err := normalizeStreamEventError("产品服务授权已到期，请联系厂商购买授权")
	if err == nil || err.Error() != "产品服务授权已到期，请联系厂商购买授权" {
		t.Fatalf("expected license message passthrough, got %v", err)
	}
	if shouldRetryStreamError(err) {
		t.Fatal("license rejection must not be retryable")
	}

	limitErr := normalizeStreamEventError("平台在线终端数已达授权上限（6），当前在线 6 个连接")
	if limitErr == nil || !strings.Contains(limitErr.Error(), "平台在线终端数已达授权上限") {
		t.Fatalf("expected terminal limit message passthrough, got %v", limitErr)
	}
	if shouldRetryStreamError(limitErr) {
		t.Fatal("terminal limit rejection must not be retryable")
	}
}
