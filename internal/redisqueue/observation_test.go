package redisqueue

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestUsageObservationCoversBacklogAndInFlightDelivery(t *testing.T) {
	withEnabledQueue(t, func() {
		Enqueue([]byte("backlog"))
		_, unsubscribe := SubscribeUsage()
		defer unsubscribe()
		Enqueue([]byte("in flight"))
		if !BeginObservation() || BeginObservation() {
			t.Fatal("observation did not acquire exclusive ownership")
		}
		PopOldest(1)
		Enqueue([]byte("during hold"))
		want := make([]string, 0, 3)
		for _, s := range []string{"backlog", "in flight", "during hold"} {
			want = append(want, fmt.Sprintf("%x", sha256.Sum256([]byte(s))))
		}
		if got := EndObservation(); !slices.Equal(got, want) {
			t.Fatalf("proof = %v, want %v", got, want)
		}
		if EndObservation() != nil {
			t.Fatal("collected proof twice")
		}
	})
}

func TestUsageObservationRejectsOverflowAndQueueReset(t *testing.T) {
	withEnabledQueue(t, func() {
		if !BeginObservation() {
			t.Fatal("could not begin observation")
		}
		for range maxObserved + 1 {
			Enqueue([]byte("overflow"))
		}
		if EndObservation() != nil {
			t.Fatal("oversized proof was accepted")
		}
		PopOldest(maxObserved + 1)
		if !BeginObservation() {
			t.Fatal("could not begin second observation")
		}
		SetEnabled(false)
		SetEnabled(true)
		if EndObservation() != nil {
			t.Fatal("proof survived a queue reset")
		}
	})
}

func TestUsageObservationTakesOneCopyOfQueuedLastAndIgnoresExpiredProof(t *testing.T) {
	withEnabledQueue(t, func() {
		Enqueue([]byte("latest queued"))
		if !BeginObservation() {
			t.Fatal("could not begin observation")
		}
		if got := EndObservation(); len(got) != 1 {
			t.Fatalf("got %d hashes for one queued delivery, want 1", len(got))
		}
		PopOldest(1)
		global.mu.Lock()
		global.delivered[0].at = time.Now().Add(-time.Duration(maxRetentionSeconds+1) * time.Second)
		global.mu.Unlock()
		if !BeginObservation() {
			t.Fatal("could not begin observation")
		}
		if got := EndObservation(); got == nil || len(got) != 0 {
			t.Fatalf("expired proof or invalid observation: %v", got)
		}
	})
}

func TestUsageFallsBackToQueueWhenTheOnlySubscriberIsFull(t *testing.T) {
	withEnabledQueue(t, func() {
		_, unsubscribe := SubscribeUsage()
		defer unsubscribe()
		for range usageSubscriberBuffer - 1 {
			Enqueue([]byte("fill"))
		}
		Enqueue([]byte("overflow fallback"))
		if got := PopOldest(2); len(got) != 1 || string(got[0]) != "overflow fallback" {
			t.Fatalf("queue = %q, want overflow fallback", got)
		}
	})
}

func TestUsageObservationCoversRecentPoppedAndSubscribedBatches(t *testing.T) {
	withEnabledQueue(t, func() {
		for _, s := range []string{"pop-one", "pop-two"} {
			Enqueue([]byte(s))
		}
		PopOldest(2)
		_, unsubscribe := SubscribeUsage()
		defer unsubscribe()
		for _, s := range []string{"push-one", "push-two"} {
			Enqueue([]byte(s))
		}
		if !BeginObservation() {
			t.Fatal("no observation")
		}
		got := EndObservation()
		if len(got) != 4 {
			t.Fatalf("observed %d of 4 recently delivered records", len(got))
		}
		for range maxObserved {
			Enqueue([]byte("overflow"))
		}
		if !BeginObservation() || EndObservation() != nil {
			t.Fatal("accepted incomplete delivery evidence")
		}
	})
}
