package main

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// An over-cap merge is stored clamped, so the drop guard must judge its sources
// against the clamped text. It used to score the unclamped proposal, pass both
// sources, and then let the replace delete them after clamping cut them out of
// the stored row.
func TestReflectOverCapMergeRetainsSourcesCutFromProposal(t *testing.T) {
	const project = "overcapmergez"
	const contentA = "the quasar relay pinpoints the secret vault door"
	const contentB = "the nebula worker restarts on config change"
	merged := strings.Repeat("filler ", 1200) + contentA + " and " + contentB

	dataHome, _, stderr := reflectReductionRoundRows(t, project, []memory.Memory{
		{Category: "fact", Source: "mcp", Importance: 0.6, Content: contentA},
		{Category: "fact", Source: "mcp", Importance: 0.6, Content: contentB},
	}, func(ids []string) []string {
		return []string{"merge " + ids[0] + "," + ids[1] + " -> " + merged}
	})
	if !strings.Contains(stderr, "WARNING: 2 memory(ies) had no surviving merge target") {
		t.Fatalf("the drop guard did not flag the sources cut from the clamped merge; stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "retained 2 verbatim") {
		t.Fatalf("the drop guard did not retain the cut sources; stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "1 consolidation memory content(s) exceeded the 8000-byte cap") {
		t.Fatalf("the merged proposal was not clamped with a warning; stderr:\n%s", stderr)
	}
	if got := readColumn(t, dataHome, `SELECT count(*) FROM memories WHERE project_id = ? AND resolved_at IS NULL`, project); got != "3" {
		t.Errorf("live rows = %s, want 3 (the clamped merge and both retained sources)", got)
	}
	for _, content := range []string{contentA, contentB} {
		if got := readColumn(t, dataHome, `SELECT count(*) FROM memories WHERE project_id = ? AND resolved_at IS NULL AND content = ?`, project, content); got != "1" {
			t.Errorf("live rows with source text %q = %s, want 1", content, got)
		}
	}
	if got := readColumn(t, dataHome,
		`SELECT count(*) FROM memories WHERE project_id = ? AND resolved_at IS NULL AND content LIKE ? AND content NOT LIKE ?`,
		project, "%"+memory.TruncationMarker()+"%", "%"+contentA+"%"); got != "1" {
		t.Errorf("stored clamped merge without source text = %s, want 1", got)
	}
}
