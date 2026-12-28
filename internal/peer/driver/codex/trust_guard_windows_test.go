package codex

import (
	"runtime"
	"testing"
)

func TestTrustGuard_WindowsRevertsDriveLetterGrantForms(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows drive-letter and case-folding semantics")
	}
	g := &trustGuard{roots: []string{`C:\Users\you\Projects\peerrobots`}}
	before := "model = \"x\"\n"
	for name, header := range map[string]string{
		"literal": `[projects.'c:\users\you\projects\peerrobots']`,
		"basic":   `[projects."c:\\users\\you\\projects\\peerrobots"]`,
	} {
		t.Run(name, func(t *testing.T) {
			after := before + "\n" + header + "\ntrust_level = \"trusted\"\n"
			got, reverted := revertProjectTables(before, after, g.eligible)
			if len(reverted) != 1 || normalizeBlank(got) != normalizeBlank(before) {
				t.Fatalf("drive-letter grant not reverted: reverted=%v got=%q", reverted, got)
			}
		})
	}
}
