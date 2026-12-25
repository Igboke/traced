package memory

// expiryEntry is a lazily validated eviction deadline for one trace.
// at is the trace's relevantStart: root.start_time when rooted, otherwise the latest span's
// start_time for an orphan. Entries whose at is strictly less than the cutoff are expired.
type expiryEntry struct {
	at      int64
	traceID string
}

type expiryHeap []expiryEntry

func (h expiryHeap) Len() int { return len(h) }

func (h expiryHeap) Less(i, j int) bool {
	if h[i].at != h[j].at {
		return h[i].at < h[j].at
	}
	return h[i].traceID < h[j].traceID
}

func (h expiryHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *expiryHeap) Push(x any) {
	*h = append(*h, x.(expiryEntry))
}

func (h *expiryHeap) Pop() any {
	old := *h
	n := len(old)
	entry := old[n-1]
	*h = old[:n-1]
	return entry
}
