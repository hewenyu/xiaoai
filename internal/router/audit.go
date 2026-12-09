package router

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	AuditLogCapacity = 200

	maxAuditFieldLen = 256
)

type AuditEntry struct {
	Time             time.Time
	RequestID        string
	GroupAlias       string
	Protocol         string
	SessionID        string
	ModelID          string
	ProviderTag      string
	Quantization     string
	Outcome          string
	Error            string
	StatusCode       int
	Attempts         int
	Hop              int
	DiscountRatio    float64
	Stream           bool
	TTFTMs           int64
	DurationMs       int64
	PromptTokens     int
	CompletionTokens int
}

type AuditLogRing struct {
	mu      sync.Mutex
	entries [AuditLogCapacity]AuditEntry
	next    int
	count   int
}

func NewAuditLogRing() *AuditLogRing { return &AuditLogRing{} }

func (r *AuditLogRing) Append(entry AuditEntry) {
	for _, field := range []*string{
		&entry.RequestID, &entry.GroupAlias, &entry.Protocol, &entry.SessionID, &entry.ModelID,
		&entry.ProviderTag, &entry.Quantization, &entry.Outcome, &entry.Error,
	} {
		*field = detachedPrefix(*field, maxAuditFieldLen)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[r.next] = entry
	r.next = (r.next + 1) % AuditLogCapacity
	if r.count < AuditLogCapacity {
		r.count++
	}
}

func (r *AuditLogRing) ListLogs() []AuditEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]AuditEntry, 0, r.count)
	for i := 1; i <= r.count; i++ {
		out = append(out, r.entries[(r.next-i+AuditLogCapacity)%AuditLogCapacity])
	}
	return out
}

func detachedPrefix(s string, maxLen int) string {
	if len(s) > maxLen {
		cut := maxLen
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.Clone(s)
}
