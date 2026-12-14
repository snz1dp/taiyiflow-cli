package runtime

import (
	"reflect"
	"strings"
	"testing"
)

const (
	testLaunchdPath = "/usr/bin:/bin:/usr/sbin:/sbin"
	testLoginPath   = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/go/bin"
)

func TestFindPasswdShell(t *testing.T) {
	passwd := "root:x:0:0:root:/root:/bin/bash\n" +
		"dev:x:501:20:dev:/home/dev:/usr/bin/zsh\n" +
		"broken:x:502:20\n"
	if got := findPasswdShell(strings.NewReader(passwd), "dev"); got != "/usr/bin/zsh" {
		t.Fatalf("findPasswdShell(dev) = %q, want /usr/bin/zsh", got)
	}
	if got := findPasswdShell(strings.NewReader(passwd), "missing"); got != "" {
		t.Fatalf("findPasswdShell(missing) = %q, want empty", got)
	}
}

func TestResolveLoginShellPrefersEnv(t *testing.T) {
	t.Setenv("SHELL", "/usr/local/bin/fish")
	if got := resolveLoginShell(); got != "/usr/local/bin/fish" {
		t.Fatalf("resolveLoginShell() = %q, want /usr/local/bin/fish", got)
	}
}

func TestParseLoginShellEnvOutput(t *testing.T) {
	output := strings.Join([]string{
		"welcome banner",
		loginShellEnvMarker,
		"JAVA_HOME=/Users/dev/sdkman/candidates/java/current",
		"not a pair",
		"1BAD=x",
		"EMPTY=",
		"PATH=" + testLoginPath,
		loginShellEnvMarker,
		"trailing noise",
	}, "\n")

	env, err := parseLoginShellEnvOutput(output)
	if err != nil {
		t.Fatalf("parseLoginShellEnvOutput() error = %v", err)
	}
	want := map[string]string{
		"JAVA_HOME": "/Users/dev/sdkman/candidates/java/current",
		"EMPTY":     "",
		"PATH":      testLoginPath,
	}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("parseLoginShellEnvOutput() = %v, want %v", env, want)
	}
}

func TestParseLoginShellEnvOutputWithoutMarker(t *testing.T) {
	if _, err := parseLoginShellEnvOutput("PATH=/usr/bin"); err == nil {
		t.Fatal("parseLoginShellEnvOutput() error = nil, want marker missing error")
	}
}

func TestLoginShellEnvOverridesFromDaemon(t *testing.T) {
	current := map[string]string{"PATH": testLaunchdPath, "HOME": "/Users/dev", "LANG": "C"}
	login := map[string]string{
		"PATH":         testLoginPath,
		"JAVA_HOME":    "/sdkman/java",
		"LANG":         "zh_CN.UTF-8",
		"HOME":         "/elsewhere",
		"LD_PRELOAD":   "/tmp/evil.so",
		"SSL_CERT_DIR": "/tmp/certs",
	}

	overrides := loginShellEnvOverrides(current, login)

	want := map[string]string{"PATH": testLoginPath, "JAVA_HOME": "/sdkman/java"}
	if !reflect.DeepEqual(overrides, want) {
		t.Fatalf("loginShellEnvOverrides() = %v, want %v", overrides, want)
	}
}

func TestLoginShellEnvOverridesFromTerminal(t *testing.T) {
	current := map[string]string{"PATH": "/tools/bin:/usr/bin:/bin"}
	login := map[string]string{"PATH": testLoginPath}

	overrides := loginShellEnvOverrides(current, login)

	wantPath := "/tools/bin:/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin:/usr/sbin:/sbin:/usr/local/go/bin"
	if overrides["PATH"] != wantPath {
		t.Fatalf("PATH = %q, want %q", overrides["PATH"], wantPath)
	}
}

func TestLoginShellEnvOverridesWithoutLoginPath(t *testing.T) {
	overrides := loginShellEnvOverrides(map[string]string{"PATH": testLaunchdPath}, map[string]string{})
	if len(overrides) != 0 {
		t.Fatalf("loginShellEnvOverrides() = %v, want empty", overrides)
	}
}
