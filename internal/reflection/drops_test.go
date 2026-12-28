package reflection

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func mem(cat, content string) memory.Memory {
	return memory.Memory{Category: cat, Content: content}
}

// TestAuditGuardedDrops_FlagsDeletionWithoutMerge: a guarded-category input
// with no close survivor in the output must be flagged (issue #337, finding
// F3: the consolidator deleted bastion-port facts outright).
func TestAuditGuardedDrops_FlagsDeletionWithoutMerge(t *testing.T) {
	input := ReflectionInput{ExistingMemories: []memory.Memory{
		mem("gotcha", "SSH to the Hetzner bastion goes through port 2222, not 22"),
		mem("fact", "Production runs in region fsn1 behind Cloudflare"),
	}}
	result := ReflectionResult{Memories: []ReflectMemory{
		{Category: "fact", Content: "Production runs in region fsn1 behind Cloudflare"},
		{Category: "architecture", Content: "Orchestrator splits into ingest and billing services"},
	}}
	drops := AuditGuardedDrops(input, result)
	if len(drops) != 1 {
		t.Fatalf("want 1 dropped guarded memory, got %d: %+v", len(drops), drops)
	}
	if !strings.Contains(drops[0].Content, "bastion") {
		t.Fatalf("wrong drop flagged: %+v", drops[0])
	}
}

// TestAuditGuardedDrops_RetainsEveryCategory: the guard is not a category
// allowlist (#549). Under the old map only gotcha/dependency/preference/
// convention were audited, so an architecture or decision memory the
// consolidator simply omitted was deleted from the corpus unreported — the one
// loss an unattended --apply pass cannot be watched for. Every category is
// audited now, and a merged rewrite that preserves the input's substance still
// counts as a survivor, so retention does not duplicate it.
func TestAuditGuardedDrops_RetainsEveryCategory(t *testing.T) {
	const pattern = "Redis Streams consumer groups with explicit XACK"
	input := ReflectionInput{ExistingMemories: []memory.Memory{
		mem("architecture", "Orchestrator splits into ingest and billing services"),
		mem("decision", "Chose Postgres over DynamoDB because the ledger is append-only"),
		mem("pattern", pattern),
	}}
	// The consolidator kept one memory, folding the pattern into it, and
	// dropped the other two outright.
	result := ReflectionResult{Memories: []ReflectMemory{
		{Category: "pattern", Content: "Job consumption uses Redis Streams consumer groups with explicit XACK after handling"},
	}}

	drops := AuditGuardedDrops(input, result)
	if len(drops) != 2 {
		t.Fatalf("want 2 drops (architecture, decision), got %d: %+v", len(drops), drops)
	}
	flagged := map[string]bool{}
	for _, d := range drops {
		flagged[d.Category] = true
	}
	if !flagged["architecture"] || !flagged["decision"] {
		t.Fatalf("want the architecture and decision flagged, got %+v", drops)
	}
	if flagged["pattern"] {
		t.Fatalf("merged rewrite flagged as a drop: %+v", drops)
	}

	result.Memories = append(result.Memories, RetainGuardedDrops(drops)...)
	if remaining := AuditGuardedDrops(input, result); len(remaining) != 0 {
		t.Fatalf("retention left %d memories uncovered: %+v", len(remaining), remaining)
	}
	for _, m := range result.Memories {
		if m.Category == "pattern" && m.Content == pattern {
			t.Fatalf("surviving pattern re-added verbatim, so it is duplicated: %+v", m)
		}
	}
}

// TestAuditGuardedDrops_MergedInputIsJudgedAgainstItsOwnMerge: a merged source
// is scored against the text of the merge that folded it in. It used to be
// scored against the union of every output, which was sound before the
// pass-through existed — when the union was a handful of survivors — but is not
// now: the pass-through emits every id the response never named, so the union of
// a real result is the whole project's vocabulary and a source whose substance
// its own merge discarded passes on the strength of an unrelated memory sharing
// its words (#549).
//
// The merge text here carries both sources past the bar, so nothing is flagged.
func TestAuditGuardedDrops_MergedInputIsJudgedAgainstItsOwnMerge(t *testing.T) {
	ssh := memory.Memory{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA1", Category: "gotcha", Content: "bastion SSH from the office is firewalled, so use port 2222"}
	region := memory.Memory{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA2", Category: "fact", Content: "Production runs in region fsn1"}
	const merged = "bastion SSH from the office is firewalled, use port 2222, and production runs in region fsn1"
	input := ReflectionInput{ExistingMemories: []memory.Memory{ssh, region}}

	result := ReflectionResult{
		Memories: []ReflectMemory{{Category: "gotcha", Content: merged}},
		Merges:   []Merge{{IDs: []string{ssh.ID, region.ID}, Text: merged}},
	}
	if drops := AuditGuardedDrops(input, result); len(drops) != 0 {
		t.Fatalf("a merge carrying both sources lost one: %+v", drops)
	}

	// Take the merge away. Neither source is carried through and no output
	// explains either, so both go back under the ordinary per-output audit.
	filtered := result
	filtered.Merges = nil
	filtered.Memories = []ReflectMemory{{Category: "fact", Content: "the ledger ingests batches over gRPC"}}
	drops := AuditGuardedDrops(input, filtered)
	if len(drops) != 2 {
		t.Fatalf("want both sources re-audited once the merge is gone, got %d: %+v", len(drops), drops)
	}
}

// TestRetainGuardedDrops_CarriesFieldsVerbatim: retention must not launder the
// memory. Content stays byte-identical so ReplaceNonManual's exact-content
// reuse matches the original row and its embedding/links survive (#452), and
// importance/tags survive so re-insertion does not reweight or untag it.
func TestRetainGuardedDrops_CarriesFieldsVerbatim(t *testing.T) {
	drops := []DroppedGuarded{{
		Category:   "gotcha",
		Content:    "SSH to the Hetzner bastion goes through port 2222, not 22",
		Importance: 0.9,
		Tags:       []string{"ssh", "port"},
	}}
	retained := RetainGuardedDrops(drops)
	if len(retained) != 1 {
		t.Fatalf("want 1 retained memory, got %d", len(retained))
	}
	m := retained[0]
	if m.Category != "gotcha" {
		t.Errorf("category = %q, want gotcha", m.Category)
	}
	if m.Content != drops[0].Content {
		t.Errorf("content not verbatim: %q", m.Content)
	}
	if m.Importance != 0.9 {
		t.Errorf("importance = %v, want 0.9", m.Importance)
	}
	if len(m.Tags) != 2 || m.Tags[0] != "ssh" || m.Tags[1] != "port" {
		t.Errorf("tags = %v, want [ssh port]", m.Tags)
	}
}

// TestAuditGuardedDrops_AuditsInputWithNoIndexableToken: content made only of
// stopwords, one-letter words or punctuation tokenizes to nothing, and the
// guard used to skip it, so a bare drop deleted it unaudited (#2384). Such a
// row survives only where the output carries its text, and once retained
// verbatim a second audit finds nothing.
func TestAuditGuardedDrops_AuditsInputWithNoIndexableToken(t *testing.T) {
	const toBe = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAB1"
	const other = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAB2"
	input := ReflectionInput{ExistingMemories: []memory.Memory{
		{ID: toBe, Category: "fact", Content: "to be"},
		{ID: other, Category: "fact", Content: "the relay listens on port 3001"},
		{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAB3", Category: "fact", Content: "?!"},
	}}
	for _, in := range input.ExistingMemories[:1] {
		if n := len(tokenize(in.Content)); n != 0 {
			t.Fatalf("fixture: %q has %d indexable tokens, want 0", in.Content, n)
		}
	}

	t.Run("dropped outright is flagged, retained is a survivor", func(t *testing.T) {
		// The only output contains the words "to be" inside "to beat": it does
		// not carry the row.
		result := ReflectionResult{Memories: []ReflectMemory{
			{Category: "fact", Content: "the relay listens on port 3001 and is how to beat the lag"},
		}}
		drops := AuditGuardedDrops(input, result)
		flagged := map[string]bool{}
		for _, d := range drops {
			flagged[d.ID] = true
		}
		if len(drops) != 2 || !flagged[toBe] || !flagged["AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAB3"] {
			t.Fatalf("want both tokenless rows flagged, got %+v", drops)
		}
		result.Memories = append(result.Memories, RetainGuardedDrops(drops)...)
		if remaining := AuditGuardedDrops(input, result); len(remaining) != 0 {
			t.Fatalf("retention left %d memories uncovered: %+v", len(remaining), remaining)
		}
	})

	t.Run("carried verbatim or trimmed is a survivor", func(t *testing.T) {
		for _, carried := range []string{"to be", "  to be\n"} {
			result := ReflectionResult{Memories: []ReflectMemory{
				{Category: "fact", Content: carried},
				{Category: "fact", Content: "the relay listens on port 3001"},
				{Category: "fact", Content: "?!"},
			}}
			if drops := AuditGuardedDrops(input, result); len(drops) != 0 {
				t.Errorf("output %q carries the row, but the guard flagged %+v", carried, drops)
			}
		}
	})

	t.Run("judged against its own merge", func(t *testing.T) {
		in := ReflectionInput{ExistingMemories: input.ExistingMemories[:2]}
		const carries = "the relay listens on port 3001, or it is not to be"
		result := ReflectionResult{
			Memories: []ReflectMemory{{Category: "fact", Content: carries}},
			Merges:   []Merge{{IDs: []string{toBe, other}, Text: carries}},
		}
		if drops := AuditGuardedDrops(in, result); len(drops) != 0 {
			t.Fatalf("a merge carrying the text lost a source: %+v", drops)
		}
		// The second text holds the characters "to be" only inside "to beat".
		for _, loses := range []string{"the relay listens on port 3001", "the relay listens on port 3001, how to beat it"} {
			result = ReflectionResult{
				Memories: []ReflectMemory{{Category: "fact", Content: loses}},
				Merges:   []Merge{{IDs: []string{toBe, other}, Text: loses}},
			}
			drops := AuditGuardedDrops(in, result)
			if len(drops) != 1 || drops[0].ID != toBe {
				t.Fatalf("merge %q: want the tokenless source it does not carry flagged, got %+v", loses, drops)
			}
		}
	})
}
