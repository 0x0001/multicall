package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// TestRewrite exercises the rewriter end to end against testdata: plain and
// explicitly instantiated calls, nil unpacks (where the type argument is the
// only trace of T), receiver shapes, and import retention.
func TestRewrite(t *testing.T) {
	analysistest.RunWithSuggestedFixes(t, analysistest.TestData(), Analyzer, "rewrite")
}

// TestDeprecatedFuncsMatchGoFixShims guards the sync between the function
// names this tool rewrites and the //go:fix inline shims in the library:
// every shim whose first parameter is a *Batch — the receiver it becomes a
// method on, mirroring the tool's rewrite condition — must be covered.
// The tool's list is a superset: the generic shims (Add, AddWithCallback)
// deliberately carry no //go:fix directive — go fix would rewrite them
// without the type argument, emitting uncompilable code where T is not
// inferable — so this tool is their only automatic migration. Shims of
// other shapes, such as WithAggregate, are inlined by `go fix` itself and
// are intentionally not rewritten here. If the lists drift, one migration
// path silently misses calls.
//
// The fixer module deliberately has no dependency on the library — a
// require+replace pair would break `go install ...@latest` — so the sources
// are located by directory and only run where they are actually there: a
// full checkout. In a module cache or a standalone fixer checkout there is
// nothing to drift against, and the test skips.
func TestDeprecatedFuncsMatchGoFixShims(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Skipf("multicall sources not found two directories up (%v); skipping drift check", err)
	}
	if got := goModModulePath(body); got != "github.com/0x0001/multicall" {
		t.Skipf("go.mod two directories up declares module %q, not the multicall library; skipping drift check", got)
	}

	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, "../..", func(fs os.FileInfo) bool {
		return strings.HasSuffix(fs.Name(), ".go") && !strings.HasSuffix(fs.Name(), "_test.go")
	}, parser.ParseComments)
	if err != nil {
		t.Fatalf("parsing library package: %v", err)
	}

	var shims []string
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				// Package-level functions taking *Batch as their first
				// parameter only: methods are the migration target, and
				// other shapes go fix handles itself.
				if !ok || fn.Recv != nil || fn.Doc == nil || !takesBatchFirst(fn) {
					continue
				}
				for _, c := range fn.Doc.List {
					if c.Text == "//go:fix inline" {
						shims = append(shims, fn.Name.Name)
					}
				}
			}
		}
	}

	if len(shims) == 0 {
		t.Fatal("no //go:fix inline shims found in the library; the scan is broken")
	}
	for _, s := range shims {
		if !slices.Contains(deprecatedFuncs, s) {
			t.Errorf("%s carries //go:fix inline but the tool does not rewrite it; add it to deprecatedFuncs", s)
		}
	}
}

// goModModulePath returns the path of body's module directive, or "" when
// the directive is absent.
func goModModulePath(body []byte) string {
	for _, line := range strings.Split(string(body), "\n") {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(path)
		}
	}
	return ""
}

// takesBatchFirst reports whether fn's first parameter is *Batch.
func takesBatchFirst(fn *ast.FuncDecl) bool {
	if len(fn.Type.Params.List) == 0 {
		return false
	}
	star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "Batch"
}

// TestImportLineSpan pins the whole-line deletion spans of the unused
// import fix directly, without the golden files' trailing want comments:
// an import alone on its line (block-indented or single-import form,
// with or without a trailing comment) is deletable through its newline;
// an import sharing its line with other tokens is reported only.
func TestImportLineSpan(t *testing.T) {
	src := "package p\n" +
		"\n" +
		"import (\n" +
		"\t\"fmt\"\n" +
		"\t\"github.com/0x0001/multicall\"\n" +
		"\t\"os\"; \"github.com/0x0001/multicall\"\n" + // unformatted: two specs share the line
		"\t\"github.com/0x0001/multicall\" // c\n" +
		")\n" +
		"\n" +
		"import \"github.com/0x0001/multicall\" // c\n" +
		"\n" +
		"var _ = 1\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "t.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parsing: %v", err)
	}

	type spanCase struct {
		ok   bool
		text string
	}
	var got []spanCase
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok || d.Tok != token.IMPORT {
			continue
		}
		for _, spec := range d.Specs {
			imp, ok := spec.(*ast.ImportSpec)
			if !ok {
				continue
			}
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil || path != pkgPath {
				continue
			}
			start, end, ok := importLineSpan(fset, []byte(src), d, imp)
			c := spanCase{ok: ok}
			if ok {
				tf := fset.File(start)
				c.text = src[tf.Offset(start):tf.Offset(end)]
			}
			got = append(got, c)
		}
	}

	want := []spanCase{
		{true, "\t\"github.com/0x0001/multicall\"\n"},
		{false, ""}, // the os import shares the line
		{true, "\t\"github.com/0x0001/multicall\" // c\n"},
		{true, "import \"github.com/0x0001/multicall\" // c\n"},
	}
	if !slices.EqualFunc(got, want, func(a, b spanCase) bool { return a == b }) {
		t.Errorf("importLineSpan spans =\n%v\nwant\n%v", got, want)
	}
}
