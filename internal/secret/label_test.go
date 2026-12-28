package secret

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"strconv"
	"strings"
	"testing"
)

// TestIsLabelCoversEveryLabel reads the package source, so a label constant
// added without a case in IsLabel fails here.
func TestIsLabelCoversEveryLabel(t *testing.T) {
	f, err := parser.ParseFile(gotoken.NewFileSet(), "secret.go", nil, 0)
	if err != nil {
		t.Fatalf("parse secret.go: %v", err)
	}
	var labels []string
	ast.Inspect(f, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range spec.Names {
			if !strings.HasSuffix(name.Name, "Label") || i >= len(spec.Values) {
				continue
			}
			if lit, ok := spec.Values[i].(*ast.BasicLit); ok && lit.Kind == gotoken.STRING {
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("unquote %s: %v", name.Name, err)
				}
				labels = append(labels, v)
			}
		}
		return true
	})
	if len(labels) == 0 {
		t.Fatal("found no label constants")
	}
	for _, r := range rules {
		labels = append(labels, r.label)
	}
	for _, l := range labels {
		if !IsLabel(l) {
			t.Errorf("IsLabel(%q) = false", l)
		}
	}
	for _, l := range []string{"", "credential", "GitHub personal access token "} {
		if IsLabel(l) {
			t.Errorf("IsLabel(%q) = true", l)
		}
	}
}
