//go:build !windows

package fetcher

// jobObject 在非 Windows 平台是 no-op——进程树清理交给 Close 里的 cmd.Process.Kill()。
type jobObject struct{}

func newJobObject() (*jobObject, error)   { return &jobObject{}, nil }
func (j *jobObject) assign(pid int) error { return nil }
func (j *jobObject) close()               {}
