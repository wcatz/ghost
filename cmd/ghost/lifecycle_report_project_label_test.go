package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/resolve"
	"github.com/wcatz/ghost/internal/supersede"
)

func TestResolveAndSupersedeReportsWithholdTokenShapedProject(t *testing.T) {
	const project = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"
	const placeholder = "<project withheld: it holds a GitHub personal access token>"

	reports := []struct {
		name string
		got  string
	}{
		{
			name: "resolveSummaryLine",
			got: resolveSummaryLine(project, resolve.Result{
				Loaded: 1, Candidates: 1,
			}, false, 0, 0),
		},
		{
			name: "reassessSummaryLine",
			got: reassessSummaryLine(project, resolve.ReassessResult{
				Loaded: 1, Pool: 1,
			}, false, 0, 0),
		},
		{
			name: "resolveMarkReport",
			got: resolveMarkReport(project, resolve.MarkResult{
				Resolved: 1,
				Memories: []resolve.MarkedMemory{{ID: "mem-1"}},
			}, false),
		},
		{
			name: "resolveMarkReport applied follow-up",
			got: resolveMarkReport(project, resolve.MarkResult{
				Resolved: 1,
				Marked:   1,
				Memories: []resolve.MarkedMemory{{ID: "mem-1", Marked: true}},
			}, true),
		},
		{
			name: "resolveStaleReportText",
			got:  resolveStaleReportText(project, "project-id", resolve.StaleReport{}),
		},
		{
			name: "supersedeReport",
			got:  supersedeReport(project, supersede.Result{}, "linked", false, 0, 0),
		},
		{
			name: "supersedeReport follow-up lines",
			got: supersedeReport(project, supersede.Result{
				Bidirectional:      1,
				ReverseLive:        1,
				WithdrawSuppressed: 1,
			}, "linked", true, 0, 0),
		},
		{
			name: "supersedeReassessReport",
			got: supersedeReassessReport(project, supersede.ReassessResult{
				Loaded: 1,
			}, false, nil, 0, 0),
		},
		{
			name: "supersedeReassessReport cycle unoriented nameable",
			got: supersedeReassessReport(project, supersede.ReassessResult{
				Cyclic: []supersede.CyclicPair{{
					First:   supersede.CyclicEdge{SourceID: "A1B2C3D4E5F60718293A4B5C6D7E8F90", TargetID: "00112233445566778899AABBCCDDEEFF0"},
					Second:  supersede.CyclicEdge{SourceID: "00112233445566778899AABBCCDDEEFF0", TargetID: "A1B2C3D4E5F60718293A4B5C6D7E8F90"},
					Outcome: supersede.CycleUnoriented,
				}},
			}, false, nil, 0, 0),
		},
		{
			name: "supersedeReassessReport cycle unoriented dash-leading id",
			got: supersedeReassessReport(project, supersede.ReassessResult{
				Cyclic: []supersede.CyclicPair{{
					First:   supersede.CyclicEdge{SourceID: "-badid", TargetID: "00112233445566778899AABBCCDDEEFF0"},
					Second:  supersede.CyclicEdge{SourceID: "00112233445566778899AABBCCDDEEFF0", TargetID: "A1B2C3D4E5F60718293A4B5C6D7E8F90"},
					Outcome: supersede.CycleUnoriented,
				}},
			}, false, nil, 0, 0),
		},
		{
			name: "supersedeWithdrawReport",
			got: supersedeWithdrawReport(project, supersede.WithdrawResult{
				Resolved: 1,
				Links: []supersede.WithdrawnLink{{
					SourceID: "A1B2C3D4E5F60718293A4B5C6D7E8F90",
					TargetID: "00112233445566778899AABBCCDDEEFF0",
					Relation: "supersedes",
				}},
			}, false),
		},
		{
			name: "reassessConsensusNote",
			got:  reassessConsensusNote(project, true, 1, 2),
		},
	}

	for _, tc := range reports {
		t.Run(tc.name, func(t *testing.T) {
			if strings.Contains(tc.got, project) {
				t.Errorf("%s printed the token-shaped project operand verbatim:\n%s", tc.name, tc.got)
			}
			if tc.got != "" && !strings.Contains(tc.got, placeholder) && !strings.Contains(tc.got, "<project-withheld>") {
				// Some lines (like reassessConsensusNote) may only contain the command placeholder.
				t.Errorf("%s did not withhold the token-shaped project operand:\n%s", tc.name, tc.got)
			}
			assertPlaceholderQuoted(t, tc.name, tc.got)
		})
	}
}

func TestPrintReassessFollowupWithholdsTokenShapedProject(t *testing.T) {
	const project = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"
	// Sandbox: the test command sets HOME/XDG_DATA_HOME/XDG_CONFIG_HOME under tmp-i2282.
	// Ensure the scratch root exists so the id file can be written.
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)

	got := printReassessFollowup(project, []string{"mem-1", "mem-2"}, "ghost supersede --reassess --apply")
	if strings.Contains(got, project) {
		t.Fatalf("follow-up text printed the token-shaped project operand verbatim:\n%s", got)
	}

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(filepath.Base(path), project) {
			t.Fatalf("follow-up file name contains the token-shaped project operand: %s", path)
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), project) {
			t.Fatalf("follow-up file body contains the token-shaped project operand: %s\n%s", path, b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "<project-withheld>") {
		t.Fatalf("follow-up text did not show a withheld project marker:\n%s", got)
	}
	assertPlaceholderQuoted(t, "printReassessFollowup", got)
}

// assertPlaceholderQuoted checks every printed withheld-project placeholder is
// single-quoted so pasting a report line into a POSIX shell cannot turn <...>
// into redirections.
func assertPlaceholderQuoted(t *testing.T, name, out string) {
	t.Helper()
	const marker = "<project-withheld>"
	idx := 0
	for {
		i := strings.Index(out[idx:], marker)
		if i < 0 {
			return
		}
		i += idx
		if i == 0 || out[i-1] != '\'' || i+len(marker) >= len(out) || out[i+len(marker)] != '\'' {
			t.Errorf("%s printed an unquoted project placeholder around byte %d:\n%s", name, i, out)
		}
		idx = i + len(marker)
	}
}
