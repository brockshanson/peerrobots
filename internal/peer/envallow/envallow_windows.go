//go:build windows

package envallow

const caseInsensitive = true

// PlatformNames are the variables a windows process needs regardless of
// seat: SystemRoot/windir for Winsock and the crypto
// providers, the profile and app-data dirs for config and credential
// lookup, TEMP/TMP for scratch, PATHEXT and COMSPEC so a .cmd shim (npm's
// codex) resolves and runs, and the identity and machine variables the
// CLIs read. None of these carries a secret by itself; a token stored in
// any of them would be a misconfiguration the canary probe still catches,
// because the canary uses a name outside this list.
var PlatformNames = []string{
	"SystemRoot", "windir", "SystemDrive",
	"USERPROFILE", "HOMEDRIVE", "HOMEPATH",
	"APPDATA", "LOCALAPPDATA", "ProgramData",
	"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
	"CommonProgramFiles", "CommonProgramFiles(x86)", "CommonProgramW6432",
	"TEMP", "TMP",
	"PATHEXT", "COMSPEC",
	"USERNAME", "USERDOMAIN", "COMPUTERNAME",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "OS",
}
