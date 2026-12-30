package brief

import (
	"runtime"
	"strings"
	"testing"
)

// Dynamic mapping of a large string must avoid costly date parsing.
func TestIndexing_LargeStringIsNotDateParsed(t *testing.T) {
	big := strings.Repeat("word ", 4<<20) // 20 MB
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fields := (&esShardMap{mappings: map[string]any{}}).fieldsFor(map[string]any{"body": big, "at": "2026-12-07T10:00:00Z"})
	runtime.ReadMemStats(&after)
	if fields["body"] == nil || fields["body"].Type != "text" || fields["at"] == nil || fields["at"].Type != "date" {
		t.Fatalf("dynamic mapping: %v", fields)
	}
	// mapping alone (no analysis) of a 20 MB field: well under one copy
	// per layout tried
	if got := after.TotalAlloc - before.TotalAlloc; got > 3*uint64(len(big)) {
		t.Fatalf("mapping a %d MB string allocated %d MB", len(big)>>20, got>>20)
	}
}
