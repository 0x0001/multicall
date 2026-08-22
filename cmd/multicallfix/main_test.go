package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// TestDeprecatedFuncsMatchGoFixShims guards the sync between the function
// names this tool rewrites and the //go:fix inline shims in the library's
// generic.go. If they drift, one migration path silently misses calls.
func TestDeprecatedFuncsMatchGoFixShims(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "../../generic.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parsing generic.go: %v", err)
	}

	var shims []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Doc == nil {
			continue
		}
		for _, c := range fn.Doc.List {
			if c.Text == "//go:fix inline" {
				shims = append(shims, fn.Name.Name)
			}
		}
	}

	want := slices.Clone(deprecatedFuncs)
	slices.Sort(shims)
	slices.Sort(want)
	if !slices.Equal(shims, want) {
		t.Errorf("//go:fix inline shims in generic.go (%v) and deprecatedFuncs (%v) drifted apart; keep them in sync", shims, want)
	}
}
