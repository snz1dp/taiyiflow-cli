# Plan: 协同主体 headless 运行修复（能力声明回退 + 运行请求携带主体）

- 状态：阶段 1 至 5 代码实施与自动验证已完成（见第 8 节）；待用户完成第 5 节联调验收。CLI 与后台改动均未提交。
- 日期：2026-12-06
- 权威计划：本文件是本事项的唯一实施计划；后续进展、范围调整和验收结果只回本文件更新，不另建同事项计划。
- 涉及仓库：CLI `taiyiflow-cli`（阶段 1 至 4）与后台 `taiyiflow-dev`（阶段 3）
- 当前项目：`/Users/neeker/工作/技术开发平台/人工智能平台/太乙智启/taiyiflow-cli`，分支 `feature/agent-loop-graceful-shutdown`，基线 `bbcc92a`
- 后台真值：`../taiyiflow-dev`，分支 `feature/agent-loop-graceful-shutdown`，HEAD `592f5db65e`，源码根 `src/backend/base/taiyiflow/`
- 桌面参照：`../taiyiflow-electron`，HEAD `cbd33ce6`

## 1. 范围

已拍板的两项：

- **A1**：撤回 worker 的 `task.todo.v1`、`notification.v1` 能力声明。声明即接单，CLI 未实现前不得声明。
- **B1（D2）**：运行请求体的 `client_type` 改回后台合法值，协同主体身份改由 `principal_id` 表达，并补上携带逻辑。
- **C（D3）**：后台对接入凭证的 REST 白名单放行 `/agents/upload/`。上传是执行任务的通用能力，任何形态都不应 403。白名单内其余范围外接口按 D3 的 A 项处理：本计划不修，只在联调验收里逐项记录。
- **去掉智能体机器人（D4 的结论）**：CLI 不再承接智能体机器人（agentbot），协同主体只保留后台数字助理（assistant）。

不纳入本计划（检查报告里的其余项，另行安排）：

- `image_generation_enabed` 字段拼错（`internal/provider/taiyiflow/client.go:469`、`:1505`）
- `task.cancel` 未处理
- 工具挂起机制、暂停/终止受理事件提示、`tool_call_status` 展示
- 请求体其余字段、本地工具、通知接口等能力缺口

## 2. 已实证的现状

实施前逐条读码确认，行号对应上面三个基线。

**A1 相关**

1. `internal/runtime/collaboration_worker.go:955-959`：非 `cli` 客户端类型时追加声明 `"task.todo.v1", "notification.v1"`。
2. 后台按能力声明派发：`services/client/service.py:108`（任务类型 → 能力）、`:4000-4013`（广播投递前校验能力）。
3. 后台只看声明就投递通知并视为已送达：`services/client/service.py:3626-3634`。
4. CLI 的消息分发 `internal/runtime/collaboration_worker.go:326-398` 没有 `notification.*` 分支，也没有默认分支，通知被静默丢弃。
5. CLI 把所有任务类型都按对话子任务解析，缺 `prompt` / `flow_id` 即报参数错误：`internal/runtime/subtask_tools.go:323-335`。桌面端对待办走简单工具调用 `tool_name` / `arguments`：`src/stores/client-collab.js:1181-1191`、`:1753-1760`。
6. `agent_loop.resume_requested` 的投递只看 `agent_loop.resume.v1`（`services/client/service.py:3567`），与 `notification.v1` 无关，撤回声明不影响 AgentLoop 恢复。
7. 现有测试 `internal/runtime/collaboration_worker_principal_test.go:23-34`、`:50-54` 断言“协同主体带待办能力”，需随改动更正。

**B1 相关**

8. 后台运行请求模型 `client_type` 只允许 `web/device/cli/desktop/dialogue`：`schema/run.py:252`；CLI 子任务请求发 `assistant` / `agentbot`：`internal/runtime/subtask_tools.go:576`，取值来自 `internal/config/config.go:308-317`。
9. 后台 WebSocket 建连接受主体类型作为 `client_type`（`services/client/service.py:1789-1790`），所以能连上、跑任务被拒。
10. 后台按请求体 `principal_id` 解析执行主体并做归属校验：`processing/process.py:629-633`；缺省时解析为账号默认主体：`:634-647`。运行入口不会按凭证自动推导主体，`principal_id` 必须由请求体携带。
11. 凭证鉴权把 `current_user` 落在主体的 `principal_user_id`（`services/auth/utils.py:136`），与 `owner_user_id` 一致，所以携带 `principal_id` 能通过归属校验。数字助理不带 `principal_id` 时会落到其所有者的个人终端主体，归属记错；智能体机器人不带时由服务账号按 flow 推导，结果正确。
12. CLI 的 `PrincipalID` 只有写入点（`internal/runtime/collaboration_worker.go:934`），`provider.StreamRequest`（`internal/provider/provider.go:92-135`）和请求体结构（`internal/provider/taiyiflow/client.go:441-472`）都没有这个字段。
13. worker 的三条运行路径都汇到 `executeLocalSubtask`，请求体统一在 `internal/runtime/subtask_tools.go:561-585` 构造：协同任务（`collaboration_worker.go:493`）、定时任务提示词（`:606`）。
14. AgentLoop 恢复请求取自发起时保存的请求快照：`internal/agentloop/controller.go:114-134`（发起时保存）、`internal/agentloop/types.go:58-81`（恢复时还原）。发起请求带上 `principal_id` 后，恢复请求自动继承，无需在恢复路径单独补。
15. `client_type=cli` 的后台约束 CLI 已满足：要求 `taiyiflow-cli` 前缀 UA（`api/v1/endpoints.py:280-286`），CLI 默认 UA 符合；`docs/protocol.md:55` 也写明“CLI 固定 `cli`”。

**C 相关（后台 `taiyiflow-dev`）**

16. 接入凭证的 REST 路径白名单在 `services/auth/utils.py:67-76`，校验在 `:111-123`，范围外直接 403（“接入凭证仅可用于执行协同任务，无权调用该接口”）。`/agents/upload/` 不在白名单内。
17. 上传路由 `api/v1/agent_file.py:73`（`POST /agents/upload/{flow_id_or_name}`）。放行白名单后，端点内的应用访问校验（`:88-94`）与运行入口是同一条（`api/v1/endpoints.py:736-741`）：headless 能跑任务，就能过这道校验。
18. 现有白名单测试 `src/backend/base/tests/test_principal_credential_auth.py:120-133`（放行清单）与 `:136-154`（拒绝清单）。

## 3. 设计

### 3.0 放行上传（C）

`PRINCIPAL_CREDENTIAL_ALLOWED_PREFIXES` 增加 `"/agents/upload/"`。同一前缀下的分片上传路由（`api/v1/chunked_upload.py`）一并放行，端点内既有校验不变。不动的部分：拒绝清单（`/run/tool-calls/`、`/tool-results` 后缀）与 `/config` 精确放行。

### 3.1 能力声明（A1）

删除“非 cli 时追加声明”的分支，三种客户端类型统一只声明 `task.remote_task.v1`、`task.dialogue_subtask.v1`、`agent_loop.resume.v1`。WS 连接串的 `client_type` 仍取 `EffectiveClientType()`，不动。

保留一行注释说明不声明的原因：后台按声明派发，待办需按简单工具调用执行、通知需回执，CLI 未实现前声明即吞单。

### 3.2 运行请求携带主体（B1）

- `provider.StreamRequest` 新增 `PrincipalID string`。
- 请求体结构新增 `PrincipalID string`，JSON 名 `principal_id`，空值省略。
- `buildStreamRequestBody` 取去空白后的值填入，SSE 与 WebSocket 两条链路共用。
- `executeLocalSubtask` 构造请求时：
  - `ClientType` 固定 `provider.ClientTypeCLI`（人工终端本就是 `cli`，协同主体不再发主体类型）。
  - `PrincipalID` 取 `config.PrincipalID`。该字段只在凭证建连并由 `connection.ready` 回填后非空，人工终端与 TUI 内的 `run_subtask` 不带。

设计约定（如需调整请提出）：

- `connection.ready` 未下发 `principal_id` 时仍照常执行任务，不拦截。此时归属回落到账号默认主体，与修复前一致；拦截会让任务在后台没有任何提示地失败。
- 修复前保存的恢复快照没有 `principal_id`，恢复时按快照原样发，不用当前配置补。只影响升级瞬间的存量恢复，新发起的请求都会带。

### 3.3 不承接智能体机器人（D4）

智能体机器人的账号是服务账号，经融合网关时 `Authorization` 被网关凭证占用，接入凭证只能走独立头 `X-Taiyi-Principal-Credential`；CLI 没有网关凭证来源，这条通道未打通（网关凭证来源的 A/B/C 方案见 D4，均不采纳）。

- 删除 `provider.ClientTypeAgentBot` 常量；`EffectiveClientType` 只识别 `assistant`，`agentbot` 与其他非法值一样回落 `cli`。
- `IsPrincipalCredential` 收紧为「`assistant` + `tyac-` 令牌」。
- worker 入口对 `client_type=agentbot` 直接报错退出，不做身份探测、不建连。否则会回落成人工终端，在后续鉴权处报出难以理解的信息。
- 后台不动：智能体机器人仍可由其他运行端承接。

## 4. 实施步骤

### 阶段 1：撤回能力声明（A1）——已完成

1. `internal/runtime/collaboration_worker.go:955-959`：删除追加声明的分支与不再使用的 `clientType` 变量，补原因注释。
2. `internal/runtime/collaboration_worker_principal_test.go`：把“协同主体带待办能力”的断言改为“三种客户端类型均不带 `task.todo.v1`、`notification.v1`”，同步 `:23` 的注释。

### 阶段 2：运行请求携带主体（B1）——已完成

1. `internal/provider/provider.go`：`StreamRequest` 新增 `PrincipalID string`。
2. `internal/provider/taiyiflow/client.go`：请求体结构新增 `principal_id` 字段；`buildStreamRequestBody` 填值。
3. `internal/runtime/subtask_tools.go:576`：`ClientType` 固定 `cli`，新增 `PrincipalID`。
4. `internal/config/config.go:173` 的注释“运行请求需要携带”在修复后成立，不改。

### 阶段 3：后台放行上传（C，在 `taiyiflow-dev`）——已完成

1. `src/backend/base/taiyiflow/services/auth/utils.py:67-74`：`PRINCIPAL_CREDENTIAL_ALLOWED_PREFIXES` 增加 `"/agents/upload/"`。
2. `src/backend/base/tests/test_principal_credential_auth.py:120-130`：放行清单参数增加 `/api/v1/agents/upload/flow-1` 与分片上传 `/api/v1/agents/upload/flow-1/chunked`。
3. 后台只改这两处，不提交；是否提交由用户决定。

### 阶段 4：测试——已完成

现有缺口与补法：

| 位置 | 缺口 | 补法 |
| --- | --- | --- |
| `internal/provider/taiyiflow/agent_loop_test.go`（`TestStreamRequestExecutionFields`） | 未断言 `principal_id` | 设值时请求体含 `principal_id`；空值时序列化结果不含该键；`ClientType` 为空时回落 `cli` |
| `internal/runtime/subtask_tools_test.go`（`subtaskProviderStub`） | 未覆盖 `executeLocalSubtask` 的请求体 | 用桩捕获 `StreamRequest`：凭证配置回填主体后 `PrincipalID` 等于配置值且 `ClientType` 为 `cli`；人工终端 `PrincipalID` 为空 |
| `internal/agentloop` | 没有 `ResumeRequest()` 的测试 | 发起请求带 `PrincipalID`，经 `RecordPendingStartRequest` 后 `ResumeRequest()` 仍保留 |

桩须复刻生产语义：配置用真实的 `ClientType=assistant` + `tyac-` 令牌并走 `recordPrincipalID` 回填，不手工拼 `PrincipalID`。

### 阶段 5：去掉智能体机器人（D4）——已完成

1. `internal/provider/provider.go`：删除 `ClientTypeAgentBot`。
2. `internal/config/config.go`：`EffectiveClientType` 去掉 agentbot 分支，`IsPrincipalCredential` 收紧为 assistant。
3. `cmd/worker.go`：加载配置后拦截 `client_type=agentbot`。
4. 测试：`internal/config/config_client_type_test.go`、`internal/runtime/collaboration_worker_principal_test.go` 去掉 agentbot 用例；新增 `cmd/worker_test.go` 覆盖入口拒绝。

## 5. 验证

自动验证（每阶段结束都跑）：

```bash
export PATH=$PATH:/usr/local/go/bin
go build ./... && go vet ./... && go test ./...
```

后台（阶段 3 结束后）：

```bash
cd ../taiyiflow-dev/src/backend/base && uv run pytest tests/test_principal_credential_auth.py
```

联调验收（需真实后台与已签发凭证，本计划不替代）：

1. 数字助理凭证启动 `worker`：建连成功，WS 连接串 `client_type=assistant`，`capabilities` 不含 `task.todo.v1`、`notification.v1`。
2. 向该助理派发 `dialogue_subtask`：任务跑通，后台该 run 的执行主体是该数字助理，不是所有者的个人终端主体。
3. 向该助理派发待办：后台不投递到 CLI worker（保持待投递，直到有声明该能力的端上线或过期），CLI 不再报“缺少 prompt”。
4. 人工终端（无凭证）行为不变：请求体 `client_type=cli`、无 `principal_id`。
5. 任务运行中触发一次网络冻结恢复：恢复请求体仍带 `principal_id`。
6. 数字助理凭证下让模型调用一次带文件上传的工具：上传返回 201，不再 403。
7. 白名单内其余范围外接口（见 D3 的 A 项清单）：逐项触发并记录实际是否 403、对任务的影响，形成清单交用户决定是否放宽。

## 6. 决策点

- **D1（已拍板 A1）**：撤回 `task.todo.v1`、`notification.v1` 声明，不补实现。
- **D2（已拍板 B1）**：请求体 `client_type` 用合法值 `cli`，主体身份由 `principal_id` 表达并在 CLI 侧携带。
- **D3（已拍板）凭证 REST 白名单**：调研中发现后台对接入凭证的 REST 路径有白名单，范围外直接 403（证据见现状 16）。
  - 结论一：`/agents/upload/` 必须放行，本计划实施（阶段 3）。
  - 结论二：按 A 处理，其余范围外接口本计划不修，只在联调验收里逐项记录哪些实际被 403 及对任务的影响，是否放宽由用户另行决定。范围外接口清单：
  - `GET/POST /agents/mcp/servers*`：模型调用 `mcp_*` 管理工具时
  - `/agents/client/schedules*`：模型调用 `schedule_*` 工具时
  - `/agents/memory-consolidations*`：触发记忆整理时
  - `/agents/skills*`、`/agents/knowledge/bases`、`/agents/client/online-desktops`：对应工具或能力探测时
  - `GET /session_id`：任务缺 `child_session_id` 时的兜底（`internal/runtime/subtask_tools.go:512`）
- **D4（已拍板）经网关的鉴权通道**：CLI 只往 `Authorization` 放一个令牌（`internal/provider/taiyiflow/client.go:2569-2578`、协同 WS 同理），而 `Authorization: Bearer tyac-…` 只在请求不带网关身份头时才被后台接受（后台 `services/auth/utils.py:103-110`），所以智能体机器人经融合网关跑不通。网关对非 JWT 的 Bearer 如何处理、是否透传 `X-Taiyi-*` 头，两个仓库内无法证实。备选：
  - A：机器人用自己应用的网关令牌自签 JWT 放 `Authorization`，接入凭证放独立头。需平台侧随凭证签发应用令牌与私钥，CLI 增加自签实现。
  - B：网关对带接入凭证的请求免 JWT 透传。需改网关，不在两个仓库内。
  - C：本期只支持直连后台。
  - 结论：都不采纳，改为 CLI 不承接智能体机器人（见第 1 节 D4 范围项）。

## 7. 风险

- 撤回声明后，发给 CLI worker 的待办不再被接走，会保持待投递直到过期。这是 A1 的预期代价。
- 撤回声明只对新连接生效，已连接的 worker 要重连后才生效。
- 放行 `/agents/upload/` 后，上传端点内没有针对服务账号的拒绝，身份取凭证对应的账号（数字助理为其所有者本人）。应用访问校验（`api/v1/agent_file.py:88-94`）与运行入口是同一条查询：任务能跑起来，上传就能过。此处原记「会话归属人类用户会被 400」有误：会话查询按归属人过滤（后台 `services/database/models/session/crud.py:1131-1146`），别人的会话查不到，校验直接跳过。
- D3 清单里的接口（`mcp_*`、`schedule_*`、记忆整理等）在 headless 下被 403 的问题本计划不解决，只取证。

## 8. 实施记录（2026-12-06）

改动文件（均未提交）：

- CLI `internal/runtime/collaboration_worker.go`：删除待办/通知能力声明，补原因注释。
- CLI `internal/runtime/collaboration_worker_principal_test.go`：断言改为任何客户端类型都不声明这两项能力。
- CLI `internal/provider/provider.go`：`StreamRequest` 新增 `PrincipalID`。
- CLI `internal/provider/taiyiflow/client.go`：请求体新增 `principal_id`，`buildStreamRequestBody` 填值。
- CLI `internal/runtime/subtask_tools.go`：运行请求 `ClientType` 固定 `cli`，携带 `PrincipalID`。
- CLI `internal/runtime/subtask_tools_test.go`：新增 `TestExecuteClientCollaborationTaskStreamRequestCarriesPrincipalID`（人工终端不带、凭证回填后携带）。
- CLI `internal/provider/taiyiflow/agent_loop_test.go`：新增 `TestStreamRequestPrincipalIDAndClientType`，空值省略清单加入 `principal_id`。
- CLI `internal/agentloop/store_test.go`：新增 `TestResumeRequestKeepsPrincipalIDFromStartSnapshot`（跨重启保留、旧快照无该字段照常还原）。
- 后台 `src/backend/base/taiyiflow/services/auth/utils.py`：白名单增加 `/agents/upload/`。
- 后台 `src/backend/base/tests/test_principal_credential_auth.py`：放行清单增加上传与分片上传两条。

阶段 5（D4，去掉智能体机器人）追加：

- CLI `cmd/worker.go`：加载配置后拦截 `client_type=agentbot`。
- CLI `cmd/worker_test.go`：新增入口拒绝用例。
- CLI `internal/config/config.go`：`EffectiveClientType` 去掉 agentbot，`IsPrincipalCredential` 收紧。
- CLI `internal/config/config_client_type_test.go`：agentbot 改为回落 `cli`、不视为接入凭证。
- CLI `internal/provider/provider.go`：删除 `ClientTypeAgentBot`。
- CLI `internal/runtime/collaboration_worker_principal_test.go`：去掉 agentbot 用例。

与计划的差异：无。

自动验证结果：

- CLI：`go build ./...`、`go vet ./...`、`go test ./... -count=1` 全部通过。
- 后台：`tests/test_principal_credential_auth.py` 37 条通过；`tests/unit` 下涉及接入凭证的三个单测文件 168 条通过。

- 阶段 5 结束后重跑了 `go build ./...`、`go vet` 与 `cmd`、`internal/config`、`internal/provider`、`internal/runtime`、`internal/agentloop` 的测试，全部通过；阶段 5 之后未重跑其余包。

未做：第 5 节联调验收（需真实后台与已签发凭证）。
