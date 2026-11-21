package provider

import (
	"encoding/json"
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
	if strings.Contains(message, licenseExpiredDetailText) ||
		strings.Contains(message, licenseNotStartedDetailText) ||
		strings.Contains(message, licenseTerminalLimitText) ||
		strings.Contains(message, licenseUserLimitText) {
		return true
	}
	// HTTP detail 为 JSON 时中文可能被转义为 \uXXXX，解码后再匹配一次。
	if strings.Contains(message, `\u`) {
		var decoded string
		if err := json.Unmarshal([]byte(`"`+strings.ReplaceAll(message, `"`, `\"`)+`"`), &decoded); err == nil {
			return strings.Contains(decoded, licenseExpiredDetailText) ||
				strings.Contains(decoded, licenseNotStartedDetailText) ||
				strings.Contains(decoded, licenseTerminalLimitText) ||
				strings.Contains(decoded, licenseUserLimitText)
		}
	}
	return false
}
