package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	goruntime "runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"

	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/buildinfo"
	internalconfig "snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/config"
	"snz1.cn/gitrepo/dp/ai/taiyi/taiyiflow-cli/internal/provider"
)

const (
	collaborationMessageType                  = "collaboration"
	collaborationEventConnectionReady         = "connection.ready"
	collaborationEventConnectionError         = "connection.error"
	collaborationEventConnectionKicked        = "connection.kicked"
	collaborationEventConnectionPing          = "connection.ping"
	collaborationEventConnectionPong          = "connection.pong"
	collaborationEventTaskDispatch            = "task.dispatch"
	collaborationEventTaskAck                 = "task.ack"
	collaborationEventTaskStatus              = "task.status"
	collaborationEventTaskResult              = "task.result"
	collaborationEventTaskError               = "task.error"
	collaborationEventTasksFetchRecent        = "tasks.fetch_recent"
	collaborationEventTasksRecent             = "tasks.recent"
	collaborationEventScheduleTaskDispatch    = "schedule_task.dispatch"
	defaultWorkerRequestTimeout               = 5 * time.Minute
	defaultWorkerReconnectDelay               = 3 * time.Second
	defaultWorkerPingInterval                 = 45 * time.Second
	defaultWorkerRecentTaskLimit              = 20
	defaultWorkerMaxConcurrency               = 4
	collaborationWorkerExecutor               = "client_websocket_worker"
	collaborationWorkerFallbackTransport      = "http_update_fallback"
	collaborationWorkerRecoveryStatusPending  = "pending"
	collaborationWorkerRecoveryStatusDispatch = "dispatched"

	// 定时任务 HTTP 回退回报重试参数（参考协同任务状态更新的重试策略）
	scheduleReportFallbackMaxRetries    = 2
	scheduleReportFallbackBaseDelay     = 1 * time.Second
	scheduleReportFallbackBackoffFactor = 2
)

// errWorkerKicked 是哨兵错误，表示协同驻留进程被管理员踢下线，禁止自动重连。
var errWorkerKicked = errors.New("被管理员踢下线，停止重连")

// workerLicenseTerminalLimitError 表示平台全局在线终端数已达授权上限
// （error_code=license_terminal_limit）。这是容量类拒绝而非故障：
// 不退出进程，改用慢速重连等待其他终端下线释放名额。
type workerLicenseTerminalLimitError struct {
	message string
}

func (e *workerLicenseTerminalLimitError) Error() string {
	return e.message
}

// licenseTerminalLimitReconnectDelay 终端数超限时的慢速重连间隔下限。
const licenseTerminalLimitReconnectDelay = 60 * time.Second

type CollaborationWorkerOptions struct {
	RecentTaskLimit int
	MaxConcurrency  int
	ReconnectDelay  time.Duration
	PingInterval    time.Duration
	Logf            func(format string, args ...any)
}

type collaborationEnvelope struct {
	Type    string          `json:"type"`
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
}

type collaborationDispatchPayload struct {
	TaskID          string         `json:"task_id"`
	TaskKind        string         `json:"task_kind"`
	DeliveryPolicy  string         `json:"delivery_policy"`
	SourceSessionID string         `json:"source_session_id"`
	SourceRunID     string         `json:"source_run_id"`
	SourceMessageID string         `json:"source_message_id"`
	ChildSessionID  string         `json:"child_session_id"`
	ChildRunID      string         `json:"child_run_id"`
	TargetClientID  string         `json:"target_client_id"`
	TargetDeviceID  string         `json:"target_device_id"`
	Command         map[string]any `json:"command"`
}

type collaborationRecentTasksPayload struct {
	Tasks []collaborationTaskSnapshot `json:"tasks"`
}

type collaborationTaskSnapshot struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
}

// scheduleTaskDispatchPayload 定时任务下发的负载结构。
// request_mode 为 command 时 prompt 即为要执行的命令；
// request_mode 为 agent/ask/plan 时 prompt 为提示词。
type scheduleTaskDispatchPayload struct {
	ScheduleID       string         `json:"schedule_id"`
	RunRecordID      string         `json:"run_record_id"`
	Name             string         `json:"name"`
	Prompt           string         `json:"prompt"`
	RequestMode      string         `json:"request_mode"`
	WorkingDirectory string         `json:"working_directory"`
	FlowID           string         `json:"flow_id"`
	SessionID        string         `json:"session_id"`
	GroupID          string         `json:"group_id"`
	TimeoutSeconds   int            `json:"timeout_seconds"`
	Metadata         map[string]any `json:"metadata"`
	AvailableSkills  []string       `json:"available_skills"`
	MCPClientServers map[string]any `json:"mcp_client_servers"`
}

type collaborationWorker struct {
	runtime        *ClientRuntime
	provider       provider.Provider
	config         *internalconfig.Config
	options        CollaborationWorkerOptions
	logf           func(format string, args ...any)
	semaphore      chan struct{}
	writeMu        sync.Mutex
	activeMu       sync.Mutex
	configMu       sync.Mutex
	activeTask     map[string]struct{}
	activeSchedule map[string]struct{}
	observability  *workerObservability
	agentLoop      *workerAgentLoopCoordinator
}

func (r *ClientRuntime) RunCollaborationWorker(
	ctx context.Context,
	providerClient provider.Provider,
	config *internalconfig.Config,
	options CollaborationWorkerOptions,
) error {
	if providerClient == nil {
		return fmt.Errorf("协同驻留进程需要可用的服务提供方")
	}
	if config == nil {
		return fmt.Errorf("协同驻留进程缺少配置")
	}
	worker := newCollaborationWorker(r, providerClient, config, options)
	return worker.run(ctx)
}

func newCollaborationWorker(
	runtimeClient *ClientRuntime,
	providerClient provider.Provider,
	config *internalconfig.Config,
	options CollaborationWorkerOptions,
) *collaborationWorker {
	reconnectDelay := options.ReconnectDelay
	if reconnectDelay <= 0 {
		reconnectDelay = defaultWorkerReconnectDelay
	}
	pingInterval := options.PingInterval
	if pingInterval <= 0 {
		pingInterval = defaultWorkerPingInterval
	}
	recentLimit := options.RecentTaskLimit
	if recentLimit <= 0 {
		recentLimit = defaultWorkerRecentTaskLimit
	}
	maxConcurrency := options.MaxConcurrency
	if maxConcurrency <= 0 {
		maxConcurrency = defaultWorkerMaxConcurrency
	}
	clonedRuntime := runtimeClient.cloneRuntime()
	clonedRuntime.SetInteractivePromptsEnabled(false)
	clonedRuntime.SetStreamEventLogsEnabled(false)
	logf := options.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &collaborationWorker{
		runtime:  clonedRuntime,
		provider: providerClient,
		config:   config,
		options: CollaborationWorkerOptions{
			RecentTaskLimit: recentLimit,
			MaxConcurrency:  maxConcurrency,
			ReconnectDelay:  reconnectDelay,
			PingInterval:    pingInterval,
			Logf:            logf,
		},
		logf:           logf,
		semaphore:      make(chan struct{}, maxConcurrency),
		activeTask:     map[string]struct{}{},
		activeSchedule: map[string]struct{}{},
		observability:  newWorkerObservability(logf),
		agentLoop:      newWorkerAgentLoopCoordinator(clonedRuntime, providerClient, logf),
	}
}

func (w *collaborationWorker) run(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := w.runConnection(ctx)
		reconnectDelay := w.options.ReconnectDelay
		if err == nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if errors.Is(err, errWorkerKicked) {
			// 被管理员踢下线，禁止自动重连，直接退出。
			w.logf("协同驻留进程被踢下线，停止重连")
			return err
		} else {
			var limitErr *workerLicenseTerminalLimitError
			if errors.As(err, &limitErr) {
				// 平台在线终端数达授权上限：慢速重连等待名额释放，不退出进程。
				if reconnectDelay < licenseTerminalLimitReconnectDelay {
					reconnectDelay = licenseTerminalLimitReconnectDelay
				}
				w.logf("协同驻留进程被授权终端数上限拒绝: %v，%s 后重试", err, reconnectDelay)
			} else {
				w.logf("协同驻留进程连接中断: %v", err)
			}
		}
		// 修复：使用 NewTimer 替代 time.After，避免 ctx 先触发时定时器泄漏
		reconnectTimer := time.NewTimer(reconnectDelay)
		select {
		case <-ctx.Done():
			reconnectTimer.Stop()
			return ctx.Err()
		case <-reconnectTimer.C:
		}
	}
}

func (w *collaborationWorker) runConnection(ctx context.Context) error {
	config := w.currentConfig()
	wsURL, err := buildCollaborationWorkerWebSocketURL(config)
	if err != nil {
		return err
	}
	headers := http.Header{}
	if token := strings.TrimSpace(config.AccessToken); token != "" {
		headers.Set("Authorization", "Bearer "+token)
	}
	dialer := ws.Dialer{Header: ws.HandshakeHeaderHTTP(headers)}
	conn, br, _, err := dialer.Dial(ctx, wsURL)
	if err != nil {
		return fmt.Errorf("连接协同长连接失败: %w", err)
	}
	defer conn.Close()
	// 服务端若紧跟握手就发来消息，这些字节已被拨号器读入 br；直接读 conn 会丢掉首帧（表现为 EOF 或残缺帧）。
	var source io.ReadWriter = conn
	if br != nil {
		source = bufferedConn{Reader: br, Writer: conn}
	}
	stopInterruptRead := interruptCollaborationWorkerConnectionOnCancel(ctx, conn)
	defer stopInterruptRead()
	w.logf("协同客户端已连接: 客户端标识=%s 设备标识=%s", strings.TrimSpace(config.ClientID), strings.TrimSpace(config.DeviceID))

	var pingCancel context.CancelFunc
	defer func() {
		if pingCancel != nil {
			pingCancel()
		}
	}()

	for {
		payload, opCode, readErr := wsutil.ReadServerData(source)
		if readErr != nil {
			return readErr
		}
		if opCode != ws.OpText {
			continue
		}
		startPing, handleErr := w.handleServerEnvelope(ctx, conn, payload)
		if handleErr != nil {
			return handleErr
		}
		if startPing && pingCancel == nil {
			pingCtx, cancel := context.WithCancel(ctx)
			pingCancel = cancel
			go w.pingLoop(pingCtx, conn)
		}
	}
}

// bufferedConn 让读操作经过拨号器返回的缓冲读取器（其中可能已含握手后紧跟的首帧），
// 写操作（如回复 pong）仍走底层连接。
type bufferedConn struct {
	io.Reader
	io.Writer
}

func interruptCollaborationWorkerConnectionOnCancel(ctx context.Context, conn net.Conn) func() {
	if ctx == nil || conn == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	return func() {
		close(done)
	}
}

func (w *collaborationWorker) handleServerEnvelope(ctx context.Context, conn net.Conn, raw []byte) (bool, error) {
	var envelope collaborationEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		// P2⑧ 修复：顶层 envelope 解析失败仅记录日志并跳过，不断开连接。
		// 服务端偶发编码错误不应触发 worker 重连。
		w.logf("解析协同长连接消息失败，跳过: %v", err)
		return false, nil
	}
	if strings.TrimSpace(envelope.Type) != collaborationMessageType {
		return false, nil
	}
	startPing := false
	switch strings.TrimSpace(envelope.Event) {
	case collaborationEventConnectionReady:
		startPing = true
		w.recordPrincipalID(envelope.Payload)
		w.startAgentLoopDiscovery(ctx)
		if err := w.sendEnvelope(conn, collaborationEventTasksFetchRecent, map[string]any{"limit": w.options.RecentTaskLimit}); err != nil {
			return false, err
		}
	case collaborationEventConnectionError:
		message := "服务端返回连接错误"
		errorCode := ""
		if len(envelope.Payload) > 0 {
			var payload map[string]any
			if err := json.Unmarshal(envelope.Payload, &payload); err == nil {
				message = firstNonEmptySubtask(strings.TrimSpace(stringValue(payload["message"])), message)
				errorCode = strings.TrimSpace(stringValue(payload["error_code"]))
			}
		}
		if provider.IsLicenseTerminalLimitCode(errorCode) {
			return false, &workerLicenseTerminalLimitError{message: message}
		}
		return false, fmt.Errorf("%s", message)
	case collaborationEventConnectionKicked:
		// 被管理员踢下线：记录原因并返回哨兵错误，禁止自动重连。
		reason := "未知原因"
		if len(envelope.Payload) > 0 {
			var payload map[string]any
			if err := json.Unmarshal(envelope.Payload, &payload); err == nil {
				reason = firstNonEmptySubtask(strings.TrimSpace(stringValue(payload["reason"])), reason)
			}
		}
		w.logf("被管理员踢下线: %s", reason)
		return false, errWorkerKicked
	case collaborationEventConnectionPing:
		if err := w.sendEnvelope(conn, collaborationEventConnectionPong, map[string]any{}); err != nil {
			return false, err
		}
	case collaborationEventConnectionPong:
		return false, nil
	case collaborationEventTaskDispatch:
		var payload collaborationDispatchPayload
		if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
			return false, fmt.Errorf("解析任务下发事件失败: %w", err)
		}
		w.scheduleTask(ctx, conn, w.buildTaskFromDispatch(payload))
	case collaborationEventTasksRecent:
		var payload collaborationRecentTasksPayload
		if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
			return false, fmt.Errorf("解析最近任务事件失败: %w", err)
		}
		for _, taskSnapshot := range payload.Tasks {
			// P2⑦ 修复：将 HTTP 拉取逻辑放入独立 goroutine，避免阻塞 WebSocket 读循环
			go w.loadAndScheduleTask(ctx, conn, taskSnapshot)
		}
	case collaborationEventScheduleTaskDispatch:
		var payload scheduleTaskDispatchPayload
		if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
			return false, fmt.Errorf("解析定时任务下发事件失败: %w", err)
		}
		go w.executeScheduleTask(ctx, conn, payload)
	case collaborationEventAgentLoopResumeRequested:
		var payload agentLoopResumeNotification
		if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
			return false, fmt.Errorf("解析 AgentLoop 恢复通知失败: %w", err)
		}
		w.scheduleAgentLoopNotification(ctx, conn, payload)
	case collaborationEventAgentLoopCheckpointState:
		var payload agentLoopResumeNotification
		if err := json.Unmarshal(envelope.Payload, &payload); err != nil {
			return false, fmt.Errorf("解析 AgentLoop 检查点状态失败: %w", err)
		}
		w.recordAgentLoopCheckpointState(payload)
	}
	return startPing, nil
}

func (w *collaborationWorker) pingLoop(ctx context.Context, conn net.Conn) {
	ticker := time.NewTicker(w.options.PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.sendEnvelope(conn, collaborationEventConnectionPing, map[string]any{}); err != nil {
				w.logf("协同驻留进程心跳发送失败: %v", err)
				return
			}
		}
	}
}

func (w *collaborationWorker) buildTaskFromDispatch(payload collaborationDispatchPayload) *provider.ClientCollaborationTask {
	return &provider.ClientCollaborationTask{
		ID:              strings.TrimSpace(payload.TaskID),
		TargetClientID:  strings.TrimSpace(payload.TargetClientID),
		TargetDeviceID:  strings.TrimSpace(payload.TargetDeviceID),
		SourceSessionID: strings.TrimSpace(payload.SourceSessionID),
		SourceRunID:     strings.TrimSpace(payload.SourceRunID),
		SourceMessageID: strings.TrimSpace(payload.SourceMessageID),
		ChildSessionID:  strings.TrimSpace(payload.ChildSessionID),
		ChildRunID:      strings.TrimSpace(payload.ChildRunID),
		TaskKind:        strings.TrimSpace(payload.TaskKind),
		DeliveryPolicy:  strings.TrimSpace(payload.DeliveryPolicy),
		Status:          collaborationWorkerRecoveryStatusDispatch,
		CommandPayload:  payload.Command,
	}
}

func (w *collaborationWorker) loadAndScheduleTask(ctx context.Context, conn net.Conn, snapshot collaborationTaskSnapshot) {
	status := strings.TrimSpace(snapshot.Status)
	if status != collaborationWorkerRecoveryStatusPending && status != collaborationWorkerRecoveryStatusDispatch {
		return
	}
	taskID := strings.TrimSpace(snapshot.TaskID)
	if taskID == "" {
		return
	}
	task, err := w.provider.GetClientCollaboration(ctx, taskID)
	if err != nil {
		w.logf("拉取最近协同任务失败: task_id=%s err=%v", taskID, err)
		return
	}
	w.scheduleTask(ctx, conn, task)
}

func (w *collaborationWorker) scheduleTask(ctx context.Context, conn net.Conn, task *provider.ClientCollaborationTask) {
	if task == nil || strings.TrimSpace(task.ID) == "" {
		return
	}
	if !w.matchesCurrentClient(task) {
		return
	}
	if !w.activateTask(task.ID) {
		return
	}
	go w.executeTask(ctx, conn, task)
}

func (w *collaborationWorker) executeTask(ctx context.Context, conn net.Conn, task *provider.ClientCollaborationTask) {
	defer w.deactivateTask(task.ID)
	if err := w.sendEnvelope(conn, collaborationEventTaskAck, map[string]any{"task_id": task.ID}); err != nil {
		w.logf("发送协同任务确认回执失败: task_id=%s err=%v", task.ID, err)
	}
	select {
	case <-ctx.Done():
		return
	case w.semaphore <- struct{}{}:
	}
	defer func() {
		<-w.semaphore
	}()
	if err := w.sendEnvelope(conn, collaborationEventTaskStatus, map[string]any{
		"task_id":  task.ID,
		"status":   "running",
		"executor": collaborationWorkerExecutor,
	}); err != nil {
		w.logf("发送协同任务运行中状态失败: task_id=%s err=%v", task.ID, err)
	}

	execRuntime := w.runtime.cloneRuntime()
	execConfig := w.currentConfig()
	request, err := execRuntime.parseSubtaskExecutionRequestFromTask(ctx, w.provider, execConfig, task)
	if err != nil {
		w.reportTaskFailure(ctx, conn, task.ID, err.Error())
		return
	}
	executionResult, execErr := execRuntime.executeLocalSubtask(ctx, w.provider, execConfig, request)
	if execErr != nil {
		// 执行失败时，将已收集的部分内容一并写回服务端，避免丢失。
		w.reportTaskFailureWithResult(ctx, conn, task.ID, execErr.Error(), request, executionResult)
		return
	}
	w.reportTaskSuccess(ctx, conn, task.ID, buildSubtaskResultPayload(request, executionResult))
}

// executeScheduleTask 执行定时任务。
// 使用信号量控制并发，与协同任务共享并发配额。
// 通过 activeSchedule 以 run_record_id 为键做幂等去重，防止断线重连后重复执行。
func (w *collaborationWorker) executeScheduleTask(ctx context.Context, conn net.Conn, payload scheduleTaskDispatchPayload) {
	scheduleID := strings.TrimSpace(payload.ScheduleID)
	runRecordID := strings.TrimSpace(payload.RunRecordID)
	if scheduleID == "" || runRecordID == "" {
		w.logf("定时任务下发缺少 schedule_id 或 run_record_id，忽略")
		return
	}

	// 幂等去重：同一 run_record_id 只执行一次
	if !w.activateSchedule(runRecordID) {
		w.logf("定时任务已在执行中，跳过重复调度: run_record_id=%s", runRecordID)
		return
	}
	defer w.deactivateSchedule(runRecordID)

	// panic 兜底：协程内任何 panic 都回报 task.error，避免 worker 进程崩溃且后端记录停留在 pending。
	// defer 为 LIFO，本 recover 先于上面的 deactivateSchedule 执行，recover 后仍会清理幂等键。
	defer func() {
		if r := recover(); r != nil {
			stack := debug.Stack()
			w.reportScheduleTaskPanic(payload, r, stack)
		}
	}()

	w.logf("收到定时任务: name=%s schedule_id=%s", payload.Name, scheduleID)
	w.observability.logTaskReceived("schedule", scheduleID, payload.Name)

	// 发送 ack
	if err := w.sendEnvelope(conn, collaborationEventTaskAck, map[string]any{
		"schedule_id":   scheduleID,
		"run_record_id": runRecordID,
		"task_type":     "schedule",
	}); err != nil {
		w.logf("发送定时任务确认回执失败: schedule_id=%s err=%v", scheduleID, err)
	}

	// 获取并发信号量（阻塞等待）
	select {
	case <-ctx.Done():
		// 等信号量期间连接中断或进程退出：任务未执行，用独立上下文回报一次失败，
		// 避免后端 run record 停留在 pending/running。
		w.reportScheduleRunFallback(ctx, payload, provider.ScheduleRunReportRequest{
			Status:       "failed",
			ErrorMessage: "客户端连接中断或退出，任务未执行",
		})
		return
	case w.semaphore <- struct{}{}:
	}
	defer func() { <-w.semaphore }()

	// 发送 running 状态
	if err := w.sendEnvelope(conn, collaborationEventTaskStatus, map[string]any{
		"schedule_id":   scheduleID,
		"run_record_id": runRecordID,
		"status":        "running",
		"task_type":     "schedule",
	}); err != nil {
		w.logf("发送定时任务运行中状态失败: schedule_id=%s err=%v", scheduleID, err)
	}

	// 记录执行开始时间
	startedAt := executionStartTime()
	execRecord := workerExecutionRecord{
		ID:          runRecordID,
		TaskType:    "schedule",
		ScheduleID:  scheduleID,
		RunRecordID: runRecordID,
		Name:        payload.Name,
		RequestMode: payload.RequestMode,
		WorkingDir:  payload.WorkingDirectory,
	}

	// 按 request_mode 路由：command 执行命令，其余作为提示词执行
	var execErr error
	if strings.EqualFold(strings.TrimSpace(payload.RequestMode), "command") {
		execErr = w.executeScheduleShellTask(ctx, conn, payload, payload.Prompt)
	} else {
		execErr = w.executeSchedulePromptTask(ctx, conn, payload)
	}

	// 记录执行结果
	w.observability.finishExecution(startedAt, "schedule", execRecord, execErr)
}

// executeSchedulePromptTask 执行提示词类型定时任务（request_mode 为 agent/ask/plan）。
// 通过 CLI 的子任务执行机制运行。返回执行错误（用于可观测性记录）。
func (w *collaborationWorker) executeSchedulePromptTask(ctx context.Context, conn net.Conn, payload scheduleTaskDispatchPayload) error {
	execRuntime := w.runtime.cloneRuntime()
	execConfig := w.currentConfig()

	// 构造子任务执行请求
	// BUG-2 修复：传递 SessionID 和 TimeoutSeconds，避免定时任务执行时上下文丢失。
	request := subtaskExecutionRequest{
		Prompt:           payload.Prompt,
		RequestMode:      firstNonEmptySubtask(strings.TrimSpace(payload.RequestMode), "agent"),
		WorkingDirectory: strings.TrimSpace(payload.WorkingDirectory),
		FlowID:           strings.TrimSpace(payload.FlowID),
		ChildSessionID:   strings.TrimSpace(payload.SessionID),
		TimeoutSeconds:   payload.TimeoutSeconds,
	}

	executionResult, execErr := execRuntime.executeLocalSubtask(ctx, w.provider, execConfig, request)
	if execErr != nil {
		w.reportScheduleTaskError(ctx, conn, payload, execErr.Error())
		return execErr
	}
	w.reportScheduleTaskSuccess(ctx, conn, payload, buildSubtaskResultPayload(request, executionResult))
	return nil
}

// executeScheduleShellTask 执行命令类型定时任务（request_mode 为 command）。
// prompt 字段即为要执行的命令，通过本地 shell 执行。返回执行错误（用于可观测性记录）。
// RISK-1 修复：增加审计日志，记录命令执行行为，便于事后追溯。
func (w *collaborationWorker) executeScheduleShellTask(ctx context.Context, conn net.Conn, payload scheduleTaskDispatchPayload, command string) error {
	if strings.TrimSpace(command) == "" {
		err := fmt.Errorf("command 模式任务的 prompt（命令）不能为空")
		w.reportScheduleTaskError(ctx, conn, payload, err.Error())
		return err
	}

	// 审计日志：记录即将执行的命令内容
	w.observability.logEvent("schedule.shell_audit", map[string]any{
		"schedule_id":   payload.ScheduleID,
		"run_record_id": payload.RunRecordID,
		"name":          payload.Name,
		"command":       command,
		"working_dir":   payload.WorkingDirectory,
	})

	timeout := time.Duration(payload.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 通过 runtime 的 ExecuteShellCommand 执行。
	// Worker 场景下定时任务为预授权执行，显式将审批模式置空以绕过交互确认，
	// 避免 InteractivePromptsEnabled=false 时 command 任务被阻塞或静默失败。
	execRuntime := w.runtime.cloneRuntime()
	execConfig := w.currentConfig()
	execConfig.ApprovalMode = ""
	result, err := execRuntime.ExecuteShellCommand(execCtx, execConfig, command)
	if err != nil {
		w.reportScheduleTaskError(ctx, conn, payload, err.Error())
		return err
	}
	w.reportScheduleTaskSuccess(ctx, conn, payload, map[string]any{
		"output":    result,
		"exit_code": 0,
	})
	return nil
}

// reportScheduleTaskPanic 在 executeScheduleTask 协程 panic 后回报任务失败。
// panic 场景下 WebSocket 连接状态不可信，直接走 HTTP 回退回报，避免后端记录停留。
func (w *collaborationWorker) reportScheduleTaskPanic(payload scheduleTaskDispatchPayload, r any, stack []byte) {
	errorMessage := firstNonEmptySubtask(
		strings.TrimSpace(fmt.Sprintf("定时任务执行发生 panic: %v", r)),
		"定时任务执行发生未知 panic",
	)
	w.logf("定时任务执行 panic: name=%s schedule_id=%s err=%s\n%s", payload.Name, payload.ScheduleID, errorMessage, stack)
	w.reportScheduleRunFallback(context.Background(), payload, provider.ScheduleRunReportRequest{
		Status:       "failed",
		ErrorMessage: errorMessage,
	})
}

// reportScheduleTaskSuccess 上报定时任务执行成功。
// WebSocket 发送失败时回退到 HTTP 回报接口。
func (w *collaborationWorker) reportScheduleTaskSuccess(ctx context.Context, conn net.Conn, payload scheduleTaskDispatchPayload, resultPayload map[string]any) {
	if err := w.sendEnvelope(conn, collaborationEventTaskResult, map[string]any{
		"schedule_id":   payload.ScheduleID,
		"run_record_id": payload.RunRecordID,
		"status":        "completed",
		"result":        resultPayload,
		"task_type":     "schedule",
	}); err != nil {
		w.logf("发送定时任务成功结果失败，回退 HTTP 回报: schedule_id=%s err=%v", payload.ScheduleID, err)
		w.reportScheduleRunFallback(ctx, payload, provider.ScheduleRunReportRequest{
			Status:        "success",
			ResultPayload: resultPayload,
		})
		return
	}
	w.logf("定时任务执行完成: name=%s schedule_id=%s", payload.Name, payload.ScheduleID)
}

// reportScheduleTaskError 上报定时任务执行失败。
// WebSocket 发送失败时回退到 HTTP 回报接口。
func (w *collaborationWorker) reportScheduleTaskError(ctx context.Context, conn net.Conn, payload scheduleTaskDispatchPayload, errorMessage string) {
	trimmedMessage := firstNonEmptySubtask(strings.TrimSpace(errorMessage), "定时任务执行失败")
	if err := w.sendEnvelope(conn, collaborationEventTaskError, map[string]any{
		"schedule_id":   payload.ScheduleID,
		"run_record_id": payload.RunRecordID,
		"error":         trimmedMessage,
		"task_type":     "schedule",
	}); err != nil {
		w.logf("发送定时任务失败结果失败，回退 HTTP 回报: schedule_id=%s err=%v", payload.ScheduleID, err)
		w.reportScheduleRunFallback(ctx, payload, provider.ScheduleRunReportRequest{
			Status:       "failed",
			ErrorMessage: trimmedMessage,
		})
	}
	w.logf("定时任务执行失败: name=%s schedule_id=%s err=%s", payload.Name, payload.ScheduleID, trimmedMessage)
}

// reportScheduleRunFallback 通过 HTTP 接口回报定时任务执行记录。
// 作为 WebSocket 回报失败时的回退机制，失败时按指数退避自动重试，避免记录静默停留。
func (w *collaborationWorker) reportScheduleRunFallback(ctx context.Context, payload scheduleTaskDispatchPayload, request provider.ScheduleRunReportRequest) {
	config := w.currentConfig()
	request.ClientID = strings.TrimSpace(config.ClientID)
	request.DeviceID = strings.TrimSpace(config.DeviceID)
	request.ClientType = provider.ClientTypeCLI
	request.ClientVersion = buildinfo.Version
	request.Platform = goruntime.GOOS + "-" + goruntime.GOARCH

	timeout := time.Duration(defaultWorkerRequestTimeout)
	if config.HTTPTimeoutSeconds > 0 {
		timeout = time.Duration(config.HTTPTimeoutSeconds) * time.Second
	}
	fallbackCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_ = ctx // 原始上下文可能已取消，使用独立上下文确保回报可达

	var lastErr error
	for attempt := 0; attempt <= scheduleReportFallbackMaxRetries; attempt++ {
		lastErr = w.provider.ReportScheduleRun(fallbackCtx, payload.RunRecordID, request)
		if lastErr == nil {
			return
		}
		if attempt < scheduleReportFallbackMaxRetries {
			delay := scheduleReportFallbackBaseDelay * time.Duration(scheduleReportFallbackBackoffFactor<<attempt)
			w.logf("定时任务 HTTP 回退回报失败，第 %d 次重试（等待 %v）: run_record_id=%s err=%v", attempt+1, delay, payload.RunRecordID, lastErr)
			select {
			case <-fallbackCtx.Done():
				w.logf("定时任务 HTTP 回退回报重试期间被取消: run_record_id=%s err=%v", payload.RunRecordID, fallbackCtx.Err())
				return
			case <-time.After(delay):
			}
		}
	}
	w.logf("定时任务 HTTP 回退回报失败（已重试 %d 次）: run_record_id=%s err=%v", scheduleReportFallbackMaxRetries, payload.RunRecordID, lastErr)
}

func (w *collaborationWorker) reportTaskSuccess(ctx context.Context, conn net.Conn, taskID string, resultPayload map[string]any) {
	payload := map[string]any{
		"task_id":  taskID,
		"result":   resultPayload,
		"status":   "success",
		"executor": collaborationWorkerExecutor,
	}
	if err := w.sendEnvelope(conn, collaborationEventTaskResult, payload); err != nil {
		w.logf("发送协同任务成功结果失败，回退接口更新: task_id=%s err=%v", taskID, err)
		w.updateTaskFallback(ctx, taskID, provider.ClientCollaborationUpdateRequest{
			Status: "success",
			StatusPayload: map[string]any{
				"executor":  collaborationWorkerExecutor,
				"transport": collaborationWorkerFallbackTransport,
			},
			ResultPayload: resultPayload,
		})
	}
}

func (w *collaborationWorker) reportTaskFailure(ctx context.Context, conn net.Conn, taskID string, errorMessage string) {
	trimmedMessage := firstNonEmptySubtask(strings.TrimSpace(errorMessage), "客户端协同任务执行失败")
	payload := map[string]any{
		"task_id":  taskID,
		"error":    trimmedMessage,
		"message":  trimmedMessage,
		"status":   "failed",
		"executor": collaborationWorkerExecutor,
	}
	if err := w.sendEnvelope(conn, collaborationEventTaskError, payload); err != nil {
		w.logf("发送协同任务失败结果失败，回退接口更新: task_id=%s err=%v", taskID, err)
		w.updateTaskFallback(ctx, taskID, provider.ClientCollaborationUpdateRequest{
			Status:       "failed",
			ErrorMessage: trimmedMessage,
			StatusPayload: map[string]any{
				"executor":  collaborationWorkerExecutor,
				"transport": collaborationWorkerFallbackTransport,
			},
		})
	}
}

// reportTaskFailureWithResult 向服务端写回协同任务的失败状态，并携带已收集的部分执行结果。
// 用于子任务执行过程中发生错误时，将已收到的部分内容一并写回，避免丢失。
func (w *collaborationWorker) reportTaskFailureWithResult(
	ctx context.Context,
	conn net.Conn,
	taskID string,
	errorMessage string,
	request subtaskExecutionRequest,
	executionResult subtaskExecutionResult,
) {
	trimmedMessage := firstNonEmptySubtask(strings.TrimSpace(errorMessage), "客户端协同任务执行失败")
	partialResultPayload := buildSubtaskResultPayload(request, executionResult)
	payload := map[string]any{
		"task_id":  taskID,
		"error":    trimmedMessage,
		"message":  trimmedMessage,
		"status":   "failed",
		"executor": collaborationWorkerExecutor,
		"result":   partialResultPayload,
	}
	if err := w.sendEnvelope(conn, collaborationEventTaskError, payload); err != nil {
		w.logf("发送协同任务失败结果（含部分内容）失败，回退接口更新: task_id=%s err=%v", taskID, err)
		w.updateTaskFallback(ctx, taskID, provider.ClientCollaborationUpdateRequest{
			Status:        "failed",
			ErrorMessage:  trimmedMessage,
			ResultPayload: partialResultPayload,
			StatusPayload: map[string]any{
				"executor":  collaborationWorkerExecutor,
				"transport": collaborationWorkerFallbackTransport,
			},
		})
	}
}

func (w *collaborationWorker) updateTaskFallback(ctx context.Context, taskID string, request provider.ClientCollaborationUpdateRequest) {
	// 使用 updateCollaborationWithRetry 执行 HTTP 回退更新，通过 DetachedCallbackContext
	// 避免父上下文（WebSocket 连接上下文）已取消时出现 "context deadline exceeded"，
	// 并通过自动重试和指数退避提高协同任务状态回报的可靠性。
	timeout := time.Duration(defaultWorkerRequestTimeout)
	if w.config != nil && w.config.HTTPTimeoutSeconds > 0 {
		timeout = time.Duration(w.config.HTTPTimeoutSeconds) * time.Second
	}

	if _, err := updateCollaborationWithRetry(ctx, w.provider, timeout, taskID, request, w.logf); err != nil {
		w.logf("协同任务接口回退更新失败: task_id=%s err=%v", taskID, err)
	}
}

func (w *collaborationWorker) sendEnvelope(conn net.Conn, event string, payload map[string]any) error {
	envelope, err := json.Marshal(map[string]any{
		"type":    collaborationMessageType,
		"event":   strings.TrimSpace(event),
		"payload": payload,
	})
	if err != nil {
		return fmt.Errorf("编码协同长连接消息失败: %w", err)
	}
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if err := wsutil.WriteClientText(conn, envelope); err != nil {
		return fmt.Errorf("发送协同长连接消息失败: %w", err)
	}
	return nil
}

func (w *collaborationWorker) activateTask(taskID string) bool {
	w.activeMu.Lock()
	defer w.activeMu.Unlock()
	if _, exists := w.activeTask[taskID]; exists {
		return false
	}
	w.activeTask[taskID] = struct{}{}
	return true
}

func (w *collaborationWorker) deactivateTask(taskID string) {
	w.activeMu.Lock()
	defer w.activeMu.Unlock()
	delete(w.activeTask, taskID)
}

func (w *collaborationWorker) activateSchedule(runRecordID string) bool {
	w.activeMu.Lock()
	defer w.activeMu.Unlock()
	if _, exists := w.activeSchedule[runRecordID]; exists {
		return false
	}
	w.activeSchedule[runRecordID] = struct{}{}
	return true
}

func (w *collaborationWorker) deactivateSchedule(runRecordID string) {
	w.activeMu.Lock()
	defer w.activeMu.Unlock()
	delete(w.activeSchedule, runRecordID)
}

func (w *collaborationWorker) matchesCurrentClient(task *provider.ClientCollaborationTask) bool {
	if task == nil {
		return false
	}
	config := w.currentConfig()
	if strings.TrimSpace(task.TargetClientID) != "" && strings.TrimSpace(task.TargetClientID) != strings.TrimSpace(config.ClientID) {
		return false
	}
	if strings.TrimSpace(task.TargetDeviceID) != "" && strings.TrimSpace(task.TargetDeviceID) != strings.TrimSpace(config.DeviceID) {
		return false
	}
	return true
}

func (w *collaborationWorker) currentConfig() internalconfig.Config {
	if w == nil || w.config == nil {
		return internalconfig.Default()
	}
	w.configMu.Lock()
	defer w.configMu.Unlock()
	return *w.config
}

// recordPrincipalID 从 connection.ready 负载中取出服务端解析出的协同主体 id 回填配置，
// 后续运行请求以该主体身份执行。人工终端（无主体）不处理。
func (w *collaborationWorker) recordPrincipalID(payload json.RawMessage) {
	if w == nil || w.config == nil || len(payload) == 0 {
		return
	}
	var ready struct {
		PrincipalID string `json:"principal_id"`
	}
	if err := json.Unmarshal(payload, &ready); err != nil {
		return
	}
	principalID := strings.TrimSpace(ready.PrincipalID)
	if principalID == "" {
		return
	}
	w.configMu.Lock()
	if !w.config.IsPrincipalCredential() {
		w.configMu.Unlock()
		return
	}
	w.config.PrincipalID = principalID
	w.configMu.Unlock()
	w.logf("协同主体已就绪: principal_id=%s", principalID)
}

func buildCollaborationWorkerWebSocketURL(config internalconfig.Config) (string, error) {
	baseURL, err := url.Parse(strings.TrimSpace(config.BackendBaseURL))
	if err != nil {
		return "", fmt.Errorf("解析后台服务地址失败: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(baseURL.Scheme)) {
	case "https":
		baseURL.Scheme = "wss"
	case "http":
		baseURL.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", fmt.Errorf("不支持的后台服务地址协议: %s", baseURL.Scheme)
	}
	baseURL.Path = joinCollaborationWorkerURLPath(baseURL.Path, internalconfig.NormalizeBackendAPIPrefix(config.BackendAPIPrefix), "/agents/client/websocket")
	clientType := config.EffectiveClientType()
	// 后台按能力声明派发：待办须按简单工具调用执行、通知须回执，CLI 未实现前不得声明，
	// 否则接下的待办按对话解析必然失败，通知被静默丢弃。
	capabilities := []string{"task.remote_task.v1", "task.dialogue_subtask.v1", collaborationCapabilityAgentLoopResume}
	queryValues := baseURL.Query()
	queryValues.Set("client_id", strings.TrimSpace(config.ClientID))
	queryValues.Set("device_id", strings.TrimSpace(config.DeviceID))
	queryValues.Set("client_type", clientType)
	queryValues.Set("device_type", goruntime.GOOS)
	queryValues.Set("platform", goruntime.GOOS+"-"+goruntime.GOARCH)
	queryValues.Set("client_version", buildinfo.Version)
	queryValues.Set("connection_role", "collaboration_worker")
	queryValues.Set("capabilities", strings.Join(capabilities, ","))
	queryValues.Set("session_id", fmt.Sprintf("worker-%d", time.Now().UnixNano()))
	baseURL.RawQuery = queryValues.Encode()
	return baseURL.String(), nil
}

func joinCollaborationWorkerURLPath(parts ...string) string {
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		segments = append(segments, strings.Trim(trimmed, "/"))
	}
	joined := strings.Join(segments, "/")
	if joined == "" {
		return "/"
	}
	return "/" + joined
}
