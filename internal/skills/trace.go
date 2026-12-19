package skills

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type TraceEntry struct {
	Time       string `json:"time"`
	Tool       string `json:"tool"`
	Summary    string `json:"summary"`
	URL        string `json:"url,omitempty"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

// TraceRecorder maintains a lightweight in-memory ring buffer of MCP actions for
// Cold -> Hot skill distillation while scrubbing accidental API keys / private keys.
type TraceRecorder struct {
	mu      sync.Mutex
	maxLen  int
	entries []TraceEntry
}

func NewTraceRecorder(maxLen int) *TraceRecorder {
	if maxLen <= 0 {
		maxLen = 80
	}
	return &TraceRecorder{maxLen: maxLen}
}

func scrubTraceText(s string) string {
	for _, re := range leakPatterns {
		s = re.ReplaceAllString(s, "[REDACTED]")
	}
	if len(s) > 180 {
		s = s[:180] + "…"
	}
	return s
}

func (r *TraceRecorder) Record(tool, summary, url string, ok bool, errMsg string, dur time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := TraceEntry{
		Time:       time.Now().Format("15:04:05"),
		Tool:       tool,
		Summary:    scrubTraceText(summary),
		URL:        scrubTraceText(url),
		OK:         ok,
		Error:      scrubTraceText(errMsg),
		DurationMs: dur.Milliseconds(),
	}
	r.entries = append(r.entries, e)
	if len(r.entries) > r.maxLen {
		r.entries = r.entries[len(r.entries)-r.maxLen:]
	}
}

func (r *TraceRecorder) Entries() []TraceEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]TraceEntry(nil), r.entries...)
}

func (r *TraceRecorder) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = nil
}

func (r *TraceRecorder) Format() string {
	entries := r.Entries()
	if len(entries) == 0 {
		return "(no actions recorded in this session yet)"
	}
	var b strings.Builder
	for i, e := range entries {
		status := "OK"
		if !e.OK {
			status = "ERR"
		}
		fmt.Fprintf(&b, "%2d. [%s] %s (%dms) %s — %s", i+1, e.Time, status, e.DurationMs, e.Tool, e.Summary)
		if e.URL != "" {
			fmt.Fprintf(&b, " @ %s", e.URL)
		}
		if e.Error != "" {
			fmt.Fprintf(&b, " | err: %s", e.Error)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}
