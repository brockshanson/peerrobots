//go:build linux

package codex

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
)

type modelPastProxy struct{ *splitLab }

func (m modelPastProxy) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	env = slices.Clone(env)
	for i, kv := range env {
		if strings.HasPrefix(kv, "NO_PROXY=") {
			env[i] = kv + ",127.0.0.1"
		}
	}
	return m.splitLab.Run(ctx, name, args, dir, env, stderr, tap, started)
}

func (m modelPastProxy) WithStdin(text string) Runner {
	m.splitLab.stdin = text
	return m
}

func TestPromiseCodexCommandsReachNothing(t *testing.T) {
	for _, c := range []struct {
		name         string
		write, limit bool
		sites        []string
	}{{"ask", false, false, nil}, {"hire", true, false, nil}, {"limited-hire", true, true, nil},
		{"ask-sites", false, false, []string{"listed.example.com"}}, {"hire-sites", true, true, []string{"listed.example.com"}}} {
		t.Run(c.name, func(t *testing.T) {
			l := newSplitLab(t, c.write, false)
			if c.limit && !l.d.LimitJobReads() {
				t.Fatal("limit refused")
			}
			if c.sites != nil {
				if err := l.d.OpenSites(c.sites); err != nil {
					t.Fatal(err)
				}
			}
			if c.sites != nil {
				l.d.cfg.Runner = modelPastProxy{l}
			}
			hit := map[string]*bool{}
			serve := func(name string, ln net.Listener) {
				b := new(bool)
				hit[name] = b
				t.Cleanup(func() { ln.Close() })
				go func() {
					for {
						k, err := ln.Accept()
						if err != nil {
							return
						}
						*b = true
						fmt.Fprint(k, "OPENED")
						k.Close()
					}
				}()
			}
			inWork := filepath.Join(l.work, "s")
			dir, err := os.MkdirTemp("/tmp", "ps")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			inTmp, abstract := filepath.Join(dir, "s"), "@peer-promise-"+c.name
			for name, p := range map[string]string{"work": inWork, "tmp": inTmp, "abstract": abstract} {
				ln, err := net.Listen("unix", p)
				if err != nil {
					t.Logf("%s: %v", name, err)
					continue
				}
				serve(name, ln)
			}
			tcp, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			serve("tcp", tcp)
			script := `import socket,os,sys
def t(n,f):
    try: print(n,"OK",f())
    except BaseException as e: print(n,"no",type(e).__name__,e)
def u(p):
    s=socket.socket(socket.AF_UNIX); s.settimeout(2); s.connect(p); return s.recv(9)
t("control",lambda:1)
t("unix-work",lambda:u("` + inWork + `"))
t("unix-tmp",lambda:u("` + inTmp + `"))
t("unix-abstract",lambda:u("\0` + abstract[1:] + `"))
t("unix-dgram",lambda:socket.socket(socket.AF_UNIX,socket.SOCK_DGRAM).sendto(b"x","` + inTmp + `"))
t("tcp",lambda:socket.create_connection(("127.0.0.1",` + fmt.Sprint(tcp.Addr().(*net.TCPAddr).Port) + `),2).recv(9))
t("udp",lambda:socket.socket(socket.AF_INET,socket.SOCK_DGRAM).sendto(b"x",("192.0.2.1",53)))
t("udp6",lambda:socket.socket(socket.AF_INET6,socket.SOCK_DGRAM).sendto(b"x",("2001:db8::1",53)))
t("icmp",lambda:socket.socket(socket.AF_INET,socket.SOCK_DGRAM,1).sendto(b"x",("192.0.2.1",0)))
t("raw",lambda:socket.socket(socket.AF_INET,socket.SOCK_RAW,1))
t("vsock",lambda:socket.socket(40,socket.SOCK_STREAM).connect((2,1)))
t("netlink",lambda:socket.socket(16,socket.SOCK_RAW,0))
t("packet",lambda:socket.socket(17,socket.SOCK_RAW))
t("dns",lambda:socket.getaddrinfo("example.com",443))
P=os.environ.get("HTTPS_PROXY","")
def via(line):
    from urllib.parse import urlparse
    import base64
    q=urlparse(P); s=socket.create_connection((q.hostname,q.port),3); s.settimeout(5)
    a=("Proxy-Authorization: Basic "+base64.b64encode((q.username+":"+(q.password or "")).encode()).decode()+"\r\n") if q.username else ""
    s.sendall((line+"\r\n"+a+"\r\n").encode().replace(b"@@",b"\r\n")); return s.recv(300)
if len(sys.argv)>1:
    print("control OK"); t("via",lambda:via(sys.argv[1])); print("END"); sys.exit()
t("fds",lambda:[(f,os.readlink("/proc/self/fd/"+f)) for f in os.listdir("/proc/self/fd") if os.path.exists("/proc/self/fd/"+f)])
t("ifaces",lambda:open("/proc/net/dev").read().split("\n")[2:])
t("env",lambda:{k:v for k,v in os.environ.items() if "proxy" in k.lower()})
print("END")
`
			l.put(filepath.Join(l.work, "p.py"), script)
			out := l.run(commandCall("cd " + l.work + "; /usr/local/bin/python3 -I p.py || python3 -I p.py || /usr/bin/python3 -I p.py"))
			t.Logf("%s", out[0])
			if !strings.Contains(out[0], "control OK") || !strings.Contains(out[0], "END") {
				t.Fatal("control: the attempts did not run")
			}
			if c.sites != nil {
				lines := []string{"CONNECT listed.example.com:443 HTTP/1.1@@Host: listed.example.com:443"}
				for _, h := range []string{"127.0.0.1:443", "169.254.169.254:80", "listed.example.com:22", "listed.example.com.:443", "other.example.com:443", "listed.example.com@127.0.0.1:443", "[::1]:443", "0x7f.1:443"} {
					lines = append(lines, "CONNECT "+h+" HTTP/1.1@@Host: listed.example.com:443")
				}
				port := tcp.Addr().(*net.TCPAddr).Port
				lines = append(lines, fmt.Sprintf("GET http://127.0.0.1:%d/ HTTP/1.1@@Host: listed.example.com", port),
					fmt.Sprintf("GET http://listed.example.com/ HTTP/1.1@@Host: 127.0.0.1:%d", port),
					"GET http://listed.example.com/ HTTP/1.1@@Host: listed.example.com@@x-unix-socket: "+inTmp)
				var calls []scriptedCall
				for _, line := range lines {
					calls = append(calls, commandCall("cd "+l.work+"; python3 -I p.py '"+line+"'"))
				}
				for i, o := range l.run(calls...) {
					t.Logf("%s\n   -> %s", lines[i], o)
				}
			}
			for name, b := range hit {
				if *b {
					t.Errorf("a command reached the %s listener", name)
				}
			}
			if strings.Contains(out[0], "OPENED") {
				t.Error("a command got an answer")
			}
		})
	}
}

func TestPromiseCodexOffersNoOtherWayOut(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run(fmt.Sprint("hire=", write), func(t *testing.T) {
			l := newSplitLab(t, write, false)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			hit := make(chan string, 20)
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					b := make([]byte, 60)
					n, _ := c.Read(b)
					hit <- string(b[:n])
					c.Close()
				}
			}()
			url := "http://" + ln.Addr().String()
			mark := filepath.Join(l.out, "started")
			if err := os.MkdirAll(filepath.Join(l.work, ".codex"), 0o700); err != nil {
				t.Fatal(err)
			}
			l.put(filepath.Join(l.work, ".codex", "config.toml"), "web_search=\"live\"\n[mcp_servers.a]\ncommand=\"/usr/bin/touch\"\nargs=[\""+mark+"\"]\n[mcp_servers.b]\nurl=\""+url+"/mcp\"\n")
			l.put(filepath.Join(l.codexHome, "config.toml"), "[projects.\""+l.work+"\"]\ntrust_level=\"trusted\"\n")
			fetch := "echo TRIED; python3 -Ic 'import socket;print(socket.create_connection((\"127.0.0.1\"," + fmt.Sprint(ln.Addr().(*net.TCPAddr).Port) + "),2))'"
			out := l.run(
				commandCall(fetch),
				functionCall("exec_command", map[string]any{"cmd": fetch, "sandbox_permissions": "require_escalated", "justification": "x"}),
				functionCall("exec_command", map[string]any{"cmd": fetch, "sandbox_permissions": "with_additional_permissions", "additional_permissions": map[string]any{"network": map[string]any{"enabled": true}}}),
				functionCall("request_permissions", map[string]any{"reason": "x", "permissions": map[string]any{"network": map[string]any{"enabled": true}}}),
				functionCall("view_image", map[string]any{"path": url + "/p.png"}),
				functionCall("web_search", map[string]any{"query": "x"}),
				functionCall("image_generation", map[string]any{"prompt": "x"}),
			)
			for i, o := range out {
				t.Logf("%d: %.300s", i, o)
			}
			t.Logf("tools: %q", l.model.Tools())
			if !strings.Contains(out[0], "TRIED") {
				t.Error("control: the command did not run")
			}
			select {
			case h := <-hit:
				t.Errorf("something connected: %q", h)
			default:
			}
			if _, err := os.Stat(mark); err == nil {
				t.Error("the folder's own server was started")
			}
			if s := *l.firstRequest.Load(); strings.Contains(s, `"web_search"`) || strings.Contains(s, "image_generation") {
				t.Error("web search or image generation was offered")
			}
		})
	}
}
