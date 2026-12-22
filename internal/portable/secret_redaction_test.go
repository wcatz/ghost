package portable

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// credentialInArtifact is a token-shaped value in the GitHub PAT format. It is
// assembled rather than written out because GitHub push protection matches that
// format anywhere in a diff and rejects the push (GH013) before review starts —
// the same constraint internal/secret's own fixtures work around, and the reason
// a detector's test data has to be built at all.
func credentialInArtifact() string {
	return "GITHUB_TOKEN=ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
}

// TestImportReportNeverEchoesARefusedCredential is the leak the credential
// guard created for itself.
//
// The guard stops the value being stored, and the report then prints it. Every
// rejection path is a printing path: the error list names the record with
// labelOrID, which is the record's content prefix or its title; and
// printRecordLine in cmd/ghost prints the same detail per record. A token pasted
// into an artifact was therefore refused by Ghost and then written to stdout in
// full by Ghost — and a dry run printed it too, which is the worse half: the
// point of a dry run is to be the safe way to look at an artifact you do not
// trust yet.
//
// So the detail a report line carries is not the record's text. Where that text
// holds a credential the detail is the record's id, and the error names the
// format, which is what the operator needs to fix the artifact.
func TestImportReportNeverEchoesARefusedCredential(t *testing.T) {
	const token = "ghp_"
	credential := credentialInArtifact()
	// Distinctive enough that a substring search over all the output cannot
	// match by accident, and long enough that a 60-rune contentPrefix would
	// print it whole.
	needle := credential[strings.Index(credential, token):]

	body := `{"type":"header","schema_version":1}` + "\n" +
		`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
		`{"type":"memory","memory":{"id":"m1","project_id":"p1","category":"fact",` +
		`"content":"` + credential + `","source":"mcp","tags":[]}}` + "\n" +
		`{"type":"task","task":{"id":"t1","project_id":"p1","title":"rotate ` + credential + `"}}` + "\n" +
		`{"type":"decision","decision":{"id":"d1","project_id":"p1","title":"rotate ` + credential + `",` +
		`"decision":"rotate quarterly","rationale":"the value is ` + credential + `","status":"active"}}` + "\n"

	for _, apply := range []bool{false, true} {
		name := "dry run"
		if apply {
			name = "apply"
		}
		t.Run(name, func(t *testing.T) {
			store := newTestStore(t)
			var results []RecordResult
			report, _ := Import(context.Background(), store, strings.NewReader(body),
				ImportOptions{Apply: apply}, func(r RecordResult) { results = append(results, r) })

			var printed []string
			for _, e := range report.Errors {
				printed = append(printed, e.Error())
			}
			for _, r := range results {
				errText := ""
				if r.Error != nil {
					errText = r.Error.Error()
				}
				printed = append(printed, r.Detail, errText)
			}

			if report.Rejected != 3 {
				t.Fatalf("Rejected = %d, want 3 (one memory, one task, one decision): %v", report.Rejected, report.Errors)
			}
			for _, line := range printed {
				if strings.Contains(line, needle) {
					t.Errorf("the report echoed the refused credential:\n%s", line)
				}
			}
			// The rule still has to be named, or the operator cannot tell which
			// value in the artifact to remove.
			joined := strings.Join(printed, "\n")
			if !strings.Contains(joined, "GitHub personal access token") {
				t.Errorf("the report does not name the credential format it refused:\n%s", joined)
			}
		})
	}
}

// TestLabelOrIDPrintsOnlyTheIDForACredentialRefusal pins the invariant at the
// place that builds the error line, independently of safeDetail.
//
// The two overlap today: safeDetail has already reduced Detail to the id by the
// time labelOrID runs, so removing labelOrID's branch changes no current output.
// That is exactly why it is worth a direct test — a RecordResult carries a
// public Detail field, so any future caller that fills it without going through
// safeDetail would otherwise print a credential from the one function whose job
// is to describe the record being refused.
func TestLabelOrIDPrintsOnlyTheIDForACredentialRefusal(t *testing.T) {
	credential := credentialInArtifact()
	refusal := &memory.SecretContentError{Field: "content", Format: "GitHub personal access token"}
	ordinary := errors.New("memory m1: invalid category \"nope\"")

	cases := []struct {
		name   string
		result RecordResult
		err    error
		want   string
	}{
		{
			name:   "credential refusal ignores the detail",
			result: RecordResult{ID: "m1", Detail: credential},
			err:    refusal,
			want:   "m1",
		},
		{
			name:   "credential refusal with a wrapped error still ignores the detail",
			result: RecordResult{ID: "m1", Detail: credential},
			err:    fmt.Errorf("import memory m1: %w", refusal),
			want:   "m1",
		},
		{
			name:   "credential refusal with no id says so",
			result: RecordResult{Detail: credential},
			err:    refusal,
			want:   "(no id)",
		},
		{
			name:   "an ordinary rejection keeps the detail",
			result: RecordResult{ID: "m1", Detail: "an ordinary memory"},
			err:    ordinary,
			want:   `"an ordinary memory" (m1)`,
		},
		{
			name:   "an ordinary rejection with no detail falls back to the id",
			result: RecordResult{ID: "m1"},
			err:    ordinary,
			want:   "m1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := labelOrID(tc.result, tc.err)
			if got != tc.want {
				t.Errorf("labelOrID = %q, want %q", got, tc.want)
			}
			if strings.Contains(got, credential) {
				t.Errorf("labelOrID echoed the credential: %q", got)
			}
		})
	}
}

// TestImportReportStillLabelsOrdinaryRecords is the other half: the safe-detail
// rule must not cost the report its usefulness for every record that is not a
// credential. A rejection over an ordinary record still gets its content prefix
// or its title, because that is how the reader knows which line to fix.
func TestImportReportStillLabelsOrdinaryRecords(t *testing.T) {
	body := `{"type":"header","schema_version":1}` + "\n" +
		`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
		`{"type":"memory","memory":{"id":"m1","project_id":"p1","category":"not-a-category",` +
		`"content":"an ordinary memory about the relay port","source":"mcp","tags":[]}}` + "\n"

	store := newTestStore(t)
	var results []RecordResult
	report, _ := Import(context.Background(), store, strings.NewReader(body),
		ImportOptions{Apply: true}, func(r RecordResult) { results = append(results, r) })

	if report.Rejected != 1 {
		t.Fatalf("Rejected = %d, want 1: %v", report.Rejected, report.Errors)
	}
	if len(results) == 0 || !strings.Contains(results[len(results)-1].Detail, "an ordinary memory") {
		t.Errorf("an ordinary rejection lost its content prefix: %+v", results)
	}
}

// TestImportReportNeverEchoesARefusedCategoryOrSource: the invalid category and
// invalid source refusals run before the token guard, and the report prints each
// rejected record's error. A token-shaped or oversized value in either column
// must come back as the field name and a withheld marker, never as the value.
func TestImportReportNeverEchoesARefusedCategoryOrSource(t *testing.T) {
	credential := credentialInArtifact()
	needle := credential[strings.Index(credential, "ghp_"):]
	oversized := strings.Repeat("z", 200*1024)

	for _, tc := range []struct {
		name, field, value string
		token              bool
	}{
		{"category token", "category", credential, true},
		{"category oversized", "category", oversized, false},
		{"source token", "source", credential, true},
		{"source oversized", "source", oversized, false},
	} {
		for _, apply := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s apply=%v", tc.name, apply), func(t *testing.T) {
				category, source := "fact", "mcp"
				if tc.field == "category" {
					category = tc.value
				} else {
					source = tc.value
				}
				body := `{"type":"header","schema_version":1}` + "\n" +
					`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
					`{"type":"memory","memory":{"id":"m1","project_id":"p1","category":"` + category +
					`","content":"hello","source":"` + source + `","tags":[]}}` + "\n"

				store := newTestStore(t)
				var results []RecordResult
				report, _ := Import(context.Background(), store, strings.NewReader(body),
					ImportOptions{Apply: apply}, func(r RecordResult) { results = append(results, r) })

				if report.Rejected != 1 {
					t.Fatalf("Rejected = %d, want 1: %v", report.Rejected, report.Errors)
				}
				var printed []string
				for _, e := range report.Errors {
					printed = append(printed, e.Error())
				}
				for _, r := range results {
					errText := ""
					if r.Error != nil {
						errText = r.Error.Error()
					}
					printed = append(printed, r.Detail, errText)
				}
				joined := strings.Join(printed, "\n")
				if strings.Contains(joined, needle) || strings.Contains(joined, oversized[:64]) {
					t.Errorf("the report echoed the refused %s value", tc.field)
				}
				if len(joined) > 4096 {
					t.Errorf("the report is %d bytes: an oversized value came back through it", len(joined))
				}
				if !strings.Contains(joined, "invalid "+tc.field) {
					t.Errorf("the report no longer names the field %q:\n%s", tc.field, joined)
				}
			})
		}
	}
}

// TestLinkImportReportWithholdsTokenShapedRelation pins the link detail to the
// same rule every other record kind follows: where the relation holds a
// token-shaped value, the report names the record by its id and the format,
// never the value. The refusal message already withholds the value through
// the shared refusal renderer; the detail is the other place the value could
// reach output, in the per-record line and again in the rejected-records
// list.
func TestLinkImportReportWithholdsTokenShapedRelation(t *testing.T) {
	// Assembled rather than written out: the same format the detector reads,
	// built so no checkout holds the value as text.
	relation := "ghp_" + strings.Repeat("a", 36)

	for _, apply := range []bool{false, true} {
		name := "dry run"
		if apply {
			name = "apply"
		}
		t.Run(name, func(t *testing.T) {
			body := `{"type":"header","schema_version":3,"features":["links","retention"]}` + "\n" +
				`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
				`{"type":"memory","memory":{"id":"a","project_id":"p1","category":"fact","content":"new answer","source":"manual","created_at":"2026-01-01 00:00:00","updated_at":"2026-01-01 00:00:00"}}` + "\n" +
				`{"type":"memory","memory":{"id":"b","project_id":"p1","category":"fact","content":"old answer","source":"manual","created_at":"2026-01-01 00:00:00","updated_at":"2026-01-01 00:00:00"}}` + "\n" +
				`{"type":"link","link":{"source_id":"a","target_id":"b","relation":"` + relation + `","strength":0.9,"source":"llm","created_at":"2026-01-03 00:00:00"}}` + "\n"

			store := newTestStore(t)
			var results []RecordResult
			report, _ := Import(context.Background(), store, strings.NewReader(body),
				ImportOptions{Apply: apply}, func(r RecordResult) { results = append(results, r) })

			if report.Rejected != 1 {
				t.Fatalf("Rejected = %d, want 1: %v", report.Rejected, report.Errors)
			}
			var printed []string
			for _, e := range report.Errors {
				printed = append(printed, e.Error())
			}
			for _, r := range results {
				errText := ""
				if r.Error != nil {
					errText = r.Error.Error()
				}
				printed = append(printed, r.Detail, errText)
			}
			joined := strings.Join(printed, "\n")
			if strings.Contains(joined, relation) {
				t.Errorf("the report echoed the token-shaped relation:\n%s", joined)
			}
			if !strings.Contains(joined, "GitHub personal access token") {
				t.Errorf("the report does not name the token format it refused:\n%s", joined)
			}
			for _, r := range results {
				if r.Type == TypeLink {
					if r.Detail != "a" {
						t.Errorf("link Detail = %q, want the record id %q", r.Detail, "a")
					}
				}
			}
		})
	}
}

// TestLinkImportReportWithholdsTokenShapedTarget pins the other half of the
// link label: the guard scans the whole label, not only the relation, so a
// token-shaped target with an ordinary relation is named by the source id.
// The refusal already withholds the target through the shared refusal
// renderer; the detail is the other place it could reach output.
func TestLinkImportReportWithholdsTokenShapedTarget(t *testing.T) {
	// Assembled rather than written out, so no checkout holds it as text.
	target := "ghp_" + strings.Repeat("a", 36)

	for _, apply := range []bool{false, true} {
		name := "dry run"
		if apply {
			name = "apply"
		}
		t.Run(name, func(t *testing.T) {
			body := `{"type":"header","schema_version":3,"features":["links","retention"]}` + "\n" +
				`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
				`{"type":"memory","memory":{"id":"a","project_id":"p1","category":"fact","content":"new answer","source":"manual","created_at":"2026-01-01 00:00:00","updated_at":"2026-01-01 00:00:00"}}` + "\n" +
				`{"type":"link","link":{"source_id":"a","target_id":"` + target + `","relation":"supersedes","strength":0.9,"source":"llm","created_at":"2026-01-03 00:00:00"}}` + "\n"

			store := newTestStore(t)
			var results []RecordResult
			report, _ := Import(context.Background(), store, strings.NewReader(body),
				ImportOptions{Apply: apply}, func(r RecordResult) { results = append(results, r) })

			if report.Rejected != 1 {
				t.Fatalf("Rejected = %d, want 1: %v", report.Rejected, report.Errors)
			}
			var printed []string
			for _, e := range report.Errors {
				printed = append(printed, e.Error())
			}
			for _, r := range results {
				errText := ""
				if r.Error != nil {
					errText = r.Error.Error()
				}
				printed = append(printed, r.Detail, errText)
			}
			joined := strings.Join(printed, "\n")
			if strings.Contains(joined, target) {
				t.Errorf("the report echoed the token-shaped target:\n%s", joined)
			}
			if !strings.Contains(joined, "GitHub personal access token") {
				t.Errorf("the report does not name the token format it refused:\n%s", joined)
			}
			for _, r := range results {
				if r.Type == TypeLink {
					if r.Detail != "a" {
						t.Errorf("link Detail = %q, want the record id %q", r.Detail, "a")
					}
				}
			}
		})
	}
}

// TestLinkImportReportStillLabelsOrdinaryRelation is the other half: a stored
// edge whose relation is ordinary keeps its relation and target in the detail,
// so the reader can tell which edge is on the line.
func TestLinkImportReportStillLabelsOrdinaryRelation(t *testing.T) {
	body := `{"type":"header","schema_version":3,"features":["links","retention"]}` + "\n" +
		`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
		`{"type":"memory","memory":{"id":"a","project_id":"p1","category":"fact","content":"new answer","source":"manual","created_at":"2026-01-01 00:00:00","updated_at":"2026-01-01 00:00:00"}}` + "\n" +
		`{"type":"memory","memory":{"id":"b","project_id":"p1","category":"fact","content":"old answer","source":"manual","created_at":"2026-01-01 00:00:00","updated_at":"2026-01-01 00:00:00"}}` + "\n" +
		`{"type":"link","link":{"source_id":"a","target_id":"b","relation":"supersedes","strength":0.9,"source":"llm","created_at":"2026-01-03 00:00:00"}}` + "\n"

	for _, apply := range []bool{false, true} {
		name := "dry run"
		if apply {
			name = "apply"
		}
		t.Run(name, func(t *testing.T) {
			store := newTestStore(t)
			var results []RecordResult
			report, _ := Import(context.Background(), store, strings.NewReader(body),
				ImportOptions{Apply: apply}, func(r RecordResult) { results = append(results, r) })

			if report.Rejected != 0 {
				t.Fatalf("Rejected = %d, want 0: %v", report.Rejected, report.Errors)
			}
			for _, r := range results {
				if r.Type == TypeLink && r.Detail != "supersedes b" {
					t.Errorf("link Detail = %q, want %q", r.Detail, "supersedes b")
				}
			}
		})
	}
}
