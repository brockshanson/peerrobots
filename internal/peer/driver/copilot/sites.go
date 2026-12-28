package copilot

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

const tunnelDevice = "/dev/net/tun"

var sandboxNetworkTools = []string{"bwrap", "slirp4netns", "ip", "unshare", "nsenter", "iptables", "ip6tables", "iptables-restore", "ip6tables-restore"}

var oldestTool = map[string][2]int{"bwrap": {0, 5}, "nsenter": {2, 35}}

var missingForSites = sync.OnceValue(func() []string {
	// Copilot looks in these folders, not on the user's PATH.
	return missingNetworkTools(append(slices.Clone(hireSystemDirs), "/usr/local/sbin", "/usr/local/bin"), tunnelDevice)
})

func missingNetworkTools(dirs []string, tunnel string) (missing []string) {
	for _, name := range sandboxNetworkTools {
		i := slices.IndexFunc(dirs, func(dir string) bool { return executableOnPath(dir, name) })
		if i < 0 {
			missing = append(missing, name)
			continue
		}
		oldest, checked := oldestTool[name]
		if !checked {
			continue
		}
		out, _ := exec.Command(filepath.Join(dirs[i], name), "--version").Output()
		var major, minor int
		if _, err := fmt.Sscanf(toolVersion.FindString(string(out)), "%d.%d", &major, &minor); err != nil || major < oldest[0] || major == oldest[0] && minor < oldest[1] {
			missing = append(missing, fmt.Sprintf("%s %d.%d or newer", name, oldest[0], oldest[1]))
		}
	}
	device, err := os.OpenFile(tunnel, os.O_RDWR, 0)
	if err != nil {
		return append(missing, "access to "+tunnel)
	}
	_ = device.Close()
	return missing
}

var toolVersion = regexp.MustCompile(`\d+\.\d+`)

var _ driver.SiteOpener = (*Driver)(nil)

func (d *Driver) OpenSites(sites []string) error {
	switch {
	case !d.cfg.WorkspaceWrite:
		return errors.New("it runs no commands, so nothing would use them")
	case d.cfg.Platform == "windows":
		return errors.New("on Windows, Copilot's sandbox lets DNS lookups out, so peer cannot hold its commands to the sites")
	case d.cfg.Platform != "darwin" && d.cfg.Platform != "linux":
		return errors.New("peer has not tested Copilot's site list on this system")
	case d.cfg.Platform == "linux" && len(missingForSites()) > 0:
		return errors.New("Copilot's sandbox cannot hold commands to sites without these, which this machine lacks: " + strings.Join(missingForSites(), ", "))
	}
	d.sites = sites
	return nil
}

func (d *Driver) startSites(search *searchRun) (network map[string]any, stop func(), err error) {
	if d.searchesDirectly() || len(d.sites) == 0 && search == nil {
		return offline, func() {}, nil
	}
	hosts, inside := slices.Clone(d.sites), map[string]http.Handler{}
	if search != nil {
		hosts, inside[searchHost] = append(hosts, searchHost), search
	}
	proxy, err := siteproxy.Start(siteproxy.Config{Hosts: d.sites, Inside: inside, Log: siteproxy.PrintRefusals(d.cfg.Stderr, "a command copilot ran")})
	if err != nil {
		return nil, nil, fmt.Errorf("copilot: %w", err)
	}
	user, password := proxy.Login()
	return map[string]any{
		"allowOutbound": true, "allowLocalNetwork": false, "allowedHosts": hosts,
		"proxy": map[string]any{"url": fmt.Sprintf("http://127.0.0.1:%d", proxy.Port()), "username": user, "password": password},
	}, func() { _ = proxy.Close() }, nil
}
