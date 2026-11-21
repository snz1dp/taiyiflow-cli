package cmd

import (
	"strings"
	"testing"
	"time"

	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/provider"
	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/tui"
)

func TestBuildLicenseNoticeNilForLegacyBackend(t *testing.T) {
	if notice := buildLicenseNotice(nil, time.Now()); notice != "" {
		t.Fatalf("expected no notice for legacy backend, got %q", notice)
	}
}

func TestBuildLicenseNoticeExpired(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.Local)
	end := now.Add(-24 * time.Hour)
	notice := buildLicenseNotice(&provider.ServiceLicense{EndTime: &end, Expired: true}, now)
	if !strings.Contains(notice, "产品服务授权已到期") || !strings.Contains(notice, "联系厂商购买授权") {
		t.Fatalf("unexpected expired notice: %q", notice)
	}
}

func TestBuildLicenseNoticeNotStarted(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.Local)
	start := now.Add(48 * time.Hour)
	notice := buildLicenseNotice(&provider.ServiceLicense{StartTime: &start, Expired: true}, now)
	if !strings.Contains(notice, "尚未生效") {
		t.Fatalf("unexpected not-started notice: %q", notice)
	}
}

func TestBuildLicenseNoticeExpiringSoon(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.Local)
	end := now.Add(3 * 24 * time.Hour)
	notice := buildLicenseNotice(&provider.ServiceLicense{EndTime: &end}, now)
	if !strings.Contains(notice, "到期") || !strings.Contains(notice, "续期") {
		t.Fatalf("unexpected expiring-soon notice: %q", notice)
	}
}

func TestBuildLicenseNoticeHealthy(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.Local)
	end := now.Add(90 * 24 * time.Hour)
	if notice := buildLicenseNotice(&provider.ServiceLicense{EndTime: &end}, now); notice != "" {
		t.Fatalf("expected no notice for healthy license, got %q", notice)
	}

	// 永久授权（end_time=nil）不提示。
	if notice := buildLicenseNotice(&provider.ServiceLicense{UserLimit: -1, TerminalLimit: -1}, now); notice != "" {
		t.Fatalf("expected no notice for perpetual license, got %q", notice)
	}
}

func TestApplyServiceConfigToTUISnapshotSetsLicenseNotice(t *testing.T) {
	snapshot := tui.Snapshot{}
	end := time.Now().Add(-time.Hour)
	applyServiceConfigToTUISnapshot(&snapshot, &provider.ServiceConfig{
		License: &provider.ServiceLicense{EndTime: &end, Expired: true},
	})
	if !strings.Contains(snapshot.LicenseNotice, "产品服务授权已到期") {
		t.Fatalf("unexpected snapshot license notice: %q", snapshot.LicenseNotice)
	}

	// 旧后端（无 license）清空提示。
	applyServiceConfigToTUISnapshot(&snapshot, &provider.ServiceConfig{})
	if snapshot.LicenseNotice != "" {
		t.Fatalf("expected license notice cleared for legacy backend, got %#v", snapshot)
	}
}
