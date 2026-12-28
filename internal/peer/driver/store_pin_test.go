package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
)

const nativeBody = "\x7fELF stored"

func writeStoreFixture(t *testing.T, path, body string) string {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(body), 0o755)); err != nil {
		t.Fatal(err)
	}
	return path
}

func storeSeat(t *testing.T, seat, command string) seatstore.Entry {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src, err := StoreSource(seat, command, "")
	if err != nil {
		t.Fatal(err)
	}
	s := &seatstore.Store{Root: filepath.Join(root, "peerrobots", "seats"), PathsFile: filepath.Join(root, "seat-paths.json")}
	st, err := s.Stage(seat, src)
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Keep("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: e.Dir()}) })
	return e
}

func thaw(t *testing.T, e seatstore.Entry) {
	t.Helper()
	for dir := filepath.Dir(e.CommandPath()); len(dir) >= len(e.Tree()); dir = filepath.Dir(dir) {
		if err := errors.Join(agyfreeze.Unfreeze(dir), os.Chmod(dir, 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	for name := range e.Files {
		if err := agyfreeze.Unfreeze(filepath.Join(e.Tree(), name)); err != nil {
			t.Fatal(err)
		}
	}
}

func wantStoredChanged(t *testing.T, err error) {
	t.Helper()
	var refusal *SeatBinaryError
	if !errors.As(err, &refusal) || refusal.Reason != SeatBinaryStoredChanged {
		t.Fatalf("err = %v, want %s", err, SeatBinaryStoredChanged)
	}
}

func TestStoredNativeSeatRunsOnlyWithItsOwnBytes(t *testing.T) {
	e := storeSeat(t, "claude", writeStoreFixture(t, filepath.Join(t.TempDir(), "claude"), nativeBody))
	pinned, err := PinNativeSeatExecutable("claude", e.CommandPath(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.SHA256() != e.SHA256() {
		t.Fatal("the staged copy is not the stored one")
	}
	if err := pinned.Close(); err != nil {
		t.Fatal(err)
	}

	thaw(t, e)
	writeStoreFixture(t, e.CommandPath(), nativeBody+" updated")
	_, err = PinNativeSeatExecutable("claude", e.CommandPath(), nil)
	wantStoredChanged(t, err)

	if runtime.GOOS == "windows" {
		return
	}
	outside := writeStoreFixture(t, filepath.Join(t.TempDir(), "claude"), nativeBody+" elsewhere")
	if err := errors.Join(os.Remove(e.CommandPath()), os.Symlink(outside, e.CommandPath())); err != nil {
		t.Fatal(err)
	}
	_, err = PinNativeSeatExecutable("claude", e.CommandPath(), nil)
	wantStoredChanged(t, err)
}

func TestStoredCodexChecksTheWholeLayout(t *testing.T) {
	root, exe, rg := t.TempDir(), "codex", "rg"
	if runtime.GOOS == "windows" {
		exe, rg = "codex.exe", "rg.exe"
	}
	command := writeStoreFixture(t, filepath.Join(root, "bin", exe), nativeBody)
	writeStoreFixture(t, filepath.Join(root, "codex-package.json"), "{}")
	writeStoreFixture(t, filepath.Join(root, "codex-path", rg), nativeBody)
	writeStoreFixture(t, filepath.Join(root, "codex-resources", "note"), "x")
	e := storeSeat(t, "codex", command)
	if len(e.Files) != 4 {
		t.Fatalf("stored %v, want the whole layout", e.Files)
	}
	pinned, err := PinCodexSeatExecutable(e.CommandPath(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pinned.Close(); err != nil {
		t.Fatal(err)
	}
	thaw(t, e)
	helper := filepath.Join(e.Tree(), "codex-path", rg)
	if err := errors.Join(agyfreeze.Unfreeze(filepath.Dir(helper)), agyfreeze.Unfreeze(helper)); err != nil {
		t.Fatal(err)
	}
	writeStoreFixture(t, helper, nativeBody+" updated")
	_, err = PinCodexSeatExecutable(e.CommandPath(), nil)
	wantStoredChanged(t, err)
}

func TestStoreSourceRefusesWhatCouldNotRun(t *testing.T) {
	script := writeStoreFixture(t, filepath.Join(t.TempDir(), "claude"), "#!/bin/sh\n")
	for _, seat := range []string{"claude", "gemini", "codex", "copilot"} {
		var refusal *SeatBinaryError
		if _, err := StoreSource(seat, script, ""); !errors.As(err, &refusal) || refusal.Reason != SeatBinaryShim {
			t.Errorf("%s: err = %v, want a shim refusal", seat, err)
		}
	}
}

func TestStoreSourceTakesTheWholeCopilotPackage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "copilot")
	writeStoreFixture(t, filepath.Join(root, "package.json"), `{"name":"@github/copilot"}`)
	entry := writeStoreFixture(t, filepath.Join(root, "dist", "index.js"), "#!/usr/bin/env node\n")
	node := writeStoreFixture(t, filepath.Join(t.TempDir(), "node"), nativeBody)
	src, err := StoreSource("copilot", entry, node)
	if err != nil {
		t.Fatal(err)
	}
	if src.Command != "dist/index.js" || filepath.Base(src.Dir) != "copilot" || src.Node == "" {
		t.Fatalf("source = %+v", src)
	}
}

func TestStoredMacOSAppIsKeptAndCheckedWhole(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS seats ship as app bundles")
	}
	bundle := filepath.Join(t.TempDir(), "claude.app")
	native := filepath.Join(bundle, "Contents", "MacOS", "seat")
	if err := os.MkdirAll(filepath.Dir(native), 0o755); err != nil {
		t.Fatal(err)
	}
	signFixtureApp(t, bundle, native)
	e := storeSeat(t, "claude", native)
	if len(e.Files) != 3 {
		t.Fatalf("stored %v, want the whole app", e.Files)
	}
	pinned, err := PinNativeSeatExecutable("claude", e.CommandPath(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(pinned.Path())), "Info.plist")); err != nil || pinned.SHA256() != e.SHA256() {
		t.Fatalf("the pinned copy is not the stored app: %v", err)
	}
	if out, err := exec.Command(pinned.Path(), "-test.run=^$").CombinedOutput(); err != nil {
		t.Fatalf("the stored app does not run: %v: %s", err, out)
	}
	if err := pinned.Close(); err != nil {
		t.Fatal(err)
	}
	thaw(t, e)
	writeStoreFixture(t, filepath.Join(e.Tree(), "Contents", "Info.plist"), "changed")
	_, err = PinNativeSeatExecutable("claude", e.CommandPath(), nil)
	wantStoredChanged(t, err)
}

func codexLayout(t *testing.T) (command, helper string) {
	t.Helper()
	root, exe, rg := t.TempDir(), "codex", "rg"
	if runtime.GOOS == "windows" {
		exe, rg = "codex.exe", "rg.exe"
	}
	writeStoreFixture(t, filepath.Join(root, "codex-package.json"), "{}")
	writeStoreFixture(t, filepath.Join(root, "codex-path", rg), nativeBody)
	writeStoreFixture(t, filepath.Join(root, "codex-resources", agyfreeze.OwnerFile), "Codex's own")
	return writeStoreFixture(t, filepath.Join(root, "bin", exe), nativeBody), "codex-path/" + rg
}

func pinCodexOnce(t *testing.T, command string) {
	t.Helper()
	pinned, err := PinCodexSeatExecutable(command, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pinned.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestACodexSavedFromACheckedCopyRunsAgain(t *testing.T) {
	command, _ := codexLayout(t)
	checked, err := PinCodexSeatExecutable(command, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := storeSeat(t, "codex", checked.Path())
	if err := checked.Close(); err != nil {
		t.Fatal(err)
	}
	if len(e.Files) != 4 || e.Files[agyfreeze.OwnerFile] != "" {
		t.Errorf("saved %v, want the four files that Codex came with", e.Files)
	}
	pinCodexOnce(t, e.CommandPath())
}

func addMarker(t *testing.T, e seatstore.Entry) seatstore.Entry {
	t.Helper()
	thaw(t, e)
	writeStoreFixture(t, filepath.Join(e.Tree(), agyfreeze.OwnerFile), "4242")
	files, err := agyfreeze.HashTree(e.Tree())
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.New()
	fmt.Fprintf(id, "peer-seat-v1\x00%s\x00\x00", e.Command)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(id, "%s\x00%s\x00", name, files[name])
	}
	dir := e.Dir()
	e.Files, e.ID = files, hex.EncodeToString(id.Sum(nil))
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	marked := filepath.Join(filepath.Dir(dir), e.ID)
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "entry.json"), raw, 0o600), os.Rename(dir, marked)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: marked}) })
	got, err := seatstore.Load(marked)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestACodexSavedWithTheMarkerRunsOnlyWithItsOwnFiles(t *testing.T) {
	command, helper := codexLayout(t)
	e := addMarker(t, storeSeat(t, "codex", command))
	if e.Files[agyfreeze.OwnerFile] == "" {
		t.Fatal("the saved copy has no marker")
	}
	pinCodexOnce(t, e.CommandPath())
	writeStoreFixture(t, filepath.Join(e.Tree(), agyfreeze.OwnerFile), "another run")
	pinCodexOnce(t, e.CommandPath())

	refused := func(what string) {
		t.Helper()
		pinned, err := PinCodexSeatExecutable(e.CommandPath(), nil)
		if err == nil {
			_ = pinned.Close()
			t.Fatalf("a saved copy with %s ran", what)
		}
		wantStoredChanged(t, err)
	}
	for _, name := range []string{helper, "codex-resources/" + agyfreeze.OwnerFile} {
		path := filepath.Join(e.Tree(), filepath.FromSlash(name))
		old, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeStoreFixture(t, path, "changed")
		refused("another " + name)
		writeStoreFixture(t, path, string(old))
	}
	if err := agyfreeze.Unfreeze(filepath.Join(e.Tree(), "codex-resources")); err != nil {
		t.Fatal(err)
	}
	added := writeStoreFixture(t, filepath.Join(e.Tree(), "added"), "x")
	refused("an added file")
	if err := errors.Join(os.Remove(added), os.Remove(filepath.Join(e.Tree(), "codex-resources", agyfreeze.OwnerFile))); err != nil {
		t.Fatal(err)
	}
	refused("a missing file")
}
