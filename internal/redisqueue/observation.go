package redisqueue

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

const maxObserved = 512

// BeginObservation tracks delivery hashes for a maintenance handover.
func BeginObservation() bool {
	global.mu.Lock()
	defer global.mu.Unlock()
	if !Enabled() || global.observing {
		return false
	}
	now := time.Now()
	global.pruneLocked(now)
	global.observing = true
	global.observation = []string{}
	items := global.items[global.head:]
	if len(items) > maxObserved {
		global.observation = nil
		return true
	}

	for _, item := range items {
		global.observeLocked(sha256.Sum256(item.payload))
	}
	cutoff := now.Add(-time.Duration(retentionSeconds.Load()) * time.Second)
	// Include the latest delivery that might already be buffered by Keeper.
	if global.lastEnqueuedAt.After(cutoff) && (!global.lastQueued || len(items) == 0) {
		global.observeLocked(global.lastHash)
	}
	return true
}

// EndObservation returns nil if the proof was invalidated or exceeded its bound.
func EndObservation() []string {
	global.mu.Lock()
	defer global.mu.Unlock()
	hashes := global.observation
	global.observation = nil
	global.observing = false
	return hashes
}

func (q *queue) observeLocked(sum [sha256.Size]byte) {
	if q.observation == nil {
		return
	}
	if len(q.observation) == maxObserved {
		q.observation = nil
		return
	}
	q.observation = append(q.observation, hex.EncodeToString(sum[:]))
}
