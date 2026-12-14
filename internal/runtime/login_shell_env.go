package runtime

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"time"
)

const (
	loginShellEnvMarker  = "__TAIYI_LOGIN_SHELL_ENV__"
	loginShellEnvTimeout = 5 * time.Second
)

// loginShellEnvExcludedPrefixes 影响本进程动态库加载与证书信任的变量不从登录环境补入。
var loginShellEnvExcludedPrefixes = []string{"LD_", "DYLD_", "SSL_CERT_"}

// LoadLoginShellEnv 用登录 shell 读取用户环境，把当前进程缺少的变量补入进程环境。
//
// worker 由 launchd/systemd 拉起时环境里只有 HOME，PATH 仅含系统默认目录，且不会加载
// ~/.zshrc、~/.bash_profile 等用户配置，任务命令因此找不到用户安装的 go、rg 等工具。
// 已存在的变量不覆盖；PATH 在当前值为登录 PATH 子集时采用登录 PATH，否则只追加缺失目录。
// 返回写入的变量个数；出错时进程环境保持不变。
func LoadLoginShellEnv(ctx context.Context) (int, error) {
	if runtime.GOOS == "windows" {
		return 0, nil
	}
	loginEnv, err := readLoginShellEnv(ctx)
	if err != nil {
		return 0, err
	}
	overrides := loginShellEnvOverrides(environMap(), loginEnv)
	for key, value := range overrides {
		_ = os.Setenv(key, value)
	}
	return len(overrides), nil
}

// resolveLoginShell 返回用户的登录 shell。
// systemd 用户单元可能不带 SHELL，此时回退到 /etc/passwd 中登记的 shell。
func resolveLoginShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	if shell := passwdLoginShell(); shell != "" {
		return shell
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

func passwdLoginShell() string {
	currentUser, err := user.Current()
	if err != nil {
		return ""
	}
	file, err := os.Open("/etc/passwd")
	if err != nil {
		return ""
	}
	defer file.Close()
	return findPasswdShell(file, currentUser.Username)
}

// findPasswdShell 在 passwd 格式的内容中查找用户登记的 shell，查不到时返回空。
func findPasswdShell(r io.Reader, username string) string {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) == 7 && fields[0] == username {
			return fields[6]
		}
	}
	return ""
}

func readLoginShellEnv(ctx context.Context) (map[string]string, error) {
	shell := resolveLoginShell()
	// 需要交互模式：nvm、conda、Homebrew 等通常在 ~/.zshrc、~/.bashrc 中初始化，仅登录模式读不到
	script := fmt.Sprintf("printf '\\n%s\\n'; env; printf '\\n%s\\n'", loginShellEnvMarker, loginShellEnvMarker)
	ctx, cancel := context.WithTimeout(ctx, loginShellEnvTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, shell, "-i", "-l", "-c", script)
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, fmt.Errorf("%w: %s", err, bytes.TrimSpace(exitErr.Stderr))
		}
		return nil, err
	}
	return parseLoginShellEnvOutput(string(output))
}

// parseLoginShellEnvOutput 取两个标记之间的 KEY=VALUE 行。
// rc 文件打印的横幅、提示符等杂讯都在标记之外，不会被当成变量。
func parseLoginShellEnvOutput(output string) (map[string]string, error) {
	start := strings.Index(output, loginShellEnvMarker)
	end := strings.LastIndex(output, loginShellEnvMarker)
	if start < 0 || end <= start {
		return nil, errors.New("登录 shell 输出中未找到环境变量分隔标记")
	}
	body := output[start+len(loginShellEnvMarker) : end]
	env := map[string]string{}
	for _, line := range strings.Split(body, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || !isShellEnvKey(key) {
			continue
		}
		env[key] = value
	}
	return env, nil
}

func isShellEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		isLetter := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !isLetter && !(i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// loginShellEnvOverrides 计算需要写入进程环境的变量（含 PATH）。
func loginShellEnvOverrides(current, login map[string]string) map[string]string {
	overrides := map[string]string{}
	for key, value := range login {
		if key == "PATH" {
			continue
		}
		if _, exists := current[key]; exists {
			continue
		}
		if hasLoginShellEnvExcludedPrefix(key) {
			continue
		}
		overrides[key] = value
	}

	loginPath := nonEmptyPathEntries(login["PATH"])
	if len(loginPath) == 0 {
		return overrides
	}
	currentPath := nonEmptyPathEntries(current["PATH"])
	loginSet := make(map[string]struct{}, len(loginPath))
	for _, dir := range loginPath {
		loginSet[dir] = struct{}{}
	}
	// 守护进程启动时当前 PATH 是登录 PATH 的子集，直接采用登录 PATH 以保留用户配置的目录顺序
	isSubset := true
	for _, dir := range currentPath {
		if _, ok := loginSet[dir]; !ok {
			isSubset = false
			break
		}
	}
	if isSubset {
		overrides["PATH"] = strings.Join(loginPath, string(os.PathListSeparator))
		return overrides
	}
	currentSet := make(map[string]struct{}, len(currentPath))
	merged := append([]string{}, currentPath...)
	for _, dir := range currentPath {
		currentSet[dir] = struct{}{}
	}
	for _, dir := range loginPath {
		if _, ok := currentSet[dir]; !ok {
			merged = append(merged, dir)
		}
	}
	overrides["PATH"] = strings.Join(merged, string(os.PathListSeparator))
	return overrides
}

func hasLoginShellEnvExcludedPrefix(key string) bool {
	for _, prefix := range loginShellEnvExcludedPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func nonEmptyPathEntries(pathValue string) []string {
	entries := strings.Split(pathValue, string(os.PathListSeparator))
	result := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry != "" {
			result = append(result, entry)
		}
	}
	return result
}

func environMap() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		env[key] = value
	}
	return env
}
