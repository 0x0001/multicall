package multicall

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// TestDeprecatedFuncsHaveGoFixInline pins the shim migration convention:
// non-generic deprecated shims carry //go:fix inline, generic ones must
// not — go fix drops their type argument — and migrate via
// cmd/multicallfix instead. The failure messages explain each case.
func TestDeprecatedFuncsHaveGoFixInline(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fs os.FileInfo) bool {
		return !strings.HasSuffix(fs.Name(), "_test.go")
	}, parser.ParseComments)
	if err != nil {
		t.Fatalf("parsing package: %v", err)
	}

	var deprecated int
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Doc == nil {
					continue
				}
				var isDeprecated, hasGoFix bool
				for _, c := range fn.Doc.List {
					if strings.Contains(c.Text, "Deprecated:") {
						isDeprecated = true
					}
					if c.Text == "//go:fix inline" {
						hasGoFix = true
					}
				}
				if !isDeprecated {
					continue
				}
				deprecated++
				isGeneric := fn.Type.TypeParams != nil && fn.Type.TypeParams.NumFields() > 0
				switch {
				case isGeneric && hasGoFix:
					t.Errorf("%s is a generic deprecated shim and must not carry //go:fix inline: go fix drops the type argument and emits uncompilable code where T is not inferable; migrate with cmd/multicallfix instead", fn.Name.Name)
				case !isGeneric && !hasGoFix:
					t.Errorf("%s is deprecated but has no //go:fix inline marker; give it an automatic migration path", fn.Name.Name)
				}
			}
		}
	}
	if deprecated == 0 {
		t.Fatal("no deprecated functions found; the scan is broken")
	}
}
