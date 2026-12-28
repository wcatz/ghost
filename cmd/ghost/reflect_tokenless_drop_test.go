package main

import (
	"fmt"
	"testing"
)

// TestReflectBareDropOfTokenlessRowIsRetained: a row whose content has no
// indexable token ("to be") named in `drop <id> reason: obsolete`, without
// --allow-drops, is retained verbatim by the drop guard, so both live rows
// survive the apply (#2384). The guard used to skip such a row, and the replace
// deleted it while the accounting said every drop was audited.
func TestReflectBareDropOfTokenlessRowIsRetained(t *testing.T) {
	out := storeRound(t, "tokenless", []seedRow{
		{id: accountingID(41), createdAt: "2026-01-01 00:00:00", content: "to be"},
		{id: accountingID(42), createdAt: "2026-01-02 00:00:00", content: "the relay listens on port 3001"},
	}, func(ids []string) string {
		return fmt.Sprintf(`{"learned_context":"ctx","ops":["drop %s reason: obsolete","keep %s"]}`, accountingID(41), accountingID(42))
	})
	t.Logf("section:\n%s", out.section)

	deleted, passed := out.splitBySurvival()
	if len(deleted) != 0 {
		t.Fatalf("the store removed %v, want both live rows retained", deleted)
	}
	if len(passed) != 2 {
		t.Fatalf("the store kept %v, want both rows", passed)
	}
	if !resultCarries(out.result, "to be") {
		t.Errorf("the result does not carry the tokenless row verbatim")
	}
}
