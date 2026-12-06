# CLI 与后端联调确认清单：协同主体 headless 运行与能力对齐

- 发起方：taiyiflow-cli，提交 `77c59c3 fix(worker): 协同主体 headless 运行与后台对齐`
- 日期：2026-12-06
- 对照真值：sibling 后端 `../taiyiflow-dev/src/backend/base/taiyiflow`，HEAD `823a46159d`，分支 `feature/agent-loop-graceful-shutdown`
- 状态：**已完成（源码核对）**。下列各项「需要确认的问题」均已在后端源码中核实闭环，结论写在每项的「核对结论」里；「验收标准」属于联调判据，尚未联调。
- 结论先行：两项 High 均不是阻塞项。`principal_id` 身份链路与 `tyac-` 接入凭证鉴权在后端均已实现，与 CLI 侧改动对得上。真实遗留见文末「遗留事项」。

## High-1：principal_id 身份链路

### 背景

本次提交将协同主体身份从复用 `client_type` 改为独立的 `principal_id` 通道：

- CLI 运行请求体新增 `principal_id` 字段（`internal/provider/taiyiflow/client.go:483`，`streamRequestBody` / `buildStreamRequestBody`）。
- 协同 worker 从 WebSocket `connection.ready` 负载中解析 `principal_id` 回填配置（`internal/runtime/collaboration_worker.go:913-936` `recordPrincipalID`，调用点 `:329`）。
- 子任务/协同任务运行请求 `client_type` 恒为 `cli`，身份只由 `principal_id` 携带（`internal/runtime/subtask_tools.go:577-578`）。
- AgentLoop 恢复请求从发起快照保留 `principal_id`（`internal/agentloop/types.go` `ResumeRequest`）。

### 需要确认的问题与核对结论

1. `connection.ready` 负载是否含 `principal_id`？
   **已闭环**：含。`services/client/service.py:685-698`，字段名就是 `principal_id`，取 `connection.principal_id`。CLI 按 `payload.principal_id` 解析，字段名一致。
2. assistant 接入凭证建连时，主体是否解析为 `assistant` 而非 `desktop`？
   **已闭环**：凭凭证建连时主体由凭证唯一确定，`client_type` 跟随主体类型（`services/client/service.py:1719-1720`、`:1788-1794`、`:1844`）。`_resolve_credential_principal`（`:1852-1877`）按凭证明文定位主体，无效或已重置直接拒绝。人工终端自报 `assistant` / `agentbot` 而不带凭证时，建连报「后台数字助理与智能体机器人接入必须携带接入凭证」（`:1796-1797`）。只有人类终端才落 `desktop`。
3. CLI 未携带 `principal_id` 时的回落是否为预期行为？
   **已闭环**：`processing/process.py:634-647` 调 `resolve_human_principal`，服务账号解析为 `agentbot`，其余按 `client_type` 解析为 `desktop` 终端主体。人工终端不带 `principal_id` 正是预期；仅旧恢复快照会落这一分支（后台 `services/agent_principal/service.py:258-300`）。
4. 归属校验所依据的账号体系与凭证归属账号是否一致？
   **已闭环**：一致。凭证鉴权把 `current_user` 落在主体的 `principal_user_id`（`services/auth/utils.py:126-141`），而主体的 `owner_user_id` 必须与 `principal_user_id` 相等（`services/agent_principal/service.py:189-191`）。归属校验 `processing/process.py:629-633` 比较的是 `principal.owner_user_id != current_user.userid`，必然通过。运行请求模型已含 `principal_id` / `actor_principal_id`（`schema/run.py:261-262`）。

### 验收标准（联调判据，未联调）

- assistant worker 建连后，`connection.ready` 负载含 `principal_id`，CLI 日志输出「协同主体已就绪: principal_id=...」。
- 后台派发的协同任务，其运行请求体携带 `principal_id`，后端归属校验通过。
- 执行产生的消息/会话归属落在该主体名下，而非回落的 desktop 主体。

## High-2：tyac- 接入凭证鉴权

### 背景

- CLI 以 `tyac-` 前缀识别协同主体接入凭证明文（`internal/config/config.go:304` `PrincipalCredentialPrefix`）。
- `IsPrincipalCredential()` 为 true 时，worker 跳过用户信息探测与持久令牌续期（`cmd/worker.go:77-84`）。
- WS 建连与 HTTP 运行请求均以 `access_token`（tyac- 明文）携带该凭证。

### 需要确认的问题与核对结论

1. `tyac-` 凭证由谁签发、规则是什么？
   **已闭环**：后台签发。前缀常量 `AGENT_PRINCIPAL_TOKEN_PREFIX = "tyac-"`（`services/database/models/agent_app/utils.py:25`），明文为前缀加 64 位随机 hex（`:52-53`），库内只存 SHA-256 哈希 `credential_hash`（`services/agent_principal/model.py:95`）。签发入口：助理由所有者本人经自助接口（`api/v1/agent_principal_client.py:242`），机器人由管理接口（`api/v1/agent_principal_manager.py:548`）。
2. 两条鉴权链路是否打通？
   **已闭环（直连部署）**：
   - HTTP：`extract_principal_credential` 取凭证，`_principal_credential_loginuser` 解析主体账号（`services/auth/utils.py:93-110`、`:126-141`），经 `api_key_security` 接入（`:399-412`）。
   - WS：`_resolve_credential_principal`（`services/client/service.py:1852-1877`）。
   - 两条链路都支持两种携带方式：独立头 `X-Taiyi-Principal-Credential`（经融合网关时用），或直连的 `Authorization: Bearer tyac-…`（仅在请求不带网关身份头时生效）。
   - 限制：经融合网关时 `Authorization` 必须是网关凭证，CLI 目前没有网关凭证来源，只支持直连后台。见遗留事项 1。
3. 「凭证已限定可用接口范围」指哪些接口？
   **已闭环**：白名单 `PRINCIPAL_CREDENTIAL_ALLOWED_PREFIXES`（`services/auth/utils.py:67-75`）放行 `/run/`、`/sessions`、`/agents/flows/`、`/agents/upload/`、`/agents/download/`、`/agents/client/call/`、`/agents/client/collaborations`，另精确放行 `/config`；拒绝 `/run/tool-calls/` 前缀与 `/tool-results` 后缀（`:77-82`）。范围外一律 403「接入凭证仅可用于执行协同任务，无权调用该接口」。其中 `/agents/upload/` 由 `823a46159d` 放行。
4. 凭证过期、吊销、换发时的后端行为？
   **已闭环**：
   - 过期：主体凭证没有有效期字段，永不过期。CLI 跳过令牌续期是对的。
   - 重置：哈希被替换，旧凭证查不到。HTTP 返回 403「接入凭证无效或已被重置」（`services/auth/utils.py:133-134`）；WS 握手返回 409 加同一文案（`services/client/service.py:1873`、`api/v1/agent_client.py:523-524`）。
   - 重置同时踢下线：`api/v1/agent_principal_manager.py:530` 调 `kick_principal_connections`，CLI 收到 `connection.kicked` 后不重连直接退出（`internal/runtime/collaboration_worker.go:223-226`、`:358`）。
   - 主体被禁用：403「协同主体已禁用」。
5. agentbot 服务账号的网关鉴权通道是否打通？
   **已拍板，不恢复承接**：经网关的通道未打通，CLI 已去掉对智能体机器人的支持，`client_type=agentbot` 启动即报错。后续是否恢复另行决定，不在本清单内。

### 验收标准（联调判据，未联调）

- 配置 `client_type=assistant` + `tyac-` 凭证后，worker 建连成功。
- 运行请求鉴权通过，不出现「用户凭据无效」（403）类错误。
- 凭证重置场景下，旧进程被踢下线并退出，不重连。

## 附：CLI 侧行为变更（后端知悉）

1. 撤回 `task.todo.v1` 与 `notification.v1` 能力声明。后端按声明派发：`task.todo.v1` 在受支持能力清单内（`services/client/protocol.py:16`、`:93-101`），声明即会被投递待办；通知投递也只看声明（`services/client/service.py:3626-3634`）。CLI 未实现这两类处理，撤回后不再接单。CLI 本就不发 `notification.*` 事件，未声明通知能力不影响它。
2. 运行请求 `client_type` 恒为 `cli`：后端 `schema/run.py:252` 的 Literal 不含 `assistant` / `agentbot`，此前传 `assistant` 会被拒绝，本次为必要修复。
3. `client_type=agentbot` 的存量配置在 CLI worker 启动即报错退出；若由 daemon（launchd/systemd）托管会反复重启失败，需用户改配置。

## 联调复现方式

```yaml
# ~/.snz1dp/config/taiyiflow.yaml
client_type: assistant
access_token: tyac-xxxx   # 后端签发的接入凭证明文
```

```bash
taiyiflow-cli worker
# 观察点：
# 1. stderr 输出「以协同主体身份运行: client_type=assistant」
# 2. stderr 输出「协同主体已就绪: principal_id=...」
# 3. 派发 dialogue_subtask 后，运行请求体带 principal_id 且后台归属校验通过
```

## 遗留事项（不在本清单闭环范围内，待另行安排）

1. **经融合网关的鉴权通道**：CLI 只往 `Authorization` 放一个令牌，而 `Authorization: Bearer tyac-…` 仅在请求不带网关身份头时才被接受（`services/auth/utils.py:103-110`）。网关对非 JWT 的 Bearer 如何处理、是否透传 `X-Taiyi-*` 头，两个仓库内无法证实。当前只支持直连后台。
2. **握手被拒时的无限重连**：凭证无效时握手被拒，CLI 与普通断连同样处理，每 3 秒重连一次直到进程被停（`internal/runtime/collaboration_worker.go:211-247`）。建议对「凭证无效 / 主体已禁用」这类不可自愈的拒绝直接退出。
