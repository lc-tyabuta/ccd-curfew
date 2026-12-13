package daemon

import (
	"sort"
	"time"

	"github.com/lc-tyabuta/ccd-curfew/internal/model"
	"github.com/lc-tyabuta/ccd-curfew/internal/state"
)

const reclaimRetention = 30 * 24 * time.Hour

type reclaimSample struct {
	pssKiB  int64
	hasPSS  bool
	swapKiB int64
	hasSwap bool
}

type reclaimBucket struct {
	minute                  int64
	cleared                 int
	pssKiB, swapKiB         int64
	pssMissing, swapMissing int
}

// reclaimTracker is presentation-only state owned by the service goroutine.
// Delivery and eligibility code never consult it.
type reclaimTracker struct {
	available   bool
	startedBoot time.Duration
	startedWall time.Time
	pending     map[state.IdentityKey]reclaimSample
	buckets     []reclaimBucket
}

func newReclaimTracker(bootNow time.Duration, wallNow time.Time, bootErr error) *reclaimTracker {
	tracker := &reclaimTracker{}
	if bootErr == nil {
		tracker.start(bootNow, wallNow)
	}
	return tracker
}

// start begins tracking at the first readable boot clock, which may follow an
// unreadable clock at service start. Automation cannot commit an intent while
// the clock is unreadable, so no clearance precedes the first readable owner
// scan. A started tracker keeps its original start.
func (t *reclaimTracker) start(bootNow time.Duration, wallNow time.Time) {
	if t == nil || t.available {
		return
	}
	t.available = true
	t.startedBoot = bootNow
	t.startedWall = wallNow
	t.pending = make(map[state.IdentityKey]reclaimSample)
}

func (t *reclaimTracker) committed(key state.IdentityKey, process model.ProcessInfo) {
	if t == nil || !t.available {
		return
	}
	t.pending[key] = reclaimSample{
		pssKiB: process.PSSKiB, hasPSS: process.HasPSS,
		swapKiB: process.SwapKiB, hasSwap: process.HasSwap,
	}
}

func (t *reclaimTracker) cleared(key state.IdentityKey, bootNow time.Duration) {
	if t == nil || !t.available {
		return
	}
	sample, exists := t.pending[key]
	if !exists {
		return
	}
	delete(t.pending, key)
	minute := int64(bootNow / time.Minute)
	index := sort.Search(len(t.buckets), func(index int) bool { return t.buckets[index].minute >= minute })
	if index == len(t.buckets) || t.buckets[index].minute != minute {
		t.buckets = append(t.buckets, reclaimBucket{})
		copy(t.buckets[index+1:], t.buckets[index:])
		t.buckets[index] = reclaimBucket{minute: minute}
	}
	bucket := &t.buckets[index]
	bucket.cleared++
	if sample.hasPSS {
		bucket.pssKiB += sample.pssKiB
	} else {
		bucket.pssMissing++
	}
	if sample.hasSwap {
		bucket.swapKiB += sample.swapKiB
	} else {
		bucket.swapMissing++
	}
	t.prune(bootNow)
}

func (t *reclaimTracker) drop(key state.IdentityKey) {
	if t != nil {
		delete(t.pending, key)
	}
}

func (t *reclaimTracker) reconcile(data state.Data) {
	if t == nil || !t.available {
		return
	}
	active := make(map[state.IdentityKey]struct{}, len(data.Records))
	for _, record := range data.Records {
		if record.Status == state.StatusIntentCommitted || record.Status == state.StatusSIGTERMSent {
			active[record.Identity] = struct{}{}
		}
	}
	for key := range t.pending {
		if _, exists := active[key]; !exists {
			delete(t.pending, key)
		}
	}
}

func (t *reclaimTracker) prune(bootNow time.Duration) {
	if t == nil || len(t.buckets) == 0 {
		return
	}
	cutoff := max(bootNow-reclaimRetention, 0)
	first := sort.Search(len(t.buckets), func(index int) bool {
		return time.Duration(t.buckets[index].minute)*time.Minute >= cutoff
	})
	if first > 0 {
		copy(t.buckets, t.buckets[first:])
		t.buckets = t.buckets[:len(t.buckets)-first]
	}
}

func (t *reclaimTracker) summary(bootNow time.Duration) model.ReclaimSummary {
	if t == nil || !t.available {
		return model.ReclaimSummary{}
	}
	t.prune(bootNow)
	return model.ReclaimSummary{
		Available: true, TrackingSince: t.startedWall,
		Last24h: t.window(bootNow, 24*time.Hour),
		Last7d:  t.window(bootNow, 7*24*time.Hour),
		Last30d: t.window(bootNow, reclaimRetention),
	}
}

func (t *reclaimTracker) window(bootNow, length time.Duration) model.ReclaimWindow {
	window := model.ReclaimWindow{PSSComplete: true, SwapComplete: true}
	start := max(bootNow-length, 0)
	start = max(start, t.startedBoot)
	for _, bucket := range t.buckets {
		if time.Duration(bucket.minute)*time.Minute < start {
			continue
		}
		window.Cleared += bucket.cleared
		window.PSSKiB += bucket.pssKiB
		window.SwapKiB += bucket.swapKiB
		window.PSSComplete = window.PSSComplete && bucket.pssMissing == 0
		window.SwapComplete = window.SwapComplete && bucket.swapMissing == 0
	}
	return window
}
