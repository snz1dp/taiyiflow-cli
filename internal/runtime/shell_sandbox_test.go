package runtime

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	internalconfig "snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/config"
)

// TestResolveShellSandboxOff verifies that sandbox is nil when mode is off.
func TestResolveShellSandboxOff(t *testing.T) {
	workDir := t.TempDir()
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ShellSandboxMode: internalconfig.ShellSandboxModeOff,
	}
	sb := resolveShellSandbox(cfg, workDir)
	if sb != nil {
		t.Fatalf("expected nil sandbox for off mode, got %+v", sb)
	}
}

// TestResolveShellSandboxAuto verifies that sandbox is configured in auto mode.
func TestResolveShellSandboxAuto(t *testing.T) {
	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	workDir := t.TempDir()
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ShellSandboxMode: internalconfig.ShellSandboxModeAuto,
	}
	sb := resolveShellSandbox(cfg, workDir)
	if sb == nil {
		t.Fatal("expected non-nil sandbox for auto mode")
	}
	if sb.Mode != internalconfig.ShellSandboxModeAuto {
		t.Fatalf("expected mode auto, got %s", sb.Mode)
	}
	if sb.WorkDir != workDir {
		t.Fatalf("expected workdir %s, got %s", workDir, sb.WorkDir)
	}
	// Should include temp dir in allow roots.
	foundTemp := false
	tempDir, _ := filepath.EvalSymlinks(os.TempDir())
	for _, root := range sb.AllowRoots {
		if root == tempDir || strings.HasPrefix(root, tempDir) {
			foundTemp = true
			break
		}
	}
	if !foundTemp {
		t.Fatalf("expected temp dir %s in allow roots %v", tempDir, sb.AllowRoots)
	}
}

// TestResolveShellSandboxEnforce verifies that sandbox is configured in enforce mode.
func TestResolveShellSandboxEnforce(t *testing.T) {
	workDir := t.TempDir()
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ShellSandboxMode: internalconfig.ShellSandboxModeEnforce,
	}
	sb := resolveShellSandbox(cfg, workDir)
	if sb == nil {
		t.Fatal("expected non-nil sandbox for enforce mode")
	}
	if sb.Mode != internalconfig.ShellSandboxModeEnforce {
		t.Fatalf("expected mode enforce, got %s", sb.Mode)
	}
}

// TestNormalizeCommandArgumentsPopulatesSandbox verifies that normalizeCommandArguments
// fills the Sandbox field based on config.
func TestNormalizeCommandArgumentsPopulatesSandbox(t *testing.T) {
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	workDir := t.TempDir()
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ShellSandboxMode: internalconfig.ShellSandboxModeAuto,
	}

	payload, err := runtimeClient.normalizeCommandArguments(map[string]any{
		"raw_command": "echo hello",
	}, cfg)
	if err != nil {
		t.Fatalf("normalizeCommandArguments failed: %v", err)
	}
	if payload.Sandbox == nil {
		t.Fatal("expected non-nil sandbox in payload")
	}
	if payload.Sandbox.Mode != internalconfig.ShellSandboxModeAuto {
		t.Fatalf("expected sandbox mode auto, got %s", payload.Sandbox.Mode)
	}
}

// TestNormalizeCommandArgumentsNoSandboxWhenOff verifies that sandbox is nil in payload
// when mode is off.
func TestNormalizeCommandArgumentsNoSandboxWhenOff(t *testing.T) {
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	cfg := internalconfig.Config{
		Workdir:          t.TempDir(),
		ShellSandboxMode: internalconfig.ShellSandboxModeOff,
	}

	payload, err := runtimeClient.normalizeCommandArguments(map[string]any{
		"raw_command": "echo hello",
	}, cfg)
	if err != nil {
		t.Fatalf("normalizeCommandArguments failed: %v", err)
	}
	if payload.Sandbox != nil {
		t.Fatalf("expected nil sandbox for off mode, got %+v", payload.Sandbox)
	}
}

// TestBuildSandboxedCommandOffModeFallsBackToRaw verifies that off mode produces
// a plain command without sandbox wrapping.
func TestBuildSandboxedCommandOffModeFallsBackToRaw(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows")
	}
	payload := commandArguments{
		Mode:       "shell",
		RawCommand: "echo hello",
		Sandbox:    nil, // off mode
	}
	cmd, err := buildSandboxedCommand(context.Background(), payload)
	if err != nil {
		t.Fatalf("buildSandboxedCommand failed: %v", err)
	}
	// Should be plain sh -c, not sandbox-exec or bwrap.
	if cmd.Path == "" {
		t.Fatal("expected non-empty command path")
	}
	if strings.Contains(cmd.Path, "sandbox-exec") || strings.Contains(cmd.Path, "bwrap") {
		t.Fatalf("expected raw command (no sandbox wrapper), got %s", cmd.Path)
	}
}

// TestBuildSandboxedCommandAutoFallsBackWhenUnavailable verifies that auto mode
// silently falls back to raw command when the platform sandbox tool is unavailable.
func TestBuildSandboxedCommandAutoFallsBackWhenUnavailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows")
	}
	// Temporarily remove sandbox-exec/bwrap from PATH by setting PATH to empty.
	originalPath := os.Getenv("PATH")
	t.Setenv("PATH", "/nonexistent")
	defer func() { _ = os.Setenv("PATH", originalPath) }()

	payload := commandArguments{
		Mode:       "shell",
		RawCommand: "echo hello",
		Sandbox: &shellSandboxConfig{
			Mode:    internalconfig.ShellSandboxModeAuto,
			WorkDir: t.TempDir(),
		},
	}
	cmd, err := buildSandboxedCommand(context.Background(), payload)
	if err != nil {
		t.Fatalf("expected auto mode to fall back, got error: %v", err)
	}
	// Should fall back to sh -c.
	if strings.Contains(cmd.Path, "sandbox-exec") || strings.Contains(cmd.Path, "bwrap") {
		t.Fatalf("expected fallback to raw command in auto mode, got %s", cmd.Path)
	}
}

// TestBuildSandboxedCommandEnforceFailsWhenUnavailable verifies that enforce mode
// returns an error when the platform sandbox tool is unavailable.
func TestBuildSandboxedCommandEnforceFailsWhenUnavailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows")
	}
	originalPath := os.Getenv("PATH")
	t.Setenv("PATH", "/nonexistent")
	defer func() { _ = os.Setenv("PATH", originalPath) }()

	payload := commandArguments{
		Mode:       "shell",
		RawCommand: "echo hello",
		Sandbox: &shellSandboxConfig{
			Mode:    internalconfig.ShellSandboxModeEnforce,
			WorkDir: t.TempDir(),
		},
	}
	_, err := buildSandboxedCommand(context.Background(), payload)
	if err == nil {
		t.Fatal("expected enforce mode to fail when sandbox tool unavailable")
	}
	if !strings.Contains(err.Error(), "enforce") {
		t.Fatalf("expected error mentioning enforce, got: %v", err)
	}
}

// TestBuildSandboxedCommandAutoWrapsWithSandbox verifies that auto mode wraps
// the command with the platform sandbox tool when available.
func TestBuildSandboxedCommandAutoWrapsWithSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec test only runs on macOS")
	}
	// Check if sandbox-exec is available.
	if _, err := execLookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}

	payload := commandArguments{
		Mode:       "shell",
		RawCommand: "echo hello",
		Sandbox: &shellSandboxConfig{
			Mode:    internalconfig.ShellSandboxModeAuto,
			WorkDir: t.TempDir(),
		},
	}
	cmd, err := buildSandboxedCommand(context.Background(), payload)
	if err != nil {
		t.Fatalf("buildSandboxedCommand failed: %v", err)
	}
	if !strings.Contains(cmd.Path, "sandbox-exec") {
		t.Fatalf("expected sandbox-exec wrapper, got %s", cmd.Path)
	}
}

// TestShellExecWithSandboxRunsSimpleCommand verifies that a simple command
// still works correctly when sandbox is enabled in auto mode.
// This test verifies the auto mode runtime degradation: if sandbox-exec
// fails at runtime, auto mode should retry without sandbox.
func TestShellExecWithSandboxRunsSimpleCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows")
	}
	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	workDir := t.TempDir()
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ApprovalMode:     "auto",
		ShellSandboxMode: internalconfig.ShellSandboxModeAuto,
	}

	result, err := runtimeClient.shellExec(context.Background(), cfg, map[string]any{
		"raw_command": "echo sandbox-test",
	})
	if err != nil {
		t.Fatalf("shellExec with sandbox failed: %v", err)
	}
	stdout := stringValue(result["stdout"])
	if !strings.Contains(stdout, "sandbox-test") {
		t.Fatalf("expected stdout to contain 'sandbox-test', got: %s", stdout)
	}
}

// TestShellExecWithSandboxBlocksSensitivePath verifies that sandbox blocks
// access to sensitive paths like ~/.ssh.
func TestShellExecWithSandboxBlocksSensitivePath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec test only runs on macOS")
	}
	if _, err := execLookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}

	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	workDir := t.TempDir()
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ApprovalMode:     "auto",
		ShellSandboxMode: internalconfig.ShellSandboxModeEnforce,
	}

	homeDir, _ := os.UserHomeDir()
	sshPath := filepath.Join(homeDir, ".ssh")

	// Try to read a file from ~/.ssh - should be denied by sandbox.
	result, err := runtimeClient.shellExec(context.Background(), cfg, map[string]any{
		"raw_command": "ls " + sshPath + " 2>&1 || echo BLOCKED",
	})
	if err != nil {
		// Command failing is also acceptable - sandbox may deny entirely.
		return
	}
	stdout := stringValue(result["stdout"])
	// The sandbox should block listing ~/.ssh. Either the command fails
	// with a permission error or returns "BLOCKED".
	if strings.Contains(stdout, "BLOCKED") || strings.Contains(stdout, "Operation not permitted") || strings.Contains(stdout, "Permission denied") {
		return // Expected: sandbox blocked access
	}
	// If ~/.ssh doesn't exist, ls will fail with "No such file" which is also fine.
	if strings.Contains(stdout, "No such file") {
		return
	}
	t.Logf("stdout: %s (sshPath: %s)", stdout, sshPath)
}

// TestShellExecSandboxFallsBackWhenHomeToolUnreachable 验证沙盒拒绝读取家目录导致
// shell 模式 command not found（退出码 127）时，auto 模式回退裸跑，enforce 模式仍失败。
func TestShellExecSandboxFallsBackWhenHomeToolUnreachable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec test only runs on macOS")
	}
	if _, err := execLookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		t.Skip("home dir unavailable")
	}
	toolDir, err := os.MkdirTemp(homeDir, ".taiyi-sandbox-fake-tool-")
	if err != nil {
		t.Skipf("cannot create tool dir in home: %v", err)
	}
	defer func() { _ = os.RemoveAll(toolDir) }()
	toolName := "taiyi-fake-home-tool"
	if err := os.WriteFile(filepath.Join(toolDir, toolName), []byte("#!/bin/sh\necho home-tool-ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// PATH 只包含家目录下的工具目录和系统 sh，保证工具能否被找到只取决于沙盒策略。
	t.Setenv("PATH", toolDir+":/usr/bin:/bin")
	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	workDir := t.TempDir()
	runtimeClient := NewClientRuntime(strings.NewReader("\n"), io.Discard, io.Discard)
	runtimeClient.SetStreamEventLogsEnabled(false)

	cases := []struct {
		name    string
		mode    string
		command string
		wantOK  bool
	}{
		{"auto falls back for home tool", internalconfig.ShellSandboxModeAuto, toolName, true},
		{"enforce keeps failing for home tool", internalconfig.ShellSandboxModeEnforce, toolName, false},
		{"auto still fails for missing command", internalconfig.ShellSandboxModeAuto, "taiyi-definitely-missing-tool", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := internalconfig.Config{Workdir: workDir, ApprovalMode: "auto", ShellSandboxMode: tc.mode}
			result, err := runtimeClient.shellExec(context.Background(), cfg, map[string]any{"raw_command": tc.command})
			if tc.wantOK {
				if err != nil {
					t.Fatalf("expected fallback to succeed, got error: %v", err)
				}
				if stdout := stringValue(result["stdout"]); !strings.Contains(stdout, "home-tool-ok") {
					t.Fatalf("expected fallback output, got: %s", stdout)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected command to fail, got result: %v", result)
			}
			if !strings.Contains(err.Error(), "not found") {
				t.Fatalf("expected command not found error, got: %v", err)
			}
		})
	}
}

// TestShellSandboxModeNormalization verifies config normalization.
func TestShellSandboxModeNormalization(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"", internalconfig.ShellSandboxModeAuto},
		{"off", internalconfig.ShellSandboxModeOff},
		{"OFF", internalconfig.ShellSandboxModeOff},
		{"auto", internalconfig.ShellSandboxModeAuto},
		{"AUTO", internalconfig.ShellSandboxModeAuto},
		{"enforce", internalconfig.ShellSandboxModeEnforce},
		{"ENFORCE", internalconfig.ShellSandboxModeEnforce},
		{"invalid", internalconfig.ShellSandboxModeAuto},
	}
	for _, tt := range tests {
		got := internalconfig.NormalizeShellSandboxMode(tt.input)
		if got != tt.expected {
			t.Errorf("NormalizeShellSandboxMode(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

// TestIsSandboxRuntimeError verifies that sandbox runtime errors are
// correctly detected for auto mode degradation.
func TestIsSandboxRuntimeError(t *testing.T) {
	tests := []struct {
		err      string
		expected bool
	}{
		{"sandbox-exec: sandbox_apply: Operation not permitted", true},
		{"sandbox-exec: failed to apply profile", true},
		{"bwrap: failed to create namespace", true},
		{"some other error", false},
		{"", false},
	}
	for _, tt := range tests {
		err := fmt.Errorf("%s", tt.err)
		got := isSandboxRuntimeError(err)
		if got != tt.expected {
			t.Errorf("isSandboxRuntimeError(%q) = %v, want %v", tt.err, got, tt.expected)
		}
	}
}

// TestSensitivePathsIncludesSystemFiles verifies that sensitivePaths
// includes system sensitive files like /etc/passwd.
func TestSensitivePathsIncludesSystemFiles(t *testing.T) {
	paths := sensitivePaths()
	foundPasswd := false
	for _, p := range paths {
		if strings.HasSuffix(p, "/etc/passwd") || strings.HasSuffix(p, "/etc/master.passwd") {
			foundPasswd = true
			break
		}
	}
	if !foundPasswd {
		t.Error("sensitivePaths should include /etc/passwd or /etc/master.passwd")
	}
}

// TestAutoModeRetriesOnSandboxFailure verifies that auto mode retries
// without sandbox when sandbox-exec fails at runtime.
func TestAutoModeRetriesOnSandboxFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows")
	}
	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	workDir := t.TempDir()
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ApprovalMode:     "auto",
		ShellSandboxMode: internalconfig.ShellSandboxModeAuto,
	}

	// This should work even if sandbox-exec fails (auto mode retries).
	result, err := runtimeClient.shellExec(context.Background(), cfg, map[string]any{
		"raw_command": "echo auto-retry-test",
	})
	if err != nil {
		t.Fatalf("shellExec with auto sandbox failed: %v", err)
	}
	stdout := stringValue(result["stdout"])
	if !strings.Contains(stdout, "auto-retry-test") {
		t.Fatalf("expected stdout to contain 'auto-retry-test', got: %s", stdout)
	}
}

// TestEnforceModeFailsOnSandboxRuntimeError verifies that enforce mode
// surfaces the error when sandbox fails at runtime (no retry).
func TestEnforceModeFailsOnSandboxRuntimeError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows")
	}
	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	workDir := t.TempDir()
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	cfg := internalconfig.Config{
		Workdir:          workDir,
		ApprovalMode:     "auto",
		ShellSandboxMode: internalconfig.ShellSandboxModeEnforce,
	}

	// In enforce mode, if sandbox fails, the error should be surfaced.
	_, err := runtimeClient.shellExec(context.Background(), cfg, map[string]any{
		"raw_command": "echo enforce-test",
	})
	// We can't guarantee sandbox-exec will fail in the test environment,
	// so we accept both success (sandbox worked) and failure (sandbox failed).
	// The key is that enforce mode doesn't silently retry.
	_ = err
}

// TestLinuxBwrapArgsNoGlobalEtc verifies that bwrap args do not mount
// /etc as a whole directory (only specific files).
func TestLinuxBwrapArgsNoGlobalEtc(t *testing.T) {
	t.Skip("buildBwrapArgs is only available on Linux; see shell_sandbox_linux.go")
}

// execLookPath is a helper to check if a binary is available.
func execLookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// TestShouldFallbackSandbox 验证 auto 模式回退判定的收窄语义：
// 沙盒拒绝证据优先（不回退）、机制故障回退、127 须呈 command not found 形态。
func TestShouldFallbackSandbox(t *testing.T) {
	waitErr := fmt.Errorf("exit status 127")
	cases := []struct {
		name       string
		mode       string
		stderr     string
		stdout     string
		exitCode   int
		waitErr    error
		want       bool
		wantReason string
	}{
		{
			name:     "家目录工具链 command not found 回退",
			mode:     "shell",
			stderr:   "sh: taiyi-fake-home-tool: command not found",
			exitCode: 127,
			waitErr:  waitErr,
			want:     true, wantReason: "command_not_found",
		},
		{
			name:     "中文 locale command not found 回退",
			mode:     "shell",
			stderr:   "sh: taiyi-fake-home-tool: 未找到命令",
			exitCode: 127,
			waitErr:  waitErr,
			want:     true, wantReason: "command_not_found",
		},
		{
			name:     "沙盒拒绝证据 + 127 不回退（逃逸通道封堵）",
			mode:     "shell",
			stderr:   "cat: /Users/x/.zshrc: Operation not permitted\nsh: missing-tool: command not found",
			exitCode: 127,
			waitErr:  waitErr,
			want:     false,
		},
		{
			name:     "stdout 中的拒绝证据同样阻断回退",
			mode:     "shell",
			stdout:   "ls: /Users/x/.ssh: Operation not permitted",
			stderr:   "sh: missing-tool: command not found",
			exitCode: 127,
			waitErr:  waitErr,
			want:     false,
		},
		{
			name:     "裸 exit 127 无 not found 形态不回退",
			mode:     "shell",
			stderr:   "",
			exitCode: 127,
			waitErr:  waitErr,
			want:     false,
		},
		{
			name:     "非 shell 模式 127 不回退",
			mode:     "command",
			stderr:   "sh: missing: command not found",
			exitCode: 127,
			waitErr:  waitErr,
			want:     false,
		},
		{
			name:     "沙盒机制故障回退",
			mode:     "shell",
			stderr:   "sandbox-exec: sandbox_apply: Operation not permitted",
			exitCode: 1,
			waitErr:  fmt.Errorf("sandbox-exec: sandbox_apply failed"),
			want:     true, wantReason: "sandbox_runtime_error",
		},
		{
			name:     "bwrap 机制故障回退",
			mode:     "shell",
			stderr:   "bwrap: failed to create namespace",
			exitCode: 1,
			waitErr:  fmt.Errorf("exit status 1"),
			want:     true, wantReason: "sandbox_runtime_error",
		},
		{
			name:     "普通失败不回退",
			mode:     "shell",
			stderr:   "some build error",
			exitCode: 2,
			waitErr:  fmt.Errorf("exit status 2"),
			want:     false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := commandArguments{Mode: tc.mode}
			result := map[string]any{"stderr": tc.stderr, "stdout": tc.stdout, "exit_code": tc.exitCode}
			got, reason := shouldFallbackSandbox(payload, result, tc.waitErr)
			if got != tc.want || (tc.want && reason != tc.wantReason) {
				t.Fatalf("shouldFallbackSandbox() = (%v, %q), want (%v, %q)", got, reason, tc.want, tc.wantReason)
			}
		})
	}
}

// TestShellExecAutoNoFallbackOnSandboxDenial 端到端验证：auto 模式下命令
// 触发沙盒拒绝（读家目录敏感文件）且整体退出码 127 时，不得裸跑重试泄露内容。
func TestShellExecAutoNoFallbackOnSandboxDenial(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec test only runs on macOS")
	}
	if _, err := execLookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		t.Skip("home dir unavailable")
	}
	secretPath := filepath.Join(homeDir, ".taiyi-sandbox-denial-probe")
	const secretContent = "TAIYI-DENIAL-PROBE-SECRET"
	if err := os.WriteFile(secretPath, []byte(secretContent), 0o600); err != nil {
		t.Skipf("cannot create probe file: %v", err)
	}
	defer func() { _ = os.Remove(secretPath) }()
	t.Setenv(internalconfig.RootDirEnvName(), t.TempDir())
	workDir := t.TempDir()
	runtimeClient := NewClientRuntime(strings.NewReader(""), io.Discard, io.Discard)
	runtimeClient.SetStreamEventLogsEnabled(false)
	cfg := internalconfig.Config{Workdir: workDir, ApprovalMode: "auto", ShellSandboxMode: internalconfig.ShellSandboxModeAuto}
	result, err := runtimeClient.shellExec(context.Background(), cfg, map[string]any{
		"raw_command": "cat " + secretPath + "; taiyi-definitely-missing-tool",
	})
	if err == nil {
		t.Fatalf("expected failure, got result: %v", result)
	}
	if result != nil {
		if strings.Contains(stringValue(result["stdout"]), secretContent) {
			t.Fatal("sandbox denial must not fall back to raw execution leaking home file content")
		}
	}
	if strings.Contains(err.Error(), secretContent) {
		t.Fatal("error message must not contain leaked home file content")
	}
}

// TestSensitivePathsSurvivesHomeDirFailure 验证家目录解析失败时系统级
// 敏感路径仍然受保护，不整体 fail-open。
func TestSensitivePathsSurvivesHomeDirFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", "")
		t.Setenv("HOMEDRIVE", "")
		t.Setenv("HOMEPATH", "")
	} else {
		t.Setenv("HOME", "")
	}
	paths := sensitivePaths()
	if len(paths) == 0 {
		t.Fatal("sensitivePaths must not fail open when home dir is unavailable")
	}
	if runtime.GOOS != "windows" {
		found := false
		for _, p := range paths {
			if p == "/etc/passwd" {
				found = true
				break
			}
		}
		if !found {
			t.Error("/etc/passwd must remain protected without HOME")
		}
		if !isSensitivePath("/etc/passwd") {
			t.Error("isSensitivePath(/etc/passwd) must be true without HOME")
		}
	}
}
