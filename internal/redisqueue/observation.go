package redisqueue

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

const maxObserved = 512
const deliveryWindow = 30 * time.Second

type delivery struct {
	at  time.Time
	sum [sha256.Size]byte
}

// Keeper batches more than one delivery per transaction. Check the entire
// recent tail of both the subscription and destructive pop transports.
func (q *queue) deliveredLocked(now time.Time, sum [sha256.Size]byte) {
	for len(q.delivered) > 0 && now.Sub(q.delivered[0].at) > deliveryWindow {
		q.delivered = q.delivered[1:]
	}
	if len(q.delivered) == maxObserved {
		q.overflowUntil = q.delivered[0].at.Add(deliveryWindow)
		q.delivered = q.delivered[1:]
	}
	q.delivered = append(q.delivered, delivery{now, sum})
}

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
	if len(items) > maxObserved || now.Before(global.overflowUntil) {
		global.observation = nil
		return true
	}

	for _, item := range items {
		global.observeLocked(sha256.Sum256(item.payload))
	}
	for i, item := range global.delivered {
		age := now.Sub(item.at)
		if age <= deliveryWindow || (i == len(global.delivered)-1 && age < time.Duration(retentionSeconds.Load())*time.Second) {
			global.observeLocked(item.sum)
		}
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
