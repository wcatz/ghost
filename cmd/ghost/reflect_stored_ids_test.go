package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

// deleteRelatedID returns the related_id of the delete history row for a
// memory that a replace removed.
func deleteRelatedID(t *testing.T, store *memory.Store, id string) string {
	t.Helper()
	entries, err := store.MemoryHistory(context.Background(), id, 0)
	if err != nil {
		t.Fatalf("MemoryHistory(%s): %v", id, err)
	}
	for _, e := range entries {
		if e.Phase == "delete" {
			return e.RelatedID
		}
	}
	t.Fatalf("no delete history for %s: %+v", id, entries)
	return ""
}

// TestReflectResolvesResponseIDsToStoredSpellingForMergeInheritance: a merge
// whose response spells the sources in a different case still names the stored
// rows, so the successor inherits the provenance, validity window and retention
// their claims carry and both consumed sources' delete rows name it.
func TestReflectResolvesResponseIDsToStoredSpellingForMergeInheritance(t *testing.T) {
	const project = "proj"
	const (
		content1 = "the staging bastion forwards registry traffic through port 8443"
		content2 = "the staging bastion validates certificates before forwarding"
		merged   = "the staging bastion validates certificates and forwards registry traffic through port 8443"
		agent    = "agent-a"
		session  = "session-a"
		source   = "runbook.md"
	)
	from := "2026-01-01 00:00:00"
	until := "2027-01-01 00:00:00"
	verified := "2026-02-01 00:00:00"
	confidence := 0.8

	for _, tc := range []struct {
		name     string
		response func(string) string
	}{
		{name: "lowercase response ids", response: strings.ToLower},
		{name: "uppercase response ids", response: strings.ToUpper},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, ctx := newReflectStore(t, project)
			opts := memory.UpsertOptions{
				Provenance: memory.Provenance{
					Agent: agent, SessionID: session, SourceRef: source, Confidence: &confidence,
				},
				Validity:  memory.Validity{ValidFrom: &from, ValidUntil: &until, VerifiedAt: &verified},
				Retention: memory.RetentionSession,
			}
			id1, _, _, err := store.UpsertWithOptions(ctx, project, "fact", content1, "mcp", 0.5, nil, opts)
			if err != nil {
				t.Fatalf("seed first memory: %v", err)
			}
			id2, _, _, err := store.UpsertWithOptions(ctx, project, "fact", content2, "mcp", 0.5, nil, opts)
			if err != nil {
				t.Fatalf("seed second memory: %v", err)
			}

			input := reflectInputFor(t, store, project)
			llm := reflection.NewLlmConsolidator(stubHarness{reply: func() string {
				return fmt.Sprintf(`{"learned_context":"ctx","ops":["merge %s,%s -> %s"]}`,
					tc.response(id1), tc.response(id2), merged)
			}})
			result, err := llm.Consolidate(ctx, input)
			if err != nil {
				t.Fatalf("Consolidate: %v", err)
			}
			if guarded := reflection.AuditGuardedDrops(input, result); len(guarded) != 0 {
				t.Fatalf("drop guard retained %+v; the fixture does not test a plain merge", guarded)
			}

			projectMems, globalMems := splitByScope(result.Memories)
			if _, err := applyReflection(ctx, store, project, projectMems, globalMems, "", false, replacedIDsFor(&result), nil); err != nil {
				t.Fatalf("applyReflection: %v", err)
			}

			successor := mustMemoryByContent(t, store, project, merged)
			if successor.SourceRef != source {
				t.Errorf("successor source_ref = %q, want %q", successor.SourceRef, source)
			}
			if successor.Agent != agent {
				t.Errorf("successor agent = %q, want %q", successor.Agent, agent)
			}
			if successor.SessionID != session {
				t.Errorf("successor session_id = %q, want %q", successor.SessionID, session)
			}
			if successor.ValidFrom == nil || *successor.ValidFrom != from {
				t.Errorf("successor valid_from = %v, want %q", successor.ValidFrom, from)
			}
			if successor.ValidUntil == nil || *successor.ValidUntil != until {
				t.Errorf("successor valid_until = %v, want %q", successor.ValidUntil, until)
			}
			if successor.VerifiedAt == nil || *successor.VerifiedAt != verified {
				t.Errorf("successor verified_at = %v, want %q", successor.VerifiedAt, verified)
			}
			if successor.Retention != memory.RetentionSession {
				t.Errorf("successor retention = %q, want %q", successor.Retention, memory.RetentionSession)
			}
			for _, sourceID := range []string{id1, id2} {
				if got := deleteRelatedID(t, store, sourceID); got != successor.ID {
					t.Errorf("source %s delete history names successor %q, want %s", sourceID, got, successor.ID)
				}
			}
		})
	}
}

// mustMemoryByContent returns the live row in a project whose content is want.
func mustMemoryByContent(t *testing.T, store *memory.Store, project, want string) memory.Memory {
	t.Helper()
	all, err := store.GetAll(context.Background(), project, -1)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	for _, m := range all {
		if m.Content == want {
			return m
		}
	}
	t.Fatalf("no live memory in %s holds content %q: %+v", project, want, all)
	return memory.Memory{}
}

// TestReflectKeepsADecisionLinkWhenTheSuccessorIsAnImportedLowercaseID: the
// imported near-copy keeps the decision link its dropped companion carried and
// the companion's delete history names that successor, whether the stored id is
// lowercase or uppercase.
func TestReflectKeepsADecisionLinkWhenTheSuccessorIsAnImportedLowercaseID(t *testing.T) {
	const (
		project   = "proj"
		title     = "Keep the corpus in one SQLite file"
		decision  = "The corpus is stored in SQLite"
		rationale = "One file to copy and one file to back up"
	)
	for _, tc := range []struct {
		name string
		id   string
	}{
		{name: "lowercase stored id", id: "abcdef0123456789abcdef0123456789"},
		{name: "uppercase stored id", id: "ABCDEF0123456789ABCDEF0123456789"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, ctx := newReflectStore(t, project)
			decisionID, companionID, _, err := store.RecordDecision(ctx, project, title, decision, rationale, nil, nil)
			if err != nil {
				t.Fatalf("RecordDecision: %v", err)
			}
			companion := mustMemory(t, store, companionID)
			nearCopy := companion.Content + ", and one file to copy"
			if _, _, _, err := store.ImportMemory(ctx, memory.PortableMemory{
				ID: tc.id, ProjectID: project, Category: "fact", Content: nearCopy, Source: "mcp",
			}, memory.ImportOptions{Apply: true, TrustProvenance: true}); err != nil {
				t.Fatalf("ImportMemory: %v", err)
			}

			input := reflectInputFor(t, store, project)
			llm := reflection.NewLlmConsolidator(stubHarness{reply: func() string {
				return fmt.Sprintf(`{"learned_context":"ctx","ops":["drop %s reason: superseded by %s","keep %s"]}`,
					companionID, tc.id, tc.id)
			}})
			result, err := llm.Consolidate(ctx, input)
			if err != nil {
				t.Fatalf("Consolidate: %v", err)
			}
			if guarded := reflection.AuditGuardedDrops(input, result); len(guarded) != 0 {
				t.Fatalf("drop guard retained %+v; the fixture does not test a plain supersession", guarded)
			}

			projectMems, globalMems := splitByScope(result.Memories)
			if _, err := applyReflection(ctx, store, project, projectMems, globalMems, "", false, replacedIDsFor(&result), nil); err != nil {
				t.Fatalf("applyReflection: %v", err)
			}

			kept := mustMemory(t, store, tc.id)
			wantRef := "decision:" + decisionID
			if !strings.Contains(kept.SourceRef, wantRef) {
				t.Errorf("kept row source_ref = %q, want the decision link %q", kept.SourceRef, wantRef)
			}
			if got := deleteRelatedID(t, store, companionID); got != kept.ID {
				t.Errorf("companion delete history names successor %q, want %s", got, kept.ID)
			}
		})
	}
}
