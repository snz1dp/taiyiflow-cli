package provider

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsLicenseRestrictionErrorMatchesHTTP403Detail(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "到期 403 JSON detail",
			err:  &HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"产品服务授权已到期，请联系厂商购买授权"}`},
			want: true,
		},
		{
			name: "未生效 403 JSON detail",
			err:  &HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"产品服务授权尚未生效，请核对授权开始时间"}`},
			want: true,
		},
		{
			name: "包装后的授权错误",
			err:  fmt.Errorf("外层: %w", &HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"产品服务授权已到期，请联系厂商购买授权"}`}),
			want: true,
		},
		{
			name: "普通 403 不误判",
			err:  &HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"设备准入策略禁止当前客户端连接"}`},
			want: false,
		},
		{
			name: "401 不误判",
			err:  &HTTPError{Prefix: "请求失败", StatusCode: 401, Body: `{"detail":"unauthorized"}`},
			want: false,
		},
		{
			name: "流式 error 事件文案兜底",
			err:  errors.New("产品服务授权已到期，请联系厂商购买授权"),
			want: true,
		},
		{
			name: "终端数超限文案兜底",
			err:  errors.New("平台在线终端数已达授权上限（6），当前在线 6 个连接"),
			want: true,
		},
		{
			name: "用户数超限 403（登录首建同步被拦）",
			err:  &HTTPError{Prefix: "持久令牌自动登录失败", StatusCode: 403, Body: `{"detail":"用户数已达授权上限（1），请扩容授权"}`},
			want: true,
		},
		{
			name: "unicode 转义 detail",
			err:  &HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"\u4ea7\u54c1\u670d\u52a1\u6388\u6743\u5df2\u5230\u671f\uff0c\u8bf7\u8054\u7cfb\u5382\u5546\u8d2d\u4e70\u6388\u6743"}`},
			want: true,
		},
		{
			name: "unicode 转义 detail 含原生反斜杠（Windows 路径）仍识别",
			err:  &HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"\u4ea7\u54c1\u670d\u52a1\u6388\u6743\u5df2\u5230\u671f\uff0c\u8bf7\u8054\u7cfb\u5382\u5546\u8d2d\u4e70\u6388\u6743","path":"C:\Users\test"}`},
			want: true,
		},
		{
			name: "非法转义序列不影响其余序列解码",
			err:  &HTTPError{Prefix: "请求失败", StatusCode: 403, Body: `{"detail":"\uZZZZ\u4ea7\u54c1\u670d\u52a1\u6388\u6743\u5df2\u5230\u671f\uff0c\u8bf7\u8054\u7cfb\u5382\u5546\u8d2d\u4e70\u6388\u6743"}`},
			want: true,
		},
		{
			name: "nil 错误",
			err:  nil,
			want: false,
		},
		{
			name: "无关错误",
			err:  errors.New("connection refused"),
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsLicenseRestrictionError(tc.err); got != tc.want {
				t.Fatalf("IsLicenseRestrictionError(%v) = %t, want %t", tc.err, got, tc.want)
			}
		})
	}
}

func TestIsLicenseTerminalLimitCode(t *testing.T) {
	if !IsLicenseTerminalLimitCode("license_terminal_limit") {
		t.Fatal("expected license_terminal_limit to match")
	}
	if !IsLicenseTerminalLimitCode(" license_terminal_limit ") {
		t.Fatal("expected trimmed code to match")
	}
	if IsLicenseTerminalLimitCode("license_expired") || IsLicenseTerminalLimitCode("") {
		t.Fatal("unexpected code matched")
	}
}
