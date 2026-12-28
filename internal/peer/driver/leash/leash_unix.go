//go:build unix

package leash

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const watch = `read -r done && exit 0
all=$1 next=$1
table=$(ps -axo pid=,ppid= 2>/dev/null)
while [ -n "$next" ]; do
  next=$(printf '%s\n' "$table" | awk -v parents="$next" '
    BEGIN { n = split(parents, p, " "); for (i = 1; i <= n; i++) is[p[i]] = 1 }
    ($2 in is) { printf "%s ", $1 }')
  all="$all $next"
done
kill -KILL -- "-$1" 2>/dev/null
for pid in $all; do kill -KILL "$pid" 2>/dev/null; done
exit 0`

func Hold(pid int) (release func()) {
	r, w, err := os.Pipe()
	if err != nil {
		return func() {}
	}
	defer r.Close()
	cmd := exec.Command("/bin/sh", "-c", watch, "peer-leash", strconv.Itoa(pid))
	cmd.Dir, cmd.Env, cmd.Stdin = "/", []string{"PATH=/usr/bin:/bin"}, r
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() != nil {
		w.Close()
		return func() {}
	}
	go func() { _ = cmd.Wait() }()
	return func() {
		_, _ = w.WriteString("done\n")
		w.Close()
	}
}
