package driver

import "github.com/peerrobots/peerrobots/internal/peer/standin"

const launcherWait = standin.Wait

func RealProgram(command, resolved string) string { return standin.Program(command, resolved) }

func RealCommand(command string) string { return standin.Command(command) }
