//go:build !darwin && !linux && !windows

package selfcheck

import (
	"errors"
	"io/fs"
)

var (
	errThisSystem = errors.New("peer cannot check a fence on this system yet")
	netRefusals   []error
	noListener    = errThisSystem
	noAnswer      = errThisSystem
)

func (s *System) measure() error { return errThisSystem }

func Desktop() bool { return true }

func networkID() string { return "" }

func environmentOf(int) ([]byte, error) { return nil, errThisSystem }

func ownProcess() error { return errThisSystem }

func ownSocket() error { return errThisSystem }

func identity(fs.FileInfo) (string, error) { return "", errThisSystem }
