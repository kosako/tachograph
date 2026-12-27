package cache

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Check all platforms' source files so a platform-specific import can't
// pull aggregation or rendering back into the storage package (#624).
func TestCacheImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", fset.Position(spec.Pos()), err)
			}
			rel, ok := strings.CutPrefix(path, "github.com/kosako/tachograph/internal/")
			if !ok {
				continue
			}
			root, _, _ := strings.Cut(rel, "/")
			switch root {
			case "daily", "collector", "pricing", "config", "render":
				t.Errorf("%s: cache must not import %q", fset.Position(spec.Pos()), path)
			}
		}
	}
}
