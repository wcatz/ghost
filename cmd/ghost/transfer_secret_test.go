package main

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/portable"
)

// importCredential is a token-shaped value in the GitHub PAT format, assembled
// because push protection matches that format anywhere in a diff.
func importCredential() string { return "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd" }

// TestTheExportReportWithholdsATokenShapedSkippedIDAndLinkDetail: the skipped
// report prints a record's id and a link's target label. A token-shaped value
// in either is withheld, and a record whose id is withheld still comes with a
// way to find the row without printing the id.
func TestTheExportReportWithholdsATokenShapedSkippedIDAndLinkDetail(t *testing.T) {
	token := importCredential()
	skipped := []portable.SkippedRecord{
		{
			Type: portable.TypeMemory, ID: token,
			Reason: "its id is credential-shaped, and ghost import refuses to store one by design — Ghost never stores a credential value",
			Secret: true,
		},
		{
			Type: portable.TypeLink, ID: "m-source", Detail: "supersedes " + token,
			Reason: "its id is credential-shaped, and ghost import refuses to store one by design — Ghost never stores a credential value",
			Secret: true,
		},
	}
	var out strings.Builder
	err := reportSkippedRecords(&out, skipped)
	if err == nil {
		t.Fatal("reportSkippedRecords exited 0 with records left out")
	}
	report := out.String() + err.Error()
	if strings.Contains(report, token) || strings.Contains(report, "ghp_") {
		t.Errorf("the skipped report echoed the token-shaped value:\n%s", report)
	}
	for _, want := range []string{"withheld", "created_at", "SELECT rowid, created_at FROM memories", "m-source"} {
		if !strings.Contains(report, want) {
			t.Errorf("the skipped report is missing %q:\n%s", want, report)
		}
	}
}

// TestPrintRecordLineNeverEchoesARefusedCredential: the store refuses a
// token-shaped value and `ghost import` must not then print it, in the
// per-record line or the summary (a dry run is how a user inspects an artifact
// they do not trust yet). A record the store accepted keeps its content prefix.
func TestPrintRecordLineNeverEchoesARefusedCredential(t *testing.T) {
	credential := importCredential()
	refusal := &memory.SecretContentError{Field: "content", Format: "GitHub personal access token"}
	results := []portable.RecordResult{
		{Type: portable.TypeMemory, ID: "m1", Line: 3, Action: portable.ActionReject, Detail: credential, Error: refusal},
		{Type: portable.TypeTask, ID: "t1", Line: 4, Action: portable.ActionReject, Detail: "rotate " + credential, Error: refusal},
		{Type: portable.TypeMemory, ID: "m2", Line: 5, Action: portable.ActionCreate, Detail: "an ordinary memory about the relay port"},
	}
	var perRecord strings.Builder
	for _, r := range results {
		if err := printRecordLine(&perRecord, r); err != nil {
			t.Fatalf("printRecordLine: %v", err)
		}
	}
	report := portable.ImportReport{Applied: true, Created: map[string]int{"memory": 1}, Rejected: 2, Errors: []error{refusal, refusal}}
	var summary strings.Builder
	if err := printImportReport(&summary, "/tmp/x.jsonl", report, portable.ImportOptions{Apply: true}); err != nil {
		t.Fatalf("printImportReport: %v", err)
	}
	output := perRecord.String() + summary.String()
	if strings.Contains(output, credential) || strings.Contains(output, "ghp_") {
		t.Errorf("the printed report echoed the refused credential:\n%s", output)
	}
	for _, want := range []string{"m1", "t1", "GitHub personal access token", "an ordinary memory about the relay port"} {
		if !strings.Contains(output, want) {
			t.Errorf("the report is missing %q:\n%s", want, output)
		}
	}
}

// TestReportsPrintLongOrdinaryValuesWhole: only a token-shaped value is
// withheld. A long title or a path-style project id is a legal stored value,
// and hiding it would leave the operator unable to tell which record is meant.
func TestReportsPrintLongOrdinaryValuesWhole(t *testing.T) {
	title := strings.Repeat("plain words ", 25)[:280]
	projectID := "/src/" + strings.Repeat("deep-checkout/", 22)
	if len(title) <= memory.ArgEchoMaxBytes || len(projectID) <= memory.ArgEchoMaxBytes {
		t.Fatalf("fixtures are not past the echo bound: %d, %d", len(title), len(projectID))
	}

	var lines strings.Builder
	for _, r := range []portable.RecordResult{
		{Type: portable.TypeProject, ID: projectID, Line: 2, Action: portable.ActionCreate, Detail: "one"},
		{Type: portable.TypeTask, ID: "t-long", Line: 3, Action: portable.ActionCreate, Detail: title},
		{Type: portable.TypeTask, ID: "t-drop", Line: 4, Action: portable.ActionCreate, Detail: "d", DroppedRef: projectID, DropReason: portable.DropAbsent},
	} {
		if err := printRecordLine(&lines, r); err != nil {
			t.Fatalf("printRecordLine: %v", err)
		}
	}
	if got := strings.Count(lines.String(), projectID); got != 2 {
		t.Errorf("the record lines print the long id %d times, want 2:\n%s", got, lines.String())
	}
	if !strings.Contains(lines.String(), title) {
		t.Errorf("the record lines withheld a long ordinary title:\n%s", lines.String())
	}

	var skipped strings.Builder
	err := reportSkippedRecords(&skipped, []portable.SkippedRecord{
		{Type: portable.TypeProject, ID: projectID, Reason: "ghost import refuses it: name is required"},
		{Type: portable.TypeLink, ID: projectID, Detail: "supersedes " + title, Reason: "ghost import refuses it: bad stamp"},
	})
	if err == nil {
		t.Fatal("reportSkippedRecords exited 0 with records left out")
	}
	if got := strings.Count(skipped.String(), projectID); got != 2 {
		t.Errorf("the skipped report prints the long id %d times, want 2:\n%s", got, skipped.String())
	}
	if !strings.Contains(skipped.String(), title) || strings.Contains(skipped.String(), "withheld") {
		t.Errorf("the skipped report withheld a long ordinary value:\n%s", skipped.String())
	}
}
