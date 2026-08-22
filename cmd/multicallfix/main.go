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

// isDeprecatedFunc reports whether name is one of the deprecated
// package-level functions eligible for rewriting.
// Keep in sync with the //go:fix inline shims in generic.go: that directive
// is the same migration knowledge expressed for plain `go fix`.
func isDeprecatedFunc(name string) bool {
	return name == "Add" || name == "AddWithCallback" || name == "AddCall"
}

func run(pass *analysis.Pass) (interface{}, error) {
	// remaining counts, per file, references to the multicall package that
	// were not rewritten away: every package reference counts +1, and every
	// rewritten deprecated call removes its own reference again. A file whose
	// count reaches zero no longer needs the import.
	remaining := make(map[*ast.File]int)
	sources := make(map[*ast.File][]byte)

	for _, file := range pass.Files {
		if src, err := pass.ReadFile(pass.Fset.Position(file.Pos()).Filename); err == nil {
			sources[file] = src
		}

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
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				if idx, isIdx := call.Fun.(*ast.IndexExpr); isIdx {
					sel, ok = idx.X.(*ast.SelectorExpr)
				}
				if !ok {
					return true
				}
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
				return true // source unavailable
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
			pass.Report(analysis.Diagnostic{
				Pos:      imp.Pos(),
				End:      imp.End(),
				Category: "rewrite",
				Message:  "multicall import is no longer used",
				SuggestedFixes: []analysis.SuggestedFix{{
					Message: "remove unused import",
					TextEdits: []analysis.TextEdit{{
						Pos:     lineStart(pass.Fset, imp.Pos()),
						End:     imp.End(),
						NewText: nil,
					}},
				}},
			})
		}
	}

	return nil, nil
}

// isBatchValue reports whether typ is (or is named as, through an alias)
// *multicall.Batch.
func isBatchValue(typ types.Type) bool {
	ptr, ok := typ.(*types.Pointer)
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
