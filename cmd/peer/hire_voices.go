package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const voiceNotesLimit = 64 << 10

var hireElectionGrace = 5 * time.Second

func spawnHireVoices(opts engage.HireOptions, mint *engage.HireMintResult, stderr *os.File, started func(id string, cmd *exec.Cmd)) int {
	spawned := 0
	for _, v := range mint.Voices {
		if v.Refused {
			fmt.Fprintf(stderr, "peer hire: voice %s was refused\n", v.EngagementID)
			continue
		}
		var watch []func(*exec.Cmd)
		if started != nil {
			watch = append(watch, func(cmd *exec.Cmd) { started(v.EngagementID, cmd) })
		}
		if err := spawnDetachedHireWorker(opts, v.EngagementID, watch...); err != nil {
			reportCLIError(stderr, "hire", fmt.Sprintf("voice %s could not start", v.EngagementID), err)
			terminalizeDetachedHireSpawnFailure(opts, v.EngagementID, err, stderr)
			continue
		}
		spawned++
	}
	return spawned
}

// hireVoicesAndWait starts the same workers as --detach and waits for them, so
// one id covers every attempt and closing the terminal stops none of them.
func hireVoicesAndWait(opts engage.HireOptions, launcher driver.Launcher, stderr *os.File) (*engage.HireResult, error) {
	mint, err := engage.MintHire(context.Background(), opts, launcher)
	if err != nil {
		return nil, err
	}
	id := mint.EngagementID
	workers := map[string]<-chan struct{}{}
	watch := func(id string, cmd *exec.Cmd) {
		exited := make(chan struct{})
		workers[id] = exited
		go func() {
			if cmd.Process != nil {
				_ = cmd.Wait()
			}
			close(exited)
		}()
	}
	if spawnHireVoices(opts, mint, stderr, watch) > 0 {
		writeLabelled(stderr,
			labelled{label: "hire", text: fmt.Sprintf("%s  %d attempts are running. They keep running if you close this.", id, len(mint.Voices))},
			labelled{label: "stop", text: "peer hire kill " + id, command: true})
	}
	if err := waitForHire(opts, id, workers); err != nil {
		return nil, err
	}
	for _, v := range mint.Voices {
		relayVoiceNotes(stderr, opts.EnvelopeRoot, v.EngagementID)
	}
	return engage.LoadParentHire(opts, id)
}

func waitForHire(opts engage.HireOptions, id string, workers map[string]<-chan struct{}) error {
	var ended time.Time
	for ; ; time.Sleep(waitPollInterval) {
		parent, err := registry.Load(opts.RegistryRoot, id)
		if err != nil {
			return err
		}
		if parent.State.Terminal() {
			return nil
		}
		if parent.GateClaimedAt != nil {
			at, err := time.Parse(time.RFC3339, *parent.GateClaimedAt)
			if err == nil && time.Since(at) > gate.JudgeTimeout+time.Minute {
				return fmt.Errorf("the judge stopped without an answer. The finished work is kept: peer hire harvest %s", id)
			}
			continue
		}
		running, err := closeLostVoices(opts, parent, workers)
		if err != nil {
			return err
		}
		switch {
		case running:
			ended = time.Time{}
		case ended.IsZero():
			ended = time.Now()
		case time.Since(ended) > hireElectionGrace:
			if err := pickHere(opts, id); err != nil {
				return err
			}
		}
	}
}

func closeLostVoices(opts engage.HireOptions, parent *registry.Row, workers map[string]<-chan struct{}) (running bool, err error) {
	for _, id := range parent.VoiceEngagementIDs {
		exited := false
		select {
		case <-workers[id]:
			exited = true
		default:
		}
		row, err := registry.Load(opts.RegistryRoot, id)
		if err != nil {
			return false, err
		}
		if row.State.Terminal() {
			continue
		}
		if exited || askChildAbandoned(opts.RegistryRoot, row) {
			terminalizeDetachedHireWorkerFailure(opts, id, errors.New("its worker is gone"), os.Stderr)
			continue
		}
		running = true
	}
	return running, nil
}

// pickHere is for a family whose last worker died before it could pick.
func pickHere(opts engage.HireOptions, id string) error {
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return err
	}
	saved, err := registry.Load(opts.RegistryRoot, id)
	if err != nil {
		return err
	}
	opts.Judge = savedHireJudge(saved, opts, os.Getenv)
	_, cause := finishParentHire(context.Background(), opts, events, id)
	if cause == nil {
		return nil
	}
	parent, err := registry.Load(opts.RegistryRoot, id)
	if err == nil && (parent.State.Terminal() || parent.GateClaimedBy != nil) {
		return nil
	}
	return cause
}

func relayVoiceNotes(stderr *os.File, envelopeRoot, id string) {
	data, err := os.ReadFile(filepath.Join(envelopeRoot, id+".stderr.log"))
	if err != nil {
		return
	}
	data, _, _ = bytes.Cut(data, []byte(detachedHireFailed))
	if len(data) > voiceNotesLimit {
		data = data[len(data)-voiceNotesLimit:]
	}
	writeAnswer(stderr, data)
}
