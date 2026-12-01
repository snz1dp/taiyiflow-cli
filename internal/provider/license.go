package provider

import (
	"errors"
	"strings"
	"time"
)

// 平台授权（license）硬限制错误码，与后台 taiyiflow-dev 的
// api/v1/license_guard.py 与 services/client/service.py 保持一致。
const (
	// LicenseErrorCodeExpired 授权到期（含 7 天宽限期耗尽）或授权尚未生效。
	// HTTP 入口返回 403 + 中文 detail；运行 WebSocket 推送 error 事件 data.type；
	// 语音 WebSocket 推送 error_code。
	LicenseErrorCodeExpired = "license_expired"
	// LicenseErrorCodeTerminalLimit 平台全局在线终端数达到授权上限（user_limit×3）。
	// client 协同 WebSocket 以 connection.error 事件 payload.error_code 下发。
	LicenseErrorCodeTerminalLimit = "license_terminal_limit"
)

// 授权拒绝文案，与后台 settings/utils.py 中的常量逐字对齐，仅用于兜底识别；
// 展示时优先使用服务端下发的原始文案。
const (
	licenseExpiredDetailText    = "产品服务授权已到期，请联系厂商购买授权"
	licenseNotStartedDetailText = "产品服务授权尚未生效，请核对授权开始时间"
	licenseTerminalLimitText    = "平台在线终端数已达授权上限"
	licenseUserLimitText        = "用户数已达授权上限"
)

// ServiceLicense 是 GET /config 透出的平台授权摘要，仅用于客户端展示与预提示，
// 实际限制由服务端在建连/对话入口强制执行。旧后端不返回该字段时为 nil。
type ServiceLicense struct {
	// StartTime 授权开始时间；无授权宽限期时为部署时间。
	StartTime *time.Time
	// EndTime 服务截止时间；nil 表示永久。
	EndTime *time.Time
	// UserLimit 用户数上限，-1 表示不限；宽限期为 1。
	UserLimit int
	// UserCount 当前用户数（含禁用用户）。
	UserCount int
	// TerminalLimit 全局在线终端数上限 = UserLimit×3，-1 表示不启用。
	TerminalLimit int
	// Expired 是否已到期（含宽限期耗尽与授权尚未开始），由服务端现算。
	Expired bool
}

// IsLicenseRestrictionError 判断错误是否为平台授权硬限制拒绝（到期/未生效/终端数超限）。
// 这类 403 与登录态无关，不应触发持久令牌刷新或清理登录态。
func IsLicenseRestrictionError(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == 403 && licenseDetailMatches(httpErr.Body) {
		return true
	}
	return licenseDetailMatches(err.Error())
}

// IsLicenseTerminalLimitCode 判断连接错误事件携带的错误码是否为全局终端数超限。
func IsLicenseTerminalLimitCode(code string) bool {
	return strings.TrimSpace(code) == LicenseErrorCodeTerminalLimit
}

// licenseDetailMatches 通过服务端拒绝文案兜底识别授权错误。
// 仅匹配后台固定文案，避免误伤其他 403（如设备准入、账户策略）。
func licenseDetailMatches(message string) bool {
	if strings.TrimSpace(message) == "" {
		return false
	}
	if licenseTextMatches(message) {
		return true
	}
	// HTTP detail 为 JSON 时中文可能被转义为 \uXXXX：逐序列解码后再匹配。
	// 不把整个 body 包成 JSON 字符串解码——body 中的结构引号、原生反斜杠
	// （如 Windows 路径）会导致整体 Unmarshal 失败而漏判。
	if strings.Contains(message, `\u`) {
		return licenseTextMatches(decodeUnicodeEscapes(message))
	}
	return false
}

func licenseTextMatches(text string) bool {
	return strings.Contains(text, licenseExpiredDetailText) ||
		strings.Contains(text, licenseNotStartedDetailText) ||
		strings.Contains(text, licenseTerminalLimitText) ||
		strings.Contains(text, licenseUserLimitText)
}

// decodeUnicodeEscapes 只解码文本中的 \uXXXX（含代理对）序列，其余内容原样保留。
// 非法或不完整的序列按原文跳过，不影响其余序列的解码。
func decodeUnicodeEscapes(text string) string {
	var builder strings.Builder
	builder.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] == '\\' && i+1 < len(text) && text[i+1] == 'u' && i+6 <= len(text) {
			if decoded, ok := decodeHexRune(text[i+2 : i+6]); ok {
				consumed := 6
				// UTF-16 代理对：高代理后紧跟 \uXXXX 低代理时合成完整码点。
				if decoded >= 0xD800 && decoded <= 0xDBFF && i+12 <= len(text) &&
					text[i+6] == '\\' && text[i+7] == 'u' {
					if low, ok := decodeHexRune(text[i+8 : i+12]); ok && low >= 0xDC00 && low <= 0xDFFF {
						decoded = 0x10000 + (decoded-0xD800)<<10 + (low - 0xDC00)
						consumed = 12
					}
				}
				if decoded >= 0xD800 && decoded <= 0xDFFF {
					// 落单代理无法构成合法码点，保留原文。
					builder.WriteString(text[i : i+consumed])
				} else {
					builder.WriteRune(decoded)
				}
				i += consumed
				continue
			}
		}
		builder.WriteByte(text[i])
		i++
	}
	return builder.String()
}

func decodeHexRune(hex string) (rune, bool) {
	var value rune
	for _, c := range hex {
		value <<= 4
		switch {
		case c >= '0' && c <= '9':
			value |= c - '0'
		case c >= 'a' && c <= 'f':
			value |= c - 'a' + 10
		case c >= 'A' && c <= 'F':
			value |= c - 'A' + 10
		default:
			return 0, false
		}
	}
	return value, true
}
