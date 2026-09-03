//go:build windows

package fetcher

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobObject 用 Windows Job Object 跟踪浏览器进程树。
//
// Edge 在 Windows 上「初始进程秒退、派生的子进程才是真正干活的浏览器」，
// 导致 cmd.Process.Pid 很快失效，taskkill /T 杀不到孤儿子进程。
// 解决办法：启动后立刻把初始进程挂进 Job，之后派生的子进程都自动继承 Job；
// 配合 KILL_ON_JOB_CLOSE，关闭 Job 句柄时整棵树一起被杀，且只影响这个 Job
// 里的进程，不会波及用户正常打开的浏览器。
type jobObject struct {
	handle windows.Handle
}

func newJobObject() (*jobObject, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create job object: %w", err)
	}

	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("set job limit: %w", err)
	}
	return &jobObject{handle: job}, nil
}

// assign 把指定 PID 的进程挂进 Job（须在它派生子进程之前调用）。
func (j *jobObject) assign(pid int) error {
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(proc)
	return windows.AssignProcessToJobObject(j.handle, proc)
}

// close 关闭 Job 句柄，触发 KILL_ON_JOB_CLOSE 杀掉 Job 内所有进程。
func (j *jobObject) close() {
	windows.CloseHandle(j.handle)
}
