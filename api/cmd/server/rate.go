package main

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

type rateEntry struct {
	count int
	until time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	entries map[string]rateEntry
	calls   int
}

const (
	maxRateEntries    = 100_000
	maxIdentityLength = 320
)

func newRateLimiter() *rateLimiter { return &rateLimiter{entries: make(map[string]rateEntry)} }

// shortcut: limits are per API process; replace with shared storage before scaling beyond one instance.
func (l *rateLimiter) allow(r *http.Request, identity string, limit int) bool {
	now := time.Now()
	ipKey := r.URL.Path + "|" + clientIP(r)
	normalized := ""
	if identity != "" && len(identity) <= maxIdentityLength {
		normalized = strings.ToLower(strings.TrimSpace(identity))
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.calls%128 == 0 {
		l.removeExpired(now)
	}
	ipEntry, exists := l.entries[ipKey]
	if !exists {
		if !l.makeRoom(now) {
			return false
		}
		ipEntry.until = now.Add(15 * time.Minute)
	} else if !now.Before(ipEntry.until) {
		ipEntry = rateEntry{until: now.Add(15 * time.Minute)}
	}
	ipEntry.count++
	l.entries[ipKey] = ipEntry
	if ipEntry.count > limit {
		return false
	}
	if normalized == "" {
		return true
	}

	identityKey := ipKey + "|" + normalized
	identityEntry, exists := l.entries[identityKey]
	if !exists {
		if !l.makeRoom(now) {
			return false
		}
		identityEntry.until = now.Add(15 * time.Minute)
	} else if !now.Before(identityEntry.until) {
		identityEntry = rateEntry{until: now.Add(15 * time.Minute)}
	}
	identityEntry.count++
	l.entries[identityKey] = identityEntry
	return identityEntry.count <= limit
}

func (l *rateLimiter) makeRoom(_ time.Time) bool {
	return len(l.entries) < maxRateEntries
}

func (l *rateLimiter) removeExpired(now time.Time) {
	for key, entry := range l.entries {
		if !now.Before(entry.until) {
			delete(l.entries, key)
		}
	}
}

func (a *app) rateAllowed(w http.ResponseWriter, r *http.Request, identity string, limit int) bool {
	if a.rates.allow(r, identity, limit) {
		return true
	}
	w.Header().Set("Retry-After", "900")
	writeError(w, http.StatusTooManyRequests, "rate_limited", "Слишком много запросов. Попробуйте позже")
	return false
}
