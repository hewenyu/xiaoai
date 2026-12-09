package router

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxSessionIDLen       = 256
	DefaultStickyCapacity = 10000
)

func NormalizeSessionID(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	if len(sessionID) <= MaxSessionIDLen && utf8.ValidString(sessionID) && !containsControl(sessionID) {
		return sessionID
	}
	sum := sha256.Sum256([]byte(sessionID))
	return hex.EncodeToString(sum[:])
}

func containsControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

type stickyKey struct {
	group   string
	session string
}

type stickyEntry struct {
	key      stickyKey
	endpoint EndpointKey
	expires  time.Time
}

type StickyCache struct {
	mu       sync.Mutex
	capacity int
	entries  map[stickyKey]*list.Element
	order    *list.List
}

func NewStickyCache(capacity int) *StickyCache {
	if capacity <= 0 {
		capacity = DefaultStickyCapacity
	}
	return &StickyCache{
		capacity: capacity,
		entries:  make(map[stickyKey]*list.Element),
		order:    list.New(),
	}
}

func (c *StickyCache) Bind(groupAlias, sessionID string, endpoint EndpointKey, now time.Time, ttl time.Duration) {
	session := NormalizeSessionID(sessionID)
	if session == "" || ttl <= 0 {
		return
	}
	key := stickyKey{group: groupAlias, session: session}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		entry := el.Value.(*stickyEntry)
		entry.endpoint, entry.expires = endpoint, now.Add(ttl)
		c.order.MoveToBack(el)
		return
	}
	for front := c.order.Front(); front != nil; front = c.order.Front() {
		entry := front.Value.(*stickyEntry)
		if entry.expires.After(now) && c.order.Len() < c.capacity {
			break
		}
		c.order.Remove(front)
		delete(c.entries, entry.key)
	}
	c.entries[key] = c.order.PushBack(&stickyEntry{key: key, endpoint: endpoint, expires: now.Add(ttl)})
}

func (c *StickyCache) Lookup(groupAlias, sessionID string, now time.Time) (EndpointKey, bool) {
	session := NormalizeSessionID(sessionID)
	if session == "" {
		return "", false
	}
	key := stickyKey{group: groupAlias, session: session}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[key]
	if !ok {
		return "", false
	}
	entry := el.Value.(*stickyEntry)
	if !entry.expires.After(now) {
		c.order.Remove(el)
		delete(c.entries, key)
		return "", false
	}
	return entry.endpoint, true
}

func (c *StickyCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
