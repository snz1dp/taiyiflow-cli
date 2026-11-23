package tui

import (
	"strings"
	"testing"
)

// TestBuildBackendStatusEntriesShowsLicenseNotice 验证授权预提示在后端可用时展示。
func TestBuildBackendStatusEntriesShowsLicenseNotice(t *testing.T) {
	entries := buildBackendStatusEntries(Snapshot{
		BackendAvailable: true,
		LicenseNotice:    "产品服务授权已到期，当前对话与智能体执行会被服务端拒绝，请联系厂商购买授权；录入新授权后立即恢复。",
	})
	if len(entries) != 1 {
		t.Fatalf("expected one license notice entry, got %#v", entries)
	}
	if entries[0].role != "error" || !strings.Contains(entries[0].content, "产品服务授权已到期") {
		t.Fatalf("unexpected license notice entry: %#v", entries[0])
	}
}

// TestBuildBackendStatusEntriesLoginPriorityOverLicense 验证登录提示优先于授权提示。
func TestBuildBackendStatusEntriesLoginPriorityOverLicense(t *testing.T) {
	entries := buildBackendStatusEntries(Snapshot{
		BackendAvailable: true,
		AuthRequired:     true,
		AuthStatusReason: "服务端已连接，但当前尚未登录。",
		LicenseNotice:    "产品服务授权已到期",
	})
	if len(entries) != 1 || !strings.Contains(entries[0].content, "/login") {
		t.Fatalf("expected login hint to take priority, got %#v", entries)
	}
}

// TestBuildBackendStatusEntriesNoNoticeWhenHealthy 验证无授权提示时不新增条目。
func TestBuildBackendStatusEntriesNoNoticeWhenHealthy(t *testing.T) {
	entries := buildBackendStatusEntries(Snapshot{BackendAvailable: true})
	if len(entries) != 0 {
		t.Fatalf("expected no entries for healthy backend, got %#v", entries)
	}
}
