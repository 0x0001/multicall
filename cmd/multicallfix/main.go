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
// Explicit instantiation is preserved: multicall.Add[T](batch, ...) becomes
// batch.Add[T](...). T is not always inferable from the arguments alone — a
// literal nil unpack leaves no trace of it — so dropping it could produce
// code that no longer compiles.
//
// The tool removes the multicall import if the file no longer references it.
// Run gofmt afterwards for final formatting.
package main

import (
	"bytes"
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
// rewrites to their *Batch method equivalents: all of them, including the
// generic ones — generic shims carry no //go:fix inline (go fix drops the
// type argument and emits uncompilable code where T is not inferable), so
// this tool is their only automatic migration. The non-generic AddCall
// does carry the directive; TestDeprecatedFuncsMatchGoFixShims keeps the
// lists from drifting apart.
var deprecatedFuncs = []string{"Add", "AddWithCallback", "AddCall"}

func run(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		// Most files of a target package never import multicall; skip
		// them before paying for a full AST walk. (Dot imports cannot be
		// rewritten by the selector logic below, so skipping is safe.)
		if !importsMulticall(file) {
			continue
		}
		// refs counts this file's references to the multicall package
		// that were not rewritten away: every package reference counts
		// +1, and every rewritten deprecated call removes its own
		// reference again. A count of zero at the end of the file means
		// the import itself can go.
		refs := 0
		// src caches the file's source text, read lazily on the first
		// rewrite that needs it.
		var src []byte

		ast.Inspect(file, func(n ast.Node) bool {
			// Count references to the multicall package (import name uses).
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok {
					if pkgName, ok := pass.TypesInfo.Uses[id].(*types.PkgName); ok && pkgName.Imported().Path() == pkgPath {
						refs++
					}
				}
			}

			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			// Unwrap explicit instantiation: multicall.Add[T](batch, ...),
			// remembering the [T] span to re-attach below. The type argument
			// is kept in the rewrite: T is not always inferable at the method
			// call site (a literal nil unpack leaves nothing to infer from),
			// and instantiating the method with the same type argument is
			// always valid.
			fun := call.Fun
			var typeArgs [2]token.Pos // [T] span; invalid positions when absent
			switch idx := fun.(type) {
			case *ast.IndexExpr:
				fun, typeArgs[0], typeArgs[1] = idx.X, idx.Lbrack, idx.Rbrack+1
			case *ast.IndexListExpr:
				fun, typeArgs[0], typeArgs[1] = idx.X, idx.Lbrack, idx.Rbrack+1
			}
			sel, ok := fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
			if !ok || fn.Pkg() == nil || fn.Pkg().Path() != pkgPath {
				return true
			}
			if fn.Signature().Recv() != nil || !slices.Contains(deprecatedFuncs, fn.Name()) {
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
			if src == nil {
				text, err := pass.ReadFile(pass.Fset.Position(file.Pos()).Filename)
				if err != nil {
					return true // source unavailable
				}
				src = text
			}
			arg0 := receiverText(pass.Fset, src, call.Args[0])
			if arg0 == "" {
				return true
			}
			inst := ""
			if typeArgs[0].IsValid() {
				inst = sliceText(pass.Fset, src, typeArgs[0], typeArgs[1])
				if inst == "" {
					return true
				}
			}
			start, end := call.Fun.Pos(), call.Args[1].Pos()
			pass.Report(analysis.Diagnostic{
				Pos:      start,
				End:      end,
				Category: "rewrite",
				Message:  fmt.Sprintf("multicall.%s is deprecated; use %s.%s instead", fn.Name(), arg0, fn.Name()),
				SuggestedFixes: []analysis.SuggestedFix{{
					Message: fmt.Sprintf("rewrite as %s.%s%s(...)", arg0, fn.Name(), inst),
					TextEdits: []analysis.TextEdit{{
						Pos:     start,
						End:     end,
						NewText: []byte(arg0 + "." + fn.Name() + inst + "("),
					}},
				}},
			})

			refs-- // the rewritten call's package reference is gone
			return true
		})

		// Drop the multicall import from the file when no reference
		// survives the rewrite.
		if refs != 0 {
			continue
		}
		for _, decl := range file.Decls {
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
				if imp.Name != nil && imp.Name.Name != "" {
					// Blank and aliased imports are not plain
					// references; rewriting never retires them.
					continue
				}
				diag := analysis.Diagnostic{
					Pos:      imp.Pos(),
					End:      imp.End(),
					Category: "rewrite",
					Message:  "multicall import is no longer used",
				}
				// Delete the whole line — including its newline — when
				// the import sits alone on it. With other tokens sharing
				// the line (unformatted input), a line-wide edit would eat
				// the neighbors, so report only.
				if start, end, ok := importLineSpan(pass.Fset, src, d, imp); ok {
					diag.SuggestedFixes = []analysis.SuggestedFix{{
						Message: "remove unused import",
						TextEdits: []analysis.TextEdit{{
							Pos:     start,
							End:     end,
							NewText: nil,
						}},
					}}
				}
				pass.Report(diag)
			}
		}
	}

	return nil, nil
}

// importsMulticall reports whether file imports the multicall package
// under any (non-dot) name.
func importsMulticall(file *ast.File) bool {
	for _, imp := range file.Imports {
		if path, err := strconv.Unquote(imp.Path.Value); err == nil && path == pkgPath {
			return true
		}
	}
	return false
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

// importLineSpan locates imp's whole-line deletion span: from the start
// of the line holding the import — the `import` keyword for the
// single-import form — through the line's newline. A trailing line
// comment goes with the line; ok is false when other tokens share it,
// where deleting the span would eat them.
func importLineSpan(fset *token.FileSet, src []byte, d *ast.GenDecl, imp *ast.ImportSpec) (start, end token.Pos, ok bool) {
	tf := fset.File(imp.Pos())
	if tf == nil {
		return 0, 0, false
	}
	start = tf.LineStart(tf.Line(imp.Pos()))
	if !d.Lparen.IsValid() {
		start = d.Pos() // take the `import` keyword with the spec
	}
	line := tf.Line(imp.End())
	if line < tf.LineCount() {
		end = tf.LineStart(line + 1) // includes the newline
	} else {
		end = tf.Pos(tf.Size()) // last line, no trailing newline
	}
	so, po := tf.Offset(start), tf.Offset(imp.Pos())
	ie, eo := tf.Offset(imp.End()), tf.Offset(end)
	if so < 0 || po < so || eo > len(src) || ie > eo {
		return 0, 0, false
	}
	if before := bytes.TrimSpace(src[so:po]); len(before) > 0 && string(before) != "import" {
		return 0, 0, false // something else precedes the import on the line
	}
	after := src[ie:eo]
	if i := bytes.Index(after, []byte("//")); i >= 0 {
		if len(bytes.TrimSpace(after[:i])) > 0 {
			return 0, 0, false // tokens between the import and the comment
		}
		after = after[:i] // the trailing comment goes with the line
	}
	if len(bytes.TrimSpace(after)) > 0 {
		return 0, 0, false // something else follows on the line
	}
	return start, end, true
}
