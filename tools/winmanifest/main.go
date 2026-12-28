// Command winmanifest writes the Windows manifest that go build links into
// peer-setup.exe. It asks Windows not to open a console window when nothing but
// Windows starts the program, which happens at each sign-in once saved variables
// have been moved. In a terminal nothing changes. Windows older than Windows 11
// 24H2 ignores it, and may show the window for a moment.
//
//	go run ./tools/winmanifest cmd/peer-setup
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <application>
    <windowsSettings>
      <consoleAllocationPolicy xmlns="http://schemas.microsoft.com/SMI/2024/WindowsSettings">detached</consoleAllocationPolicy>
    </windowsSettings>
  </application>
</assembly>
`

type target struct{ machine, imageRelative uint16 }

var targets = map[string]target{
	"amd64": {0x8664, 3},
	"arm64": {0xaa64, 2},
}

func object(t target) []byte {
	const headers, directories, entry = 20 + 40, 3 * 24, 16
	text := []byte(manifest)
	for len(text)%4 != 0 {
		text = append(text, '\n')
	}
	size := uint32(directories + entry + len(text))
	var b bytes.Buffer
	put := func(values ...any) {
		for _, v := range values {
			binary.Write(&b, binary.LittleEndian, v)
		}
	}
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	put(t.machine, uint16(1), uint32(0), headers+size+10, uint32(1), uint16(0), uint16(0))
	put(name, uint32(0), uint32(0), size, uint32(headers), headers+size, uint32(0), uint16(1), uint16(0), uint32(0x40000040))
	const manifestType, firstID, usEnglish, isDirectory = 24, 1, 0x409, 1 << 31
	for _, level := range [][2]uint32{{manifestType, isDirectory | 24}, {firstID, isDirectory | 48}, {usEnglish, directories}} {
		put([3]uint32{}, uint16(0), uint16(1), level)
	}
	put(uint32(directories+entry), uint32(len(text)), uint32(0), uint32(0), text)
	put(uint32(directories), uint32(0), t.imageRelative)
	put(name, uint32(0), int16(1), uint16(0), uint8(3), uint8(0))
	put(uint32(4))
	return b.Bytes()
}

func fileName(arch string) string { return "manifest_windows_" + arch + ".syso" }

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: winmanifest <package folder>")
		os.Exit(2)
	}
	for arch, t := range targets {
		if err := os.WriteFile(filepath.Join(os.Args[1], fileName(arch)), object(t), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "winmanifest:", err)
			os.Exit(1)
		}
	}
}
