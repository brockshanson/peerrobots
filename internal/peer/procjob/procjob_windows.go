//go:build windows

package procjob

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	jobObjectQuery     = 0x0004
	jobObjectTerminate = 0x0008
)

var (
	modkernel32         = windows.NewLazySystemDLL("kernel32.dll")
	modntdll            = windows.NewLazySystemDLL("ntdll.dll")
	procOpenJobObjectW  = modkernel32.NewProc("OpenJobObjectW")
	procNtResumeProcess = modntdll.NewProc("NtResumeProcess")
	errJobNotFound      = errors.New("procjob: no such job")
)

// Job is a Job Object holding a process tree. It is created with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, so closing the last handle also
// reaps whatever is still running in it.
type Job struct {
	h windows.Handle
}

func newJob(name string) (*Job, error) {
	var namep *uint16
	if name != "" {
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
		namep = p
	}
	h, err := windows.CreateJobObject(nil, namep)
	if err != nil {
		return nil, fmt.Errorf("procjob: CreateJobObject: %w", err)
	}
	if err := setLimits(h, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return &Job{h: h}, nil
}

func setLimits(h windows.Handle, flags uint32) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = flags
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return fmt.Errorf("procjob: SetInformationJobObject: %w", err)
	}
	return nil
}

func Attach(pid int) (*Job, error) {
	job, err := newJob("")
	if err != nil {
		return nil, err
	}
	err = setLimits(job.h, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE|windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK)
	var ph windows.Handle
	if err == nil {
		ph, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	}
	if err == nil {
		err = errors.Join(windows.AssignProcessToJobObject(job.h, ph), windows.CloseHandle(ph))
	}
	if err != nil {
		return nil, fmt.Errorf("procjob: hold process %d: %w", pid, errors.Join(err, job.LetGo()))
	}
	return job, nil
}

func (j *Job) LetGo() error {
	if err := setLimits(j.h, 0); err != nil {
		return err
	}
	return j.Close()
}

// Start starts cmd suspended, assigns it to a new job, then resumes it, so
// not even the child's first instruction runs outside the job and nothing
// it spawns can escape it. If the job cannot be set up (an enclosing job
// that forbids nesting, say) the child is resumed anyway and the returned
// Job is nil: the caller falls back to killing the direct child, which is
// what it did before this package existed.
func Start(cmd *exec.Cmd) (*Job, error) { return startWithJobFactory(cmd, false, newJob) }

// StartContained refuses before resuming a child if tree containment cannot be
// established. A started child is killed and reaped on setup failure. Legacy
// Start intentionally retains its previous direct-child fallback.
func StartContained(cmd *exec.Cmd) (*Job, error) { return startWithJobFactory(cmd, true, newJob) }

func startWithJobFactory(cmd *exec.Cmd, requireJob bool, makeJob func(string) (*Job, error)) (*Job, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME,
		false, uint32(cmd.Process.Pid))
	if err != nil {
		// Without a handle the child cannot even be resumed; kill it rather
		// than leave a suspended process behind.
		_ = cmd.Process.Kill()
		if requireJob {
			_ = cmd.Wait()
		}
		return nil, fmt.Errorf("procjob: open started process: %w", err)
	}
	defer windows.CloseHandle(ph)

	job, jerr := makeJob("")
	if jerr == nil {
		if err := windows.AssignProcessToJobObject(job.h, ph); err != nil {
			job.Close()
			job, jerr = nil, err
		}
	}
	if requireJob && (jerr != nil || job == nil) {
		if jerr == nil {
			jerr = errors.New("job not established")
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("procjob: containment unavailable: %w", jerr)
	}
	if r, _, _ := procNtResumeProcess.Call(uintptr(ph)); r != 0 {
		if job != nil {
			_ = job.Terminate()
			job.Close()
		} else {
			_ = cmd.Process.Kill()
		}
		if requireJob {
			_ = cmd.Wait()
		}
		return nil, fmt.Errorf("procjob: NtResumeProcess: NTSTATUS 0x%x", r)
	}
	return job, nil
}

// Terminate kills every process in the job.
func (j *Job) Terminate() error {
	if j == nil || j.h == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.h, 1)
}

// Close releases the handle. With KILL_ON_JOB_CLOSE, closing the last
// handle also ends whatever is still in the job.
func (j *Job) Close() error {
	if j == nil || j.h == 0 {
		return nil
	}
	h := j.h
	j.h = 0
	return windows.CloseHandle(h)
}

// JoinNamed puts the calling process into a new job named name, so every
// process it spawns from now on is in that job too, and another process can
// end the whole tree with TerminateNamed. The returned Job must stay open
// for the life of the process: it is what keeps the named job alive.
func JoinNamed(name string) (*Job, error) {
	job, err := newJob(name)
	if err != nil {
		return nil, err
	}
	if err := windows.AssignProcessToJobObject(job.h, windows.CurrentProcess()); err != nil {
		job.Close()
		return nil, fmt.Errorf("procjob: join %s: %w", name, err)
	}
	return job, nil
}

// TerminateNamed ends every process in the named job. found is false when
// no such job exists (the worker already exited, or never joined one).
func TerminateNamed(name string) (found bool, err error) {
	h, err := openJob(name, jobObjectTerminate|jobObjectQuery)
	if errors.Is(err, errJobNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	if err := windows.TerminateJobObject(h, 1); err != nil {
		return true, fmt.Errorf("procjob: terminate %s: %w", name, err)
	}
	return true, nil
}

func openJob(name string, access uint32) (windows.Handle, error) {
	namep, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	r, _, callErr := procOpenJobObjectW.Call(uintptr(access), 0, uintptr(unsafe.Pointer(namep)))
	if r == 0 {
		if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) {
			return 0, errJobNotFound
		}
		return 0, fmt.Errorf("procjob: OpenJobObject %s: %w", name, callErr)
	}
	return windows.Handle(r), nil
}
