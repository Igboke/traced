package memory

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"traced/internal/domain"
)

// TestListBoundedSelectionMatchesFullSort exercises the bounded top-N heap against a
// brute-force full sort for many traces, limits, cutoffs and tie-breaks. The store has a
// non-power-of-two shard count to avoid relying on bitmask behaviours.
func TestListBoundedSelectionMatchesFullSort(t *testing.T) {
	const traces = 300
	store := NewStore(7)

	type expectedTrace struct {
		traceID   string
		startTime int64
	}
	all := make([]expectedTrace, 0, traces)
	for i := 0; i < traces; i++ {
		traceID := testTraceID(i + 1)
		// Only 7 distinct starts for 300 traces, so many ties exercise trace_id ordering.
		startMs := int64(1_000 + (i%7)*100)
		rootID := testSpanID(i + 1)
		root := testSpan(traceID, rootID, "", "checkout", fmt.Sprintf("op_%d", i),
			startMs, startMs+10, domain.StatusOK)
		child := testSpan(traceID, testSpanID(100_000+i), rootID, "payment", "authorise",
			startMs+1, startMs+5, domain.StatusOK)
		mustUpsert(t, store, child, root) // child first, root second
		all = append(all, expectedTrace{traceID: traceID, startTime: ms(startMs)})
	}
	// Hidden and expired decoys that must never affect total or selection.
	orphan := testSpan(testTraceID(9999), testSpanID(9999), testSpanID(9998), "inventory", "reserve_stock", 2_000, 2_010, domain.StatusOK)
	old := testSpan(testTraceID(9998), testSpanID(9998), "", "checkout", "old", -1_000, -900, domain.StatusOK)
	mustUpsert(t, store, orphan, old)

	int64Ptr := func(v int64) *int64 { return &v }
	cases := []struct {
		cutoff int64
		filter domain.ListFilter
	}{
		{0, domain.ListFilter{Limit: 1}},
		{0, domain.ListFilter{Limit: 2}},
		{0, domain.ListFilter{Limit: 20}},
		{0, domain.ListFilter{Limit: 100}},
		{0, domain.ListFilter{Limit: 300}},
		{0, domain.ListFilter{Limit: 1000}},
		{ms(1_300), domain.ListFilter{Limit: 20}},
		{ms(1_500), domain.ListFilter{Limit: 1000}},
		{0, domain.ListFilter{Limit: 20, After: int64Ptr(ms(1_100))}},
		{0, domain.ListFilter{Limit: 20, Before: int64Ptr(ms(1_300))}},
		{0, domain.ListFilter{Limit: 15, After: int64Ptr(ms(1_100)), Before: int64Ptr(ms(1_400))}},
		{ms(1_200), domain.ListFilter{Limit: 7, After: int64Ptr(ms(1_000)), Before: int64Ptr(ms(1_600))}},
		{0, domain.ListFilter{Limit: 20, After: int64Ptr(ms(9_000))}},
	}

	for _, tc := range cases {
		name := fmt.Sprintf("cutoff=%d/limit=%d/after=%v/before=%v", tc.cutoff, tc.filter.Limit, ptrString(tc.filter.After), ptrString(tc.filter.Before))
		t.Run(name, func(t *testing.T) {
			want := make([]expectedTrace, 0, len(all))
			for _, e := range all {
				if e.startTime < tc.cutoff {
					continue
				}
				if tc.filter.After != nil && e.startTime < *tc.filter.After {
					continue
				}
				if tc.filter.Before != nil && e.startTime >= *tc.filter.Before {
					continue
				}
				want = append(want, e)
			}
			sort.Slice(want, func(i, j int) bool {
				if want[i].startTime != want[j].startTime {
					return want[i].startTime > want[j].startTime
				}
				return want[i].traceID < want[j].traceID
			})
			wantTotal := len(want)
			if len(want) > tc.filter.Limit {
				want = want[:tc.filter.Limit]
			}

			// Repeat to sample Go's randomized map iteration order across shards.
			for run := 0; run < 5; run++ {
				got, total, err := store.List(context.Background(), domain.DefaultProjectID, tc.cutoff, tc.filter)
				if err != nil {
					t.Fatalf("List: %v", err)
				}
				if total != wantTotal {
					t.Fatalf("total = %d; want %d", total, wantTotal)
				}
				if len(got) != len(want) {
					t.Fatalf("len = %d; want %d", len(got), len(want))
				}
				for i := range want {
					if got[i].TraceID != want[i].traceID || got[i].StartTime != want[i].startTime {
						t.Fatalf("result[%d] = {%s %d}; want {%s %d}",
							i, got[i].TraceID, got[i].StartTime, want[i].traceID, want[i].startTime)
					}
				}
			}
		})
	}
}

func ptrString(v *int64) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprintf("%d", *v)
}
