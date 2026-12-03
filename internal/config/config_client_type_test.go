package config

import "testing"

func TestEffectiveClientType(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"空值回落 cli", "", "cli"},
		{"cli 原样", "cli", "cli"},
		{"assistant", "assistant", "assistant"},
		{"agentbot", "agentbot", "agentbot"},
		{"大小写与空白归一", "  Assistant ", "assistant"},
		{"非法值回落 cli", "desktop", "cli"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := Config{ClientType: tc.raw}
			if got := config.EffectiveClientType(); got != tc.want {
				t.Fatalf("EffectiveClientType() = %q, want %q", got, tc.want)
			}
		})
	}
}

// 协同主体类型 + tyac- 前缀令牌才视为接入凭证运行。
func TestIsPrincipalCredential(t *testing.T) {
	cases := []struct {
		name       string
		clientType string
		token      string
		want       bool
	}{
		{"assistant + 凭证", "assistant", "tyac-0123456789abcdef", true},
		{"agentbot + 凭证", "agentbot", "tyac-abc", true},
		{"cli + 凭证不算", "cli", "tyac-abc", false},
		{"assistant + 用户令牌不算", "assistant", "eyJhbGci.xxx", false},
		{"assistant + 空令牌不算", "assistant", "", false},
		{"assistant + 凭证前有空白", "assistant", "  tyac-abc", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := Config{ClientType: tc.clientType, AccessToken: tc.token}
			if got := config.IsPrincipalCredential(); got != tc.want {
				t.Fatalf("IsPrincipalCredential() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsPrincipalCredentialToken(t *testing.T) {
	if !IsPrincipalCredentialToken("tyac-abc") {
		t.Fatal("tyac- 前缀应为接入凭证")
	}
	if IsPrincipalCredentialToken("eyJhbGci.xxx") {
		t.Fatal("用户 JWT 不应为接入凭证")
	}
	if IsPrincipalCredentialToken("") {
		t.Fatal("空令牌不应为接入凭证")
	}
}
