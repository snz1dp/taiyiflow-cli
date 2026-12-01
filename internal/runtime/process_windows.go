//go:build windows

package runtime

import (
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processJob 持有作业句柄并用互斥锁保护其生命周期：Cancel 由 exec 在
// ctx 取消 goroutine 中调用，releaseProcessTree 在 Wait 返回后调用，两者
// 可能并发。closed 标志保证 Terminate 不会作用于已 Close 的句柄
// （句柄值可能被系统复用，误操作会波及其他内核对象）。
type processJob struct {
	mu     sync.Mutex
	handle windows.Handle
	closed bool
}

func (j *processJob) terminate() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return os.ErrProcessDone
	}
	return windows.TerminateJobObject(j.handle, 1)
}

func (j *processJob) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.closed {
		j.closed = true
		_ = windows.CloseHandle(j.handle)
	}
}

var processJobs sync.Map

func configureProcessTree(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		if value, ok := processJobs.Load(cmd); ok {
			return value.(*processJob).terminate()
		}
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
}

// assignProcessTree 在 Start 成功后立即把进程放入作业对象：TerminateJobObject 作用于
// 句柄而非 PID，不会像 taskkill 那样因 PID 复用误杀无关进程树。须紧随 Start 调用，
// 缩小子进程在入组前逃逸的窗口；入组失败时 Cancel 退回 taskkill 兜底。
func assignProcessTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return
	}
	handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	err = windows.AssignProcessToJobObject(job, handle)
	windows.CloseHandle(handle)
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	processJobs.Store(cmd, &processJob{handle: job})
}

// releaseProcessTree 在 Wait 后关闭作业句柄，KILL_ON_JOB_CLOSE 清理仍存活的成员进程。
// close 与 Cancel 的 terminate 通过同一互斥锁串行化，句柄关闭后 terminate 直接返回。
func releaseProcessTree(cmd *exec.Cmd) {
	if value, ok := processJobs.LoadAndDelete(cmd); ok {
		value.(*processJob).close()
	}
}