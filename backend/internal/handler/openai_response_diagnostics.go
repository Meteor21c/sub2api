package handler

import (
	"sync"
	"time"
)

type openAIResponseDiagnosticKey struct {
	keyID int64
	hash  string
}

// A bounded, process-local observation, never a deduplication/billing gate.
type openAIResponseDiagnostics struct {
	mu        sync.Mutex
	recent    map[openAIResponseDiagnosticKey]time.Time
	nextSweep time.Time
}

func (d *openAIResponseDiagnostics) repeated(keyID int64, hash string, now time.Time) bool {
	if keyID <= 0 || hash == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.recent == nil {
		d.recent = make(map[openAIResponseDiagnosticKey]time.Time)
	}
	if !now.Before(d.nextSweep) {
		for key, expiry := range d.recent {
			if !now.Before(expiry) {
				delete(d.recent, key)
			}
		}
		d.nextSweep = now.Add(time.Minute)
	}
	k := openAIResponseDiagnosticKey{keyID, hash}
	repeat := now.Before(d.recent[k])
	if repeat || len(d.recent) < 2048 {
		d.recent[k] = now.Add(2 * time.Minute)
	}
	return repeat
}
