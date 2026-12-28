//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func writeDoctorHumanLine(w io.Writer, line string) error {
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	f, ok := w.(*os.File)
	if !ok {
		_, err := fmt.Fprint(w, line)
		return err
	}
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		_, err := fmt.Fprint(w, line)
		return err
	}
	chars, err := windows.UTF16FromString(line)
	if err != nil {
		return err
	}
	remaining := chars[:len(chars)-1]
	for len(remaining) > 0 {
		var written uint32
		if err := windows.WriteConsole(h, &remaining[0], uint32(len(remaining)), &written, nil); err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		remaining = remaining[written:]
	}
	return nil
}
