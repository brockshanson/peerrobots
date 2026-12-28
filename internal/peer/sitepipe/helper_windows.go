package sitepipe

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	halfOpen       = time.Minute
	codexFlagsFile = `C:\<session-flags>\config.toml`
)

func openLocal(out io.Writer, pipe, shell string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, carryVerb, pipe, shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	answer, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	line, err := bufio.NewReader(answer).ReadString('\n')
	if err != nil {
		return errors.New("the connection to peer did not start")
	}
	_, err = io.WriteString(out, line)
	return err
}

func announce(pipe string) error {
	c, err := dial(`\\.\pipe\` + pipe)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := io.WriteString(c, "hook\r\n\r\n"); err != nil {
		return err
	}
	_, err = c.Read(make([]byte, 1))
	return err
}

func carryFor(out *os.File, pipe, shell string) error {
	pid, err := strconv.ParseUint(shell, 10, 32)
	if err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err
	}
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer local.Close()
	if _, err := fmt.Fprintf(out, "http://%s\n", local.Addr()); err != nil {
		return err
	}
	_ = out.Close()
	go carry(local, `\\.\pipe\`+pipe)
	_, err = windows.WaitForSingleObject(h, windows.INFINITE)
	return err
}

func carry(local net.Listener, pipe string) {
	for {
		c, err := local.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			p, err := dial(pipe)
			if err != nil {
				return
			}
			defer p.Close()
			sent, received := make(chan error, 1), make(chan struct{})
			go func() { _, err := io.Copy(p, c); sent <- err }()
			go func() { _, _ = io.Copy(c, p); close(received) }()
			select {
			case <-received:
			case err := <-sent:
				if err == nil {
					select {
					case <-received:
					case <-time.After(halfOpen):
					}
				}
			}
		}()
	}
}
