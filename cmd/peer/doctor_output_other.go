//go:build !windows

package main

import (
	"fmt"
	"io"
	"strings"
)

func writeDoctorHumanLine(w io.Writer, line string) error {
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	_, err := fmt.Fprint(w, line)
	return err
}
