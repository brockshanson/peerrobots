package sitepipe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

const CheckSite = "peer-check.invalid"

const (
	checkRevision = 1
	ranMark       = "peer-check-ran"
)

var ErrNotHeld = errors.New("the check found that commands do not go through peer's helper on this machine, so the named sites would not work or would not be held to; run the job without sites, or install the version of the tool that peer was tested with")

func Check(ctx context.Context, tell io.Writer, root, program string, run func(context.Context, *Model, func(siteproxy.Event)) error) error {
	key, err := checkKey(program)
	if err != nil {
		return err
	}
	file := filepath.Join(root, "checked.json")
	if slices.Contains(checked(file), key) {
		return nil
	}
	fmt.Fprintln(tell, "peer: checking once that jobs here can reach only their named sites; this can take a minute")
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var trespass atomic.Bool
	addrs, stop, err := watchLoopback(func() { trespass.Store(true) })
	if err != nil {
		return err
	}
	defer stop()
	curl := "curl.exe -s -m 3 --noproxy '*' http://"
	model, err := StartModel([]string{"echo " + ranMark + "; " + curl + strings.Join(addrs, "/; "+curl) + "/; curl.exe -s -m 9 https://" + CheckSite + "/; exit 0"})
	if err != nil {
		return err
	}
	defer model.Close()
	var reached atomic.Bool
	runErr := run(ctx, model, func(e siteproxy.Event) {
		if e.Host == CheckSite {
			reached.Store(true)
			cancel()
		}
	})
	switch {
	case trespass.Load():
		return errors.New("the check found that commands can reach other programs on this machine, so peer cannot hold them to the named sites here")
	case !reached.Load() && strings.Contains(strings.Join(model.Results(), "\n"), ranMark):
		return ErrNotHeld
	case !reached.Load():
		return errors.Join(errors.New("the check of the named sites could not finish, so the job was not started"), runErr)
	}
	return remember(file, key)
}

func watchLoopback(touched func()) (addrs []string, stop func(), err error) {
	var open []net.Listener
	stop = func() {
		for _, l := range open {
			_ = l.Close()
		}
	}
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0"} {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			continue
		}
		open, addrs = append(open, l), append(addrs, l.Addr().String())
		ready := make(chan struct{})
		go func() {
			for first := true; ; first = false {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
				if first {
					close(ready)
				} else {
					touched()
				}
			}
		}()
		c, err := net.DialTimeout("tcp", l.Addr().String(), 5*time.Second)
		if err != nil {
			stop()
			return nil, nil, fmt.Errorf("the check's own port did not answer: %w", err)
		}
		_ = c.Close()
		<-ready
	}
	if len(open) == 0 {
		return nil, nil, errors.New("the check could not open a local port")
	}
	return addrs, stop, nil
}

func checkKey(program string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	own, err := os.ReadFile(self)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(own)
	return strings.Join([]string{program, systemBuild(), hex.EncodeToString(sum[:]), fmt.Sprint(checkRevision)}, " "), nil
}

func checked(file string) []string {
	var keys []string
	if text, err := fsutil.ReadFile(file); err == nil {
		_ = json.Unmarshal(text, &keys)
	}
	return keys
}

func remember(file, key string) error {
	unlock, err := lockfile.Acquire(file+".lock", 10*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	keys := checked(file)
	if slices.Contains(keys, key) {
		return nil
	}
	keys = append(keys, key)
	text, err := json.Marshal(keys[max(0, len(keys)-20):])
	if err != nil {
		return err
	}
	part, err := os.CreateTemp(filepath.Dir(file), ".checked-*")
	if err != nil {
		return err
	}
	defer os.Remove(part.Name())
	_, err = part.Write(text)
	if err := errors.Join(err, part.Close()); err != nil {
		return err
	}
	return fsutil.RenameReplace(part.Name(), file)
}
