package mcpinit

import (
	"strings"
	"testing"
	"time"
)

// TestRenderSessionContextAtReportsUnparseableValidityStamp: a row kept at T
// whose stored validity stamp cannot be read is disclosed in the historical
// block rather than rendered with no bound and no note.
func TestRenderSessionContextAtReportsUnparseableValidityStamp(t *testing.T) {
	at := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	dir := validityStore(t, at, []validityRow{
		{id: "U1", content: "an unparseable validity row", from: "sometime last spring"},
	})

	block := RenderSessionContextAt(dir, &at)
	if block == "" {
		t.Fatal("the historical block is empty")
	}
	want := "validity_unparseable: row U1 has a validity value Ghost cannot read («sometime last spring»), treated as unset"
	if !strings.Contains(block, want) {
		t.Errorf("the block does not disclose the unreadable validity stamp %q:\n%s", want, block)
	}
	if !strings.Contains(block, "an unparseable validity row") {
		t.Errorf("the row with the unreadable stamp was not kept:\n%s", block)
	}
}
