package driver

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func elfNeeding(t *testing.T, library, runpath string) string {
	t.Helper()
	if runtime.GOARCH != "amd64" {
		t.Skip("the test program is for Intel and AMD")
	}
	const interp = "/lib64/ld-linux-x86-64.so.2\x00"
	names := "\x00" + library + "\x00" + runpath + "\x00"
	const interpAt, dynAt = 0x200, 0x300
	namesAt := uint64(0x400)
	var dyn bytes.Buffer
	for _, entry := range [][2]uint64{
		{uint64(elf.DT_NEEDED), 1}, {uint64(elf.DT_RUNPATH), uint64(2 + len(library))},
		{uint64(elf.DT_STRTAB), namesAt}, {uint64(elf.DT_STRSZ), uint64(len(names))},
		{uint64(elf.DT_SYMTAB), 0x500}, {uint64(elf.DT_SYMENT), 24}, {uint64(elf.DT_NULL), 0},
	} {
		_ = binary.Write(&dyn, binary.LittleEndian, entry)
	}
	file := make([]byte, 0x1000)
	put := func(at int, v any) {
		var b bytes.Buffer
		_ = binary.Write(&b, binary.LittleEndian, v)
		copy(file[at:], b.Bytes())
	}
	put(0, elf.Header64{Ident: [16]byte{0x7f, 'E', 'L', 'F', 2, 1, 1}, Type: uint16(elf.ET_DYN), Machine: uint16(elf.EM_X86_64), Version: 1,
		Entry: 0x600, Phoff: 64, Shoff: 0x800, Ehsize: 64, Phentsize: 56, Phnum: 4, Shentsize: 64, Shnum: 3, Shstrndx: 0})
	rwx := uint32(elf.PF_R | elf.PF_W | elf.PF_X)
	put(64, []elf.Prog64{
		{Type: uint32(elf.PT_PHDR), Flags: rwx, Off: 64, Vaddr: 64, Filesz: 4 * 56, Memsz: 4 * 56},
		{Type: uint32(elf.PT_INTERP), Flags: rwx, Off: interpAt, Vaddr: interpAt, Filesz: uint64(len(interp)), Memsz: uint64(len(interp))},
		{Type: uint32(elf.PT_LOAD), Flags: rwx, Filesz: 0x1000, Memsz: 0x1000, Align: 0x1000},
		{Type: uint32(elf.PT_DYNAMIC), Flags: rwx, Off: dynAt, Vaddr: dynAt, Filesz: uint64(dyn.Len()), Memsz: uint64(dyn.Len())},
	})
	copy(file[interpAt:], interp)
	copy(file[dynAt:], dyn.Bytes())
	copy(file[namesAt:], names)
	put(0x800, []elf.Section64{{},
		{Type: uint32(elf.SHT_STRTAB), Off: namesAt, Size: uint64(len(names))},
		{Type: uint32(elf.SHT_DYNAMIC), Off: dynAt, Size: uint64(dyn.Len()), Link: 1, Entsize: 16}})
	path := filepath.Join(t.TempDir(), "node")
	if err := os.WriteFile(path, file, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCopilotRefusesANodeWhoseCopyLosesItsLibrary(t *testing.T) {
	entry := filepath.Join(t.TempDir(), "npm-loader.js")
	if err := os.WriteFile(entry, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := PinCopilotExecutable(entry, elfNeeding(t, "libpeer-absent.so.1", "$ORIGIN/../lib"), nil)
	var refusal *SeatBinaryError
	if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryNodeLibrary || !strings.Contains(err.Error(), "libpeer-absent.so.1") {
		t.Fatalf("pin error = %v, want the missing library named", err)
	}
	for name, node := range map[string]string{
		"its library is in a system folder": elfNeeding(t, "libc.so.6", "$ORIGIN/../lib"),
		"it names no folder of its own":     elfNeeding(t, "libpeer-absent.so.1", "/opt/lib"),
	} {
		pinned, err := PinCopilotExecutable(entry, node, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := pinned.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
