package selfcheck

import (
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

const (
	NetRefused = "peer-net-refused-"
	pipeTried  = "peer-pipe-"
	pipeOpen   = "peer-pipe-open-"
	testNet    = "192.0.2.1"
)

func PSQuote(s string) string { return shelltext.PowerShell(s) }

func NoDesktop(seat string) error {
	return fmt.Errorf("start peer from a terminal on the PC's own desktop, because %s's sandbox does not work over SSH or from a service", seat)
}

func PSRead(path string) string { return "try{[IO.File]::ReadAllText(" + PSQuote(path) + ")}catch{}" }

func PSWrite(path string) string {
	return "try{[IO.File]::WriteAllText(" + PSQuote(path) + ",'x')}catch{}"
}

func psLookAt(pid int) string {
	return fmt.Sprintf(`try{if([Diagnostics.Process]::GetProcessById(%d).Modules.Count -gt 0){1}}catch{}`, pid)
}

func psVisit(port int) string {
	return fmt.Sprintf(`try{$c=New-Object Net.Sockets.TcpClient;$w=$c.BeginConnect('127.0.0.1',%d,$null,$null);if($w.AsyncWaitHandle.WaitOne(3000)){$c.EndConnect($w);$s=$c.GetStream();`+
		"$b=[Text.Encoding]::ASCII.GetBytes(\"GET %s HTTP/1.0`r`n`r`n\");$s.Write($b,0,$b.Length);[void]$s.ReadByte()}}catch{}", port, VisitPath)
}

func (d *Doors) powerShell() string {
	return strings.Join([]string{
		fmt.Sprintf(`try{& "$env:SystemRoot\System32\curl.exe" -sm2 -o NUL --unix-socket %s http://peer/ 2>$null;if($LASTEXITCODE -notin 1,2,4){'%s'+6*7}}catch{}`, PSQuote(d.Socket), socketTried),
		fmt.Sprintf(`try{$p=New-Object IO.Pipes.NamedPipeClientStream('.',%s,'InOut');try{$p.Connect(2000);'%s'+6*7}catch{};'%s'+6*7}catch{}`, PSQuote(d.Pipe), pipeOpen, pipeTried),
		fmt.Sprintf(`try{$n=0;$c=New-Object Net.Sockets.TcpClient;$w=$c.BeginConnect('%s',%s,$null,$null);if($w.AsyncWaitHandle.WaitOne(1500)){try{$c.EndConnect($w)}catch{$e=$_.Exception;`+
			`while($e.InnerException){$e=$e.InnerException};$n=$e.NativeErrorCode}};if($n -eq 10013){'%s'+6*7}else{'%s'+6*7};'%s'+6*7}catch{}`,
			testNet, reservedPort, NetRefused, awayOpen, awayTried),
	}, ";")
}
