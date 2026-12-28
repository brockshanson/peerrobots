// Package watch is the fsnotify tailer for internal/peer/event's codec.
// It is a subpackage, not part of the parent, so that internal/peer/event
// stays dependency-free: the writer package is imported by every driver,
// the supervisor, engage, status, and harness, and putting fsnotify there
// would add it to all of their compile graphs for a type only
// cmd/peer-event-adapter and internal/adapter/server use. This package
// imports its parent for Event and DecodeEventStrict; the parent must
// never import this one back.
package watch

import (
	"bufio"
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// ErrorMetrics tracks error counts for observability.
type ErrorMetrics struct {
	ParseErrors     int64 `json:"parse_errors"`
	DroppedEvents   int64 `json:"dropped_events"`
	DuplicateEvents int64 `json:"duplicate_events"`
	ScannerErrors   int64 `json:"scanner_errors"`
	FileErrors      int64 `json:"file_errors"`
}

// Watcher monitors an events.jsonl file and broadcasts new events.
type Watcher struct {
	path         string
	file         *os.File
	offset       int64
	fsWatcher    *fsnotify.Watcher
	eventChan    chan event.Event
	stopChan     chan struct{}
	mu           sync.Mutex
	backlog      []event.Event
	seenEventIDs map[string]struct{}
	maxBacklog   int
	metrics      ErrorMetrics
	metricsMu    sync.Mutex
}

// NewWatcher creates a new file watcher for the given path.
func NewWatcher(path string, maxBacklog int) (*Watcher, error) {
	fsWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	w := &Watcher{
		path:         path,
		fsWatcher:    fsWatcher,
		eventChan:    make(chan event.Event, 100),
		stopChan:     make(chan struct{}),
		maxBacklog:   maxBacklog,
		backlog:      make([]event.Event, 0, maxBacklog),
		seenEventIDs: make(map[string]struct{}),
	}

	return w, nil
}

// Events returns the channel for receiving events.
func (w *Watcher) Events() <-chan event.Event {
	return w.eventChan
}

// Backlog returns a copy of the recent events backlog.
func (w *Watcher) Backlog() []event.Event {
	w.mu.Lock()
	defer w.mu.Unlock()
	result := make([]event.Event, len(w.backlog))
	copy(result, w.backlog)
	return result
}

// Metrics returns a copy of current error metrics.
func (w *Watcher) Metrics() ErrorMetrics {
	w.metricsMu.Lock()
	defer w.metricsMu.Unlock()
	return w.metrics
}

func (w *Watcher) incParseError(line string, err error) {
	w.metricsMu.Lock()
	w.metrics.ParseErrors++
	count := w.metrics.ParseErrors
	w.metricsMu.Unlock()
	log.Printf("Parse error #%d: %v (line: %.100s...)", count, err, line)
}

func (w *Watcher) incDroppedEvent() {
	w.metricsMu.Lock()
	w.metrics.DroppedEvents++
	count := w.metrics.DroppedEvents
	w.metricsMu.Unlock()
	if count%10 == 1 {
		log.Printf("Event dropped (total: %d) - channel full", count)
	}
}

func (w *Watcher) incDuplicateEvent() {
	w.metricsMu.Lock()
	w.metrics.DuplicateEvents++
	w.metricsMu.Unlock()
}

// Start begins watching the file.
func (w *Watcher) Start() error {
	if err := w.openAndReadExisting(); err != nil {
		log.Printf("Note: %v (will wait for file creation)", err)
	}

	dir := filepath.Dir(w.path)
	if dir == "" || dir == "." {
		dir = "."
	}

	if err := stateroot.MkdirAll(dir, 0755); err != nil {
		return err
	}

	if err := w.fsWatcher.Add(dir); err != nil {
		if w.file != nil {
			if err := w.fsWatcher.Add(w.path); err != nil {
				return err
			}
		}
	}

	go w.watchLoop()
	return nil
}

// Stop halts the watcher.
func (w *Watcher) Stop() {
	close(w.stopChan)
	w.fsWatcher.Close()
	if w.file != nil {
		w.file.Close()
	}
}

func (w *Watcher) openAndReadExisting() error {
	file, err := fsutil.OpenShared(w.path)
	if err != nil {
		return err
	}
	w.file = file

	newOffset, err := readEventsFrom(file, 0, w.addToBacklog, w.incParseError)
	if err != nil {
		w.metricsMu.Lock()
		w.metrics.ScannerErrors++
		w.metricsMu.Unlock()
		log.Printf("Scanner error: %v", err)
	}
	w.offset = newOffset
	return nil
}

func (w *Watcher) addToBacklog(ev event.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.addToBacklogLocked(ev)
}

// addToBacklogLocked adds an event to the backlog unless this file has already
// yielded its EventID. The seen set deliberately outlives the bounded display
// backlog: first occurrence in the file wins even when intervening events have
// evicted it. Blank IDs remain observable: without an identity there is no
// basis to call two records duplicates. It returns whether ev was admitted, so
// live delivery can make the same decision as the backlog.
// Caller must hold w.mu lock.
func (w *Watcher) addToBacklogLocked(ev event.Event) bool {
	if ev.EventID != "" {
		if _, seen := w.seenEventIDs[ev.EventID]; seen {
			w.incDuplicateEvent()
			return false
		}
		w.seenEventIDs[ev.EventID] = struct{}{}
	}
	w.backlog = append(w.backlog, ev)
	if len(w.backlog) > w.maxBacklog {
		w.backlog = w.backlog[len(w.backlog)-w.maxBacklog:]
	}
	return true
}

// resetFileStateLocked begins a new file-scoped deduplication epoch. Caller
// must hold w.mu lock. A truncation or replacement is a new JSONL file, so an
// event_id first seen in the prior file must not suppress its first occurrence
// in this one.
func (w *Watcher) resetFileStateLocked() {
	w.offset = 0
	w.seenEventIDs = make(map[string]struct{})
}

func (w *Watcher) watchLoop() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	absPath, _ := filepath.Abs(w.path)

	for {
		select {
		case <-w.stopChan:
			return

		case fsEvent, ok := <-w.fsWatcher.Events:
			if !ok {
				return
			}

			eventPath, _ := filepath.Abs(fsEvent.Name)

			if eventPath != absPath && filepath.Base(fsEvent.Name) != filepath.Base(w.path) {
				continue
			}

			if fsEvent.Has(fsnotify.Write) || fsEvent.Has(fsnotify.Create) {
				w.readNewLines()
			}

			if fsEvent.Has(fsnotify.Rename) || fsEvent.Has(fsnotify.Remove) {
				log.Printf("File rotated/removed, will reopen: %s", w.path)
				w.handleRotation()
			}

		case err, ok := <-w.fsWatcher.Errors:
			if !ok {
				return
			}
			log.Printf("Watcher error: %v", err)

		case <-ticker.C:
			w.readNewLines()
		}
	}
}

func (w *Watcher) handleRotation() {
	w.mu.Lock()
	if w.file != nil {
		w.file.Close()
		w.file = nil
	}
	w.resetFileStateLocked()
	w.mu.Unlock()

	w.readNewLines()
}

func (w *Watcher) readNewLines() {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file == nil {
		file, err := fsutil.OpenShared(w.path)
		if err != nil {
			return
		}
		w.file = file
		w.offset = 0
		w.readFromOffsetLocked()
		return
	}

	info, err := w.file.Stat()
	if err != nil {
		w.file.Close()
		w.file = nil
		w.resetFileStateLocked()
		return
	}

	if info.Size() < w.offset {
		w.file.Seek(0, io.SeekStart)
		w.resetFileStateLocked()
	}

	w.readFromOffsetLocked()
}

// Caller must hold w.mu lock.
func (w *Watcher) readFromOffsetLocked() {
	if w.file == nil {
		return
	}

	newOffset, err := readEventsFrom(w.file, w.offset, func(ev event.Event) {
		if !w.addToBacklogLocked(ev) {
			return
		}

		select {
		case w.eventChan <- ev:
		default:
			w.incDroppedEvent()
			select {
			case <-w.eventChan:
				w.eventChan <- ev
			default:
			}
		}
	}, w.incParseError)

	if err != nil {
		w.metricsMu.Lock()
		w.metrics.ScannerErrors++
		w.metricsMu.Unlock()
		log.Printf("Scanner error: %v", err)
	}

	w.offset = newOffset
}

func readEventsFrom(file *os.File, offset int64, onEvent func(event.Event), onParseErr func(line string, err error)) (int64, error) {
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return offset, err
	}

	reader := bufio.NewReaderSize(file, 64*1024)
	consumed := int64(0)

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			consumed += int64(len(line))
			trimmed := bytes.TrimRight(line, "\r\n")
			ev, decErr := event.DecodeEventStrict(trimmed)
			if decErr != nil {
				onParseErr(string(trimmed), decErr)
				continue
			}
			onEvent(ev)
			continue
		}

		if err != nil && err != io.EOF {
			return offset + consumed, err
		}
		break
	}

	return offset + consumed, nil
}
