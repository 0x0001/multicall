package multicall

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"strings"
	"testing"
)

// exposedCodecPairs lists the package-level TryPack*/Unpack* pairs from
// multicall.go by their Go names; referencing the variables as values
// makes the compiler vouch they exist.
var exposedCodecPairs = map[string][2]any{
	"GetBasefee":                {TryPackGetBasefee, UnpackGetBasefee},
	"GetBlockHash":              {TryPackGetBlockHash, UnpackGetBlockHash},
	"GetBlockNumber":            {TryPackGetBlockNumber, UnpackGetBlockNumber},
	"GetChainId":                {TryPackGetChainId, UnpackGetChainId},
	"GetCurrentBlockCoinbase":   {TryPackGetCurrentBlockCoinbase, UnpackGetCurrentBlockCoinbase},
	"GetCurrentBlockDifficulty": {TryPackGetCurrentBlockDifficulty, UnpackGetCurrentBlockDifficulty},
	"GetCurrentBlockGasLimit":   {TryPackGetCurrentBlockGasLimit, UnpackGetCurrentBlockGasLimit},
	"GetCurrentBlockTimestamp":  {TryPackGetCurrentBlockTimestamp, UnpackGetCurrentBlockTimestamp},
	"GetEthBalance":             {TryPackGetEthBalance, UnpackGetEthBalance},
	"GetLastBlockHash":          {TryPackGetLastBlockHash, UnpackGetLastBlockHash},
}

// TestBuiltinCodecsExposeAllABIViewMethods keeps exposedCodecPairs in sync
// with the Multicall3 ABI: every view method the ABI carries must have a
// package-level pair here, and the map must not carry methods the ABI
// lacks. Regenerating bindings with new view methods fails this test until
// the pair is added.
func TestBuiltinCodecsExposeAllABIViewMethods(t *testing.T) {
	// Clone: the loop deletes entries, and the package-level map has to
	// survive repeated runs (-count=2) and other tests.
	exposed := maps.Clone(exposedCodecPairs)

	parsed := parsedMulticall3()
	for name, method := range parsed.Methods {
		// ABI names are camelCase; abigen uppercases the first letter
		// for the generated Go methods.
		goName := strings.ToUpper(name[:1]) + name[1:]
		_, isExposed := exposed[goName]
		if method.StateMutability == "view" && !isExposed {
			t.Errorf("ABI view method %s has no package-level TryPack%s/Unpack%s pair", name, goName, goName)
		}
		if method.StateMutability != "view" && isExposed {
			t.Errorf("package-level pair for %s exists, but the ABI method is not a view method", goName)
		}
		delete(exposed, goName)
	}
	for name := range exposed {
		t.Errorf("package-level TryPack%s/Unpack%s pair exists, but the ABI has no such method", name, name)
	}
}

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
