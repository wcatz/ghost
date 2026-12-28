package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// projectTokenID and projectTokenName are token-shaped values in the GitHub
// PAT format (ghp_ plus 36 alphanumerics), assembled rather than written out
// for the push-protection reason reflectCredential gives.
func projectTokenID() string   { return "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) }
func projectTokenName() string { return "ghp_" + strings.Repeat("Zy9Xw8Vu7Ts6", 3) }

// assertWithholdsProjectTokens fails when out carries any of the tokens, or the
// eight-character prefix a short id would print (or the eight after ghp_).
func assertWithholdsProjectTokens(t *testing.T, surface, out string, tokens ...string) {
	t.Helper()
	for _, tok := range tokens {
		if strings.Contains(out, tok) || strings.Contains(out, tok[:8]) || strings.Contains(out, tok[len("ghp_"):len("ghp_")+8]) {
			t.Errorf("%s printed a token-shaped project value (or its prefix):\n%s", surface, out)
		}
	}
	if !strings.Contains(out, "<project withheld: it holds a GitHub personal access token>") {
		t.Errorf("%s does not carry the guard placeholder:\n%s", surface, out)
	}
}

// TestUnboundProjectNoticeWithholdsTokenShapedProject: `ghost mcp status`
// lists unbound projects with a suggested bind command. A stored id or name
// that is token-shaped must not reach either the label or the command (#2380).
func TestUnboundProjectNoticeWithholdsTokenShapedProject(t *testing.T) {
	for _, tok := range []string{projectTokenID(), projectTokenName()} {
		if _, withheld := memory.TokenGuardPlaceholder("project", tok); !withheld {
			t.Fatalf("fixture: %q is not token-shaped to the guard", tok)
		}
	}
	cases := []struct {
		name, id, projectName string
		tokens                []string
	}{
		{"token id and token name", projectTokenID(), projectTokenName(), []string{projectTokenID(), projectTokenName()}},
		{"token id, ordinary name", projectTokenID(), "relay", []string{projectTokenID()}},
		{"ordinary id, token name", "relay-id", projectTokenName(), []string{projectTokenName()}},
		{"token id as its own name", projectTokenID(), projectTokenID(), []string{projectTokenID()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, err := memory.OpenDB(":memory:")
			if err != nil {
				t.Fatalf("OpenDB: %v", err)
			}
			t.Cleanup(func() { _ = db.Close() })
			s := memory.NewStore(db, nil)
			t.Cleanup(func() { _ = s.Close() })
			// Planted in SQL: this build refuses to create such a project, but
			// a store may still hold one (an import, an older Ghost).
			if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES (?, '', ?)`, tc.id, tc.projectName); err != nil {
				t.Fatalf("plant unbound project: %v", err)
			}
			var out bytes.Buffer
			if err := writeUnboundProjectNotice(context.Background(), &out, s); err != nil {
				t.Fatalf("writeUnboundProjectNotice: %v", err)
			}
			got := out.String()
			if !strings.Contains(got, "/path/to/checkout") {
				t.Fatalf("fixture: the notice does not list the planted project:\n%s", got)
			}
			assertWithholdsProjectTokens(t, "the unbound notice", got, tc.tokens...)
			if tc.id == "relay-id" && !strings.Contains(got, "ghost project bind relay-id /path/to/checkout") {
				t.Errorf("an ordinary id must still be printed in the bind command:\n%s", got)
			}
		})
	}
}

// TestPrintBindingWithholdsTokenShapedProject: the bind report renders the
// same label, so it withholds a token-shaped name or id too.
func TestPrintBindingWithholdsTokenShapedProject(t *testing.T) {
	var out bytes.Buffer
	if err := printBinding(&out, memory.ProjectBinding{
		ProjectID: projectTokenID(), Name: projectTokenName(),
		Path: "/srv/relay", PathChanged: true, PreviousPath: "/srv/old",
	}); err != nil {
		t.Fatalf("printBinding: %v", err)
	}
	assertWithholdsProjectTokens(t, "the bind report", out.String(), projectTokenID(), projectTokenName())
}
