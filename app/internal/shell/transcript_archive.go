package shell

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Retention and archive limits for per-thread full transcript archives.
var (
	// archiveRetentionDuration bounds how long archived threads and their compressed history archives
	// are kept before automatic self-pruning (6 months = 180 days).
	archiveRetentionDuration = 180 * 24 * time.Hour
	// archivePruneInterval bounds how often the background reaper sweeps expired archived threads.
	archivePruneInterval = 6 * time.Hour
	// maxArchiveFileBytes caps a single thread's uncompressed JSONL archive on disk (64 MiB).
	maxArchiveFileBytes int64 = 64 << 20
)

const (
	defaultHistoryPageLimit = 500
	maxHistoryPageLimit     = 2000
	archiveScannerMaxBytes  = 4 << 20
)

// archiveDelta carries newly emitted transcript events awaiting append to a thread's JSONL archive.
type archiveDelta struct {
	Reset  bool
	Events []SessionEvent
}

// ThreadHistoryPage is one page of older archived events returned by SessionService.LoadThreadHistory.
type ThreadHistoryPage struct {
	ThreadID   string         `json:"threadId"`
	Events     []SessionEvent `json:"events"`
	HasMore    bool           `json:"hasMore"`
	OldestSeq  int64          `json:"oldestSeq"`
	TotalCount int            `json:"totalCount"`
}

func transcriptJSONLPath(dir, id string) string { return filepath.Join(dir, id+".jsonl") }
func transcriptGZPath(dir, id string) string    { return filepath.Join(dir, id+".jsonl.gz") }
func transcriptLegacyPath(dir, id string) string {
	return filepath.Join(dir, id+".json")
}

// parseTranscriptStem returns the thread ID stem for a transcript filename (.jsonl.gz, .jsonl, or .json), or "".
func parseTranscriptStem(name string) string {
	switch {
	case strings.HasSuffix(name, ".jsonl.gz"):
		return strings.TrimSuffix(name, ".jsonl.gz")
	case strings.HasSuffix(name, ".jsonl"):
		return strings.TrimSuffix(name, ".jsonl")
	case strings.HasSuffix(name, ".json"):
		return strings.TrimSuffix(name, ".json")
	default:
		return ""
	}
}

func hasTranscriptArchiveOnDisk(transcriptsDir, id string) bool {
	for _, p := range []string{
		transcriptJSONLPath(transcriptsDir, id),
		transcriptGZPath(transcriptsDir, id),
		transcriptLegacyPath(transcriptsDir, id),
	} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return true
		}
	}
	return false
}

// appendCoalescedArchiveEvent appends ev to buf, coalescing adjacent agent_chunk / thought_chunk events up to
// maxCoalescedChunkBytes so streaming deltas write compactly without losing any history.
func appendCoalescedArchiveEvent(buf []SessionEvent, ev SessionEvent) []SessionEvent {
	if ev.Kind == EvState || ev.Kind == EvClear {
		return buf
	}
	switch ev.Kind {
	case EvAgentChunk, EvThoughtChunk:
		if n := len(buf); n > 0 {
			last := &buf[n-1]
			if last.Kind == ev.Kind && last.SessionID == ev.SessionID &&
				len(last.Text)+len(ev.Text) <= maxCoalescedChunkBytes {
				last.Text += ev.Text
				last.Seq, last.Timestamp = ev.Seq, ev.Timestamp
				return buf
			}
		}
	}
	return append(buf, ev)
}

// compactArchiveEvents applies eventRing's chunk-coalescing and tool_update-merging rules across a full archive
// without applying any count or byte eviction cap.
func compactArchiveEvents(raw []SessionEvent) []SessionEvent {
	if len(raw) == 0 {
		return nil
	}
	out := make([]SessionEvent, 0, len(raw))
	for _, ev := range raw {
		switch ev.Kind {
		case EvState, EvClear:
			continue
		case EvAgentChunk, EvThoughtChunk:
			if n := len(out); n > 0 {
				last := &out[n-1]
				if last.Kind == ev.Kind && last.SessionID == ev.SessionID &&
					len(last.Text)+len(ev.Text) <= maxCoalescedChunkBytes {
					last.Text += ev.Text
					last.Seq, last.Timestamp = ev.Seq, ev.Timestamp
					continue
				}
			}
		case EvToolUpdate:
			merged := false
			for i := len(out) - 1; i >= 0; i-- {
				b := &out[i]
				if (b.Kind == EvToolCall || b.Kind == EvToolUpdate) && b.ToolCallID == ev.ToolCallID && b.SessionID == ev.SessionID {
					mergeTool(b, ev)
					merged = true
					break
				}
			}
			if merged {
				continue
			}
		}
		out = append(out, ev)
	}
	return out
}

// splitHotTail extracts the newest hot-window events fitting within (maxCount, maxBytes) and reports whether
// earlier compacted events exist before that hot tail.
func splitHotTail(compacted []SessionEvent, maxCount, maxBytes int) (tail []SessionEvent, hasEarlier bool) {
	if len(compacted) == 0 {
		return nil, false
	}
	r := newEventRingWithCaps(maxCount, maxBytes)
	r.load(compacted, false)
	tail = r.snapshot()
	hasEarlier = r.truncated || len(tail) < len(compacted)
	return tail, hasEarlier
}

func decodeJSONLStream(r io.Reader) ([]SessionEvent, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), archiveScannerMaxBytes)
	var out []SessionEvent
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev SessionEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			// Skip a torn trailing line from an unclean crash without discarding valid history.
			continue
		}
		if ev.Kind == "" || ev.Kind == EvState || ev.Kind == EvClear {
			continue
		}
		out = append(out, ev)
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return compactArchiveEvents(out), err
	}
	return compactArchiveEvents(out), nil
}

// readTranscriptArchive reads a thread's full compacted history from .jsonl, .jsonl.gz, or legacy .json.
func readTranscriptArchive(transcriptsDir, id string) (events []SessionEvent, legacyTruncated bool, found bool, err error) {
	jsonlPath := transcriptJSONLPath(transcriptsDir, id)
	if fh, oerr := os.Open(jsonlPath); oerr == nil {
		defer fh.Close()
		evs, derr := decodeJSONLStream(io.LimitReader(fh, maxArchiveFileBytes+archiveScannerMaxBytes))
		return evs, false, true, derr
	} else if !errors.Is(oerr, os.ErrNotExist) {
		return nil, false, false, oerr
	}

	gzPath := transcriptGZPath(transcriptsDir, id)
	if fh, oerr := os.Open(gzPath); oerr == nil {
		defer fh.Close()
		gzr, gerr := gzip.NewReader(fh)
		if gerr != nil {
			return nil, true, true, gerr
		}
		defer gzr.Close()
		evs, derr := decodeJSONLStream(io.LimitReader(gzr, maxArchiveFileBytes+archiveScannerMaxBytes))
		return evs, false, true, derr
	} else if !errors.Is(oerr, os.ErrNotExist) {
		return nil, false, false, oerr
	}

	legacyPath := transcriptLegacyPath(transcriptsDir, id)
	tf, lerr := readVersionedJSON[transcriptFile](legacyPath, maxTranscriptReadBytes, func(v transcriptFile) int { return v.Version })
	switch {
	case errors.Is(lerr, os.ErrNotExist):
		return nil, false, false, nil
	case lerr != nil:
		return nil, true, true, lerr
	case tf.ThreadID != "" && tf.ThreadID != id:
		return nil, true, true, errors.New("mismatched threadId in legacy transcript")
	default:
		return compactArchiveEvents(tf.Events), tf.Truncated, true, nil
	}
}

func writeJSONLFileAtomic(path string, events []SessionEvent) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	tmp, err := os.CreateTemp(dir, ".archive-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	bw := bufio.NewWriterSize(tmp, 64<<10)
	var written int64
	for _, ev := range events {
		if ev.Kind == EvState || ev.Kind == EvClear {
			continue
		}
		raw, merr := json.Marshal(ev)
		if merr != nil {
			continue
		}
		if maxArchiveFileBytes > 0 && written+int64(len(raw))+1 > maxArchiveFileBytes {
			break
		}
		if _, werr := bw.Write(raw); werr != nil {
			_ = tmp.Close()
			_ = os.Remove(name)
			return werr
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = tmp.Close()
			_ = os.Remove(name)
			return err
		}
		written += int64(len(raw)) + 1
	}
	if err := errors.Join(bw.Flush(), tmp.Close()); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// appendTranscriptArchive appends delta to transcripts/<id>.jsonl (migrating .jsonl.gz or legacy .json on first
// write, or truncating cleanly when delta.Reset is true).
func appendTranscriptArchive(transcriptsDir, id string, delta archiveDelta) error {
	if err := os.MkdirAll(transcriptsDir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(transcriptsDir, 0o700)

	jsonlPath := transcriptJSONLPath(transcriptsDir, id)
	gzPath := transcriptGZPath(transcriptsDir, id)
	legacyPath := transcriptLegacyPath(transcriptsDir, id)

	if delta.Reset {
		_ = os.Remove(gzPath)
		_ = os.Remove(legacyPath)
		return writeJSONLFileAtomic(jsonlPath, delta.Events)
	}
	if len(delta.Events) == 0 {
		return nil
	}

	// If no active .jsonl exists yet, migrate an existing .jsonl.gz or legacy .json into .jsonl first.
	if _, err := os.Stat(jsonlPath); errors.Is(err, os.ErrNotExist) {
		if existing, _, found, rerr := readTranscriptArchive(transcriptsDir, id); rerr == nil && found {
			combined := make([]SessionEvent, 0, len(existing)+len(delta.Events))
			combined = append(combined, existing...)
			combined = append(combined, delta.Events...)
			if werr := writeJSONLFileAtomic(jsonlPath, combined); werr != nil {
				return werr
			}
			_ = os.Remove(gzPath)
			_ = os.Remove(legacyPath)
			return nil
		}
	}

	fh, err := os.OpenFile(jsonlPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	_ = fh.Chmod(0o600)

	var curSize int64
	if fi, serr := fh.Stat(); serr == nil {
		curSize = fi.Size()
	}
	bw := bufio.NewWriterSize(fh, 32<<10)
	for _, ev := range delta.Events {
		if ev.Kind == EvState || ev.Kind == EvClear {
			continue
		}
		raw, merr := json.Marshal(ev)
		if merr != nil {
			continue
		}
		if maxArchiveFileBytes > 0 && curSize+int64(len(raw))+1 > maxArchiveFileBytes {
			break
		}
		if _, werr := bw.Write(raw); werr != nil {
			return werr
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
		curSize += int64(len(raw)) + 1
	}
	return bw.Flush()
}

// compressTranscriptArchive gzips a thread's full compacted transcript into transcripts/<id>.jsonl.gz and removes
// the uncompressed .jsonl and legacy .json files.
func compressTranscriptArchive(transcriptsDir, id string) error {
	jsonlPath := transcriptJSONLPath(transcriptsDir, id)
	gzPath := transcriptGZPath(transcriptsDir, id)
	legacyPath := transcriptLegacyPath(transcriptsDir, id)

	_, jsonlErr := os.Stat(jsonlPath)
	_, legacyErr := os.Stat(legacyPath)
	if errors.Is(jsonlErr, os.ErrNotExist) && errors.Is(legacyErr, os.ErrNotExist) {
		// Already compressed (or empty thread with no events on disk).
		return nil
	}

	events, _, found, err := readTranscriptArchive(transcriptsDir, id)
	if err != nil || !found {
		return err
	}

	if err := os.MkdirAll(transcriptsDir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(transcriptsDir, 0o700)

	tmp, err := os.CreateTemp(transcriptsDir, ".archive-gz-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	gzw := gzip.NewWriter(tmp)
	for _, ev := range events {
		if ev.Kind == EvState || ev.Kind == EvClear {
			continue
		}
		raw, merr := json.Marshal(ev)
		if merr != nil {
			continue
		}
		if _, werr := gzw.Write(raw); werr != nil {
			_ = gzw.Close()
			_ = tmp.Close()
			_ = os.Remove(name)
			return werr
		}
		if _, werr := gzw.Write([]byte{'\n'}); werr != nil {
			_ = gzw.Close()
			_ = tmp.Close()
			_ = os.Remove(name)
			return werr
		}
	}
	if err := errors.Join(gzw.Close(), tmp.Close()); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, gzPath); err != nil {
		_ = os.Remove(name)
		return err
	}
	_ = os.Remove(jsonlPath)
	_ = os.Remove(legacyPath)
	return nil
}

func removeTranscriptArchiveFiles(transcriptsDir, id string) error {
	var errs []error
	for _, p := range []string{
		transcriptLegacyPath(transcriptsDir, id),
		transcriptJSONLPath(transcriptsDir, id),
		transcriptGZPath(transcriptsDir, id),
	} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func sliceHistoryPage(threadID string, compacted []SessionEvent, beforeSeq int64, limit int) ThreadHistoryPage {
	if limit <= 0 {
		limit = defaultHistoryPageLimit
	}
	if limit > maxHistoryPageLimit {
		limit = maxHistoryPageLimit
	}
	end := len(compacted)
	if beforeSeq > 0 {
		end = 0
		for i, ev := range compacted {
			if ev.Seq < beforeSeq {
				end = i + 1
			}
		}
	}
	start := max(0, end-limit)
	page := make([]SessionEvent, end-start)
	copy(page, compacted[start:end])
	var oldest int64
	if len(page) > 0 {
		oldest = page[0].Seq
	}
	return ThreadHistoryPage{
		ThreadID:   threadID,
		Events:     page,
		HasMore:    start > 0,
		OldestSeq:  oldest,
		TotalCount: len(compacted),
	}
}
