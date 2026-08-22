// Command multicallfix rewrites deprecated package-level multicall functions
// into their equivalent methods on *Batch.
//
// Since Go 1.27 allows methods to have type parameters, the library's generic
// entry points are methods (batch.Add, batch.AddWithCallback, batch.AddCall).
// The old package-level forms are deprecated. `go fix` cannot inline them
// automatically because its inline analyzer does not yet support type
// parameter inference on generic call sites; this tool closes that gap.
//
// Usage:
//
//	go run github.com/0x0001/multicall/cmd/multicallfix@latest -fix ./...
//
// or as a fix tool for go fix (requires the binary to be installed):
//
//	go install github.com/0x0001/multicall/cmd/multicallfix@latest
//	go fix -fixtool multicallfix ./...
//
// The tool rewrites
//
//	multicall.Add(batch, addr, pack, unpack)
//
// into
//
//	batch.Add(addr, pack, unpack)
//
// and removes the multicall import if the file no longer references it.
// Run gofmt afterwards for final formatting.
package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strconv"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/singlechecker"
)

const pkgPath = "github.com/0x0001/multicall"

var Analyzer = &analysis.Analyzer{
	Name: "multicallfix",
	Doc:  "rewrite deprecated multicall package functions to Batch methods",
	Run:  run,
}

func main() { singlechecker.Main(Analyzer) }

// deprecatedFuncs lists the deprecated package-level functions this tool
// rewrites to their *Batch method equivalents.
// Keep in sync with the //go:fix inline shims in generic.go: that directive
// is the same migration knowledge expressed for plain `go fix`.
// TestDeprecatedFuncsMatchGoFixShims turns drift between the two into a
// test failure.
var deprecatedFuncs = []string{"Add", "AddWithCallback", "AddCall"}

func isDeprecatedFunc(name string) bool {
	return slices.Contains(deprecatedFuncs, name)
}

func run(pass *analysis.Pass) (any, error) {
	// remaining counts, per file, references to the multicall package that
	// were not rewritten away: every package reference counts +1, and every
	// rewritten deprecated call removes its own reference again. A file whose
	// count reaches zero no longer needs the import.
	remaining := make(map[*ast.File]int)
	// sources caches each file's source text, read lazily on the first
	// call site that needs rewriting.
	sources := make(map[*ast.File][]byte)

	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			// Count references to the multicall package (import name uses).
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok {
					if pkgName, ok := pass.TypesInfo.Uses[id].(*types.PkgName); ok && pkgName.Imported().Path() == pkgPath {
						remaining[file]++
					}
				}
			}

			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			// Unwrap explicit instantiation: multicall.Add[T](batch, ...).
			// The type argument is dropped; T is fully inferable from the
			// unpack/callback signatures, so the method call is equivalent.
			fun := call.Fun
			if idx, ok := fun.(*ast.IndexExpr); ok {
				fun = idx.X
			}
			sel, ok := fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
			if !ok || fn.Pkg() == nil || fn.Pkg().Path() != pkgPath {
				return true
			}
			if fn.Signature().Recv() != nil || !isDeprecatedFunc(fn.Name()) {
				return true // method call (already new style) or unrelated function
			}
			if call.Ellipsis.IsValid() || len(call.Args) < 2 {
				return true // cannot safely rewrite f(batch, args...)
			}
			if !isBatchValue(pass.TypesInfo.TypeOf(call.Args[0])) {
				return true
			}

			// Replace the span [multicall.Add(batch, | addr...) with
			// "batch.Add(", keeping the remaining arguments' layout intact.
			src, ok := sources[file]
			if !ok {
				var err error
				src, err = pass.ReadFile(pass.Fset.Position(file.Pos()).Filename)
				if err != nil {
					return true // source unavailable
				}
				sources[file] = src
			}
			arg0 := receiverText(pass.Fset, src, call.Args[0])
			if arg0 == "" {
				return true
			}
			start, end := call.Fun.Pos(), call.Args[1].Pos()
			pass.Report(analysis.Diagnostic{
				Pos:      start,
				End:      end,
				Category: "rewrite",
				Message:  fmt.Sprintf("multicall.%s is deprecated; use %s.%s instead", fn.Name(), arg0, fn.Name()),
				SuggestedFixes: []analysis.SuggestedFix{{
					Message: fmt.Sprintf("rewrite as %s.%s(...)", arg0, fn.Name()),
					TextEdits: []analysis.TextEdit{{
						Pos:     start,
						End:     end,
						NewText: []byte(arg0 + "." + fn.Name() + "("),
					}},
				}},
			})

			remaining[file]-- // the rewritten call's package reference is gone
			return true
		})
	}

	// Drop the multicall import from files with no remaining references.
	for file, refs := range remaining {
		if refs != 0 {
			continue
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil || path != pkgPath {
				continue
			}
			diag := analysis.Diagnostic{
				Pos:      imp.Pos(),
				End:      imp.End(),
				Category: "rewrite",
				Message:  "multicall import is no longer used",
			}
			// Delete the whole line only when the import sits alone on it;
			// with several imports sharing a line (unformatted input), a
			// line-wide edit would eat the neighbors, so report only.
			if start := lineStart(pass.Fset, imp.Pos()); start == imp.Pos() {
				diag.SuggestedFixes = []analysis.SuggestedFix{{
					Message: "remove unused import",
					TextEdits: []analysis.TextEdit{{
						Pos:     start,
						End:     imp.End(),
						NewText: nil,
					}},
				}}
			}
			pass.Report(diag)
		}
	}

	return nil, nil
}

// isBatchValue reports whether typ is (or is named as, through an alias)
// *multicall.Batch.
func isBatchValue(typ types.Type) bool {
	ptr, ok := types.Unalias(typ).(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := types.Unalias(ptr.Elem()).(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == pkgPath && named.Obj().Name() == "Batch"
}

// receiverText returns the source text of e as a method receiver,
// parenthesized when its syntax would otherwise bind looser than the
// selector: *bp must become (*bp).Add(...), not *bp.Add(...).
func receiverText(fset *token.FileSet, src []byte, e ast.Expr) string {
	text := sliceText(fset, src, e.Pos(), e.End())
	if text == "" {
		return ""
	}
	switch e.(type) {
	case *ast.Ident, *ast.SelectorExpr, *ast.CallExpr, *ast.IndexExpr,
		*ast.ParenExpr, *ast.TypeAssertExpr, *ast.SliceExpr:
		return text
	}
	return "(" + text + ")"
}

// sliceText returns the source text of [start, end).
func sliceText(fset *token.FileSet, src []byte, start, end token.Pos) string {
	tf := fset.File(start)
	if tf == nil {
		return ""
	}
	so, eo := tf.Offset(start), tf.Offset(end)
	if so < 0 || eo > len(src) || so > eo {
		return ""
	}
	return string(src[so:eo])
}

// lineStart returns the position of the beginning of pos's line.
func lineStart(fset *token.FileSet, pos token.Pos) token.Pos {
	tf := fset.File(pos)
	return tf.LineStart(tf.Line(pos))
}
