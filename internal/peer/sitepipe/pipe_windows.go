package sitepipe

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

const clientRights = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE

const (
	folderRights  = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE
	lowMayConnect = "S:(ML;;NW;;;LW)"
)

func security(containers uint32, inherit, label string) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	text := fmt.Sprintf("D:P(A;%[1]s;GA;;;%[2]s)(A;%[1]s;0x%[3]x;;;S-1-15-2-1)(A;%[1]s;0x%[3]x;;;S-1-15-2-2)", inherit, user.User.Sid, containers)
	sd, err := windows.SecurityDescriptorFromString(text + label)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

type listener struct {
	name string
	job  windows.Handle
	log  func(string)
	sa   *windows.SecurityAttributes
	next windows.Handle
	stop windows.Handle
	mu   sync.Mutex
	shut bool
	used atomic.Bool
}

func newPipeName() string { return `\\.\pipe\peer-sites-` + rand.Text() }

func listen(name string, log func(string)) (*listener, error) {
	sa, err := security(clientRights, "", lowMayConnect)
	if err != nil {
		return nil, err
	}
	l := &listener{name: name, log: log, sa: sa}
	if l.next, err = l.instance(windows.FILE_FLAG_FIRST_PIPE_INSTANCE); err != nil {
		return nil, err
	}
	if l.stop, err = windows.CreateEvent(nil, 1, 0, nil); err == nil {
		l.job, err = windows.CreateJobObject(nil, nil)
	}
	if err != nil {
		l.free()
		return nil, err
	}
	return l, nil
}

func (l *listener) instance(extra uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(l.name)
	if err != nil {
		return 0, err
	}
	return windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|extra,
		windows.PIPE_REJECT_REMOTE_CLIENTS, windows.PIPE_UNLIMITED_INSTANCES, 1<<16, 1<<16, 0, l.sa)
}

func (l *listener) admit(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.AssignProcessToJobObject(l.job, h)
}

func (l *listener) inJob(h windows.Handle) error {
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(h, &pid); err != nil {
		return err
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	var in int32
	if r, _, err := procIsProcessInJob.Call(uintptr(p), uintptr(l.job), uintptr(unsafe.Pointer(&in))); r == 0 {
		return err
	}
	if in == 0 {
		return errors.New("it is not part of this job")
	}
	return nil
}

func (l *listener) Accept() (net.Conn, error) {
	for {
		h, err := l.connected()
		if err != nil {
			return nil, err
		}
		if err := l.inJob(h); err != nil {
			l.log(fmt.Sprintf("a program tried to use this job's way to its sites and was refused: %v", err))
			windows.CloseHandle(h)
			continue
		}
		l.used.Store(true)
		return conn{os.NewFile(uintptr(h), l.name)}, nil
	}
}

func (l *listener) connected() (windows.Handle, error) {
	for {
		l.mu.Lock()
		h, shut := l.next, l.shut
		l.mu.Unlock()
		if shut {
			return 0, net.ErrClosed
		}
		err := waitForClient(h, l.stop)
		if errors.Is(err, net.ErrClosed) {
			l.free()
			return 0, err
		}
		next, nextErr := l.instance(0)
		if nextErr != nil {
			windows.CloseHandle(h)
			l.next = 0
			l.free()
			return 0, nextErr
		}
		l.next = next
		if err == nil {
			return h, nil
		}
		windows.CloseHandle(h)
	}
}

func waitForClient(h, stop windows.Handle) error {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	ov := &windows.Overlapped{HEvent: event}
	err = windows.ConnectNamedPipe(h, ov)
	if errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	var n uint32
	first, err := windows.WaitForMultipleObjects([]windows.Handle{stop, event}, false, windows.INFINITE)
	if err != nil || first == windows.WAIT_OBJECT_0 {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, &n, true)
		return net.ErrClosed
	}
	return windows.GetOverlappedResult(h, ov, &n, true)
}

func (l *listener) free() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.shut = true
	for _, h := range []*windows.Handle{&l.next, &l.stop, &l.job} {
		if *h != 0 {
			windows.CloseHandle(*h)
			*h = 0
		}
	}
}

func (l *listener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.shut {
		return nil
	}
	return windows.SetEvent(l.stop)
}

func (l *listener) Addr() net.Addr { return addr(l.name) }

type addr string

func (addr) Network() string  { return "pipe" }
func (a addr) String() string { return string(a) }

type conn struct{ *os.File }

func (c conn) LocalAddr() net.Addr  { return addr(c.Name()) }
func (c conn) RemoteAddr() net.Addr { return addr(c.Name()) }

func dial(name string) (net.Conn, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	for give := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		h, err := windows.CreateFile(p, clientRights, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			return conn{os.NewFile(uintptr(h), name)}, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(give) {
			return nil, err
		}
	}
}
