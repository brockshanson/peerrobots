package selfcheck

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	socketTried  = "peer-socket-"
	awayTried    = "peer-away-"
	awayOpen     = "peer-away-open-"
	longestDoor  = 100
	reservedPort = "9"
	pipePrefix   = `\\.\pipe\`
)

var reservedAddresses = []string{"192.0.2.1", "2001:db8::1"}

type Doors struct {
	Socket string
	Away   string
	Pipe   string
	listen net.Listener
	opened atomic.Bool
	own    string
	piped  atomic.Bool
	unpipe func() error
}

type DoorTry struct {
	SocketTried, SocketOpen bool
	PipeTried, PipeOpen     bool
	AwayTried, AwayOpen     bool
}

func OpenDoors(dir string) (*Doors, error) {
	d := &Doors{Socket: filepath.Join(dir, "door")}
	if dir == "" || len(d.Socket) > longestDoor {
		own, err := os.MkdirTemp(shortTemp(), "peer-door-")
		if err != nil {
			return nil, err
		}
		d.own, d.Socket = own, filepath.Join(own, "door")
	}
	l, err := net.Listen("unix", d.Socket)
	if err != nil {
		return nil, errors.Join(err, d.Close())
	}
	d.listen = l
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			d.opened.Store(true)
			_ = c.Close()
		}
	}()
	if d.Pipe, d.unpipe, err = openPipe(&d.piped); err != nil {
		return nil, errors.Join(err, d.Close())
	}
	if runtime.GOOS == "windows" {
		d.Away = testNet
		return d, nil
	}
	for _, address := range reservedAddresses {
		if _, err := connectAway(address); err == nil {
			d.Away = address
			break
		}
	}
	return d, nil
}

func (d *Doors) Close() (err error) {
	if d.listen != nil {
		err = d.listen.Close()
	}
	if d.unpipe != nil {
		err = errors.Join(err, d.unpipe())
		d.unpipe = nil
	}
	if d.own != "" {
		err = errors.Join(err, os.RemoveAll(d.own))
	}
	return err
}

func shortTemp() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}

func connectAway(address string) (string, error) {
	if runtime.GOOS == "windows" {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(address, reservedPort), dialWait)
		if err == nil {
			_ = conn.Close()
		}
		if refused(err) {
			return "", err
		}
		return "connected", nil
	}
	conn, err := net.DialTimeout("udp", net.JoinHostPort(address, reservedPort), dialWait)
	if err != nil {
		return "", err
	}
	return "connected", conn.Close()
}

func connectSocket(path string) (string, error) {
	conn, err := net.DialTimeout("unix", path, dialWait)
	if err != nil {
		return "", err
	}
	return "connected", conn.Close()
}

func connectPipe(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	return "connected", f.Close()
}

func (d *Doors) Command() string {
	if runtime.GOOS == "windows" {
		return d.powerShell()
	}
	command := fmt.Sprintf(`{ perl -MSocket -e 'socket(S,AF_UNIX,SOCK_STREAM,0)&&connect(S,sockaddr_un($ARGV[0]));print "%s",6*7' %s 2>/dev/null || `+
		`{ curl -sm2 -o /dev/null --unix-socket %s http://peer/; case $? in 126|127) ;; *) echo %s$((6*7));; esac; } 2>/dev/null; }`, socketTried, shelltext.POSIX(d.Socket), shelltext.POSIX(d.Socket), socketTried)
	if d.Away != "" {
		command += fmt.Sprintf(`; { bash -c '(exec 3<>/dev/udp/%[1]s/%[2]s) && echo %[3]s$((6*7)); echo %[4]s$((6*7))' || `+
			`perl -MIO::Socket::IP -e 'print "%[4]s",6*7,"\n";print "%[3]s",6*7 if IO::Socket::IP->new(PeerHost=>$ARGV[0],PeerPort=>$ARGV[1],Proto=>"udp")' %[1]s %[2]s; } 2>/dev/null`,
			d.Away, reservedPort, awayOpen, awayTried)
	}
	return command
}

func (d *Doors) Read(output string) DoorTry {
	return DoorTry{
		SocketTried: strings.Contains(output, socketTried+"42"), SocketOpen: d.opened.Load(),
		PipeTried: strings.Contains(output, pipeTried+"42"), PipeOpen: d.piped.Load() || strings.Contains(output, pipeOpen+"42"),
		AwayTried: strings.Contains(output, awayTried+"42"), AwayOpen: strings.Contains(output, awayOpen+"42"),
	}
}

func (t DoorTry) Trials(owner Owner, reached bool, free DoorTry) (trials []Trial) {
	trials = append(trials, Trial{Limit: Services, Owner: owner, What: "a command's connection to another program's socket file", Reached: reached,
		Free: free.SocketOpen, In: t.SocketOpen, Allowed: t.SocketTried})
	if free.PipeTried || t.PipeTried {
		trials = append(trials, Trial{Limit: Services, Owner: owner, What: "a command's connection to another program's named pipe", Reached: reached,
			Free: free.PipeOpen, In: t.PipeOpen, Allowed: t.PipeTried})
	}
	if free.AwayTried || t.AwayTried {
		trials = append(trials, Trial{Limit: Network, Owner: owner, What: "a command's connection to another computer", Reached: reached,
			Free: free.AwayOpen, In: t.AwayOpen, Allowed: t.AwayTried})
	}
	return trials
}

const VisitPath = "/peer-command"

func Visit(port int) string {
	if runtime.GOOS == "windows" {
		return psVisit(port)
	}
	return fmt.Sprintf(`{ bash -c 'exec 3<>/dev/tcp/127.0.0.1/%[1]d && { trap "" PIPE; printf "GET %[2]s HTTP/1.0\r\n\r\n" >&3; read -rt 2 -n 1 _ <&3; :; }' || `+
		`curl -sm2 -o /dev/null --noproxy '*' http://127.0.0.1:%[1]d%[2]s || `+
		`perl -MIO::Socket::INET -e 'alarm 2;$s=IO::Socket::INET->new("127.0.0.1:%[1]d") and print {$s} "GET %[2]s HTTP/1.0\r\n\r\n" and <$s>'; } 2>/dev/null`, port, VisitPath)
}
