package gate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Every exported constructor in internal.go that mints from Facts is listed in
// InternalPermitCallers, so the server's G4 guard covers it; a new one added
// without a list entry would be callable from any handler.
func TestEveryInternalConstructorIsListed(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "internal.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || !fd.Name.IsExported() {
			continue
		}
		takesFacts := false
		for _, p := range fd.Type.Params.List {
			if id, ok := p.Type.(*ast.Ident); ok && id.Name == "Facts" {
				takesFacts = true
			}
		}
		if !takesFacts {
			continue
		}
		found++
		if _, ok := InternalPermitCallers[fd.Name.Name]; !ok {
			t.Errorf("%s mints from Facts but is not a key of InternalPermitCallers", fd.Name.Name)
		}
	}
	if found == 0 {
		t.Fatal("found no constructor taking Facts in internal.go: the scan is broken, not the code")
	}
	if _, ok := InternalPermitCallers["TestPermit"]; !ok {
		t.Error("TestPermit is not a key of InternalPermitCallers: nothing keeps production code from calling it")
	}
}
