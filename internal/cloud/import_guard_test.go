package cloud_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// internal/cloud holds the provider-agnostic interfaces, so it must stay at
// the bottom of the dependency graph: state, cost, and the commands depend on
// it, never the reverse. AGENTS.md used to ask for a manual `go list -deps`
// after changes; this test is the source of truth.
var forbiddenFromCloud = []string{"/internal/state", "/internal/cost", "/cmd"}

func TestCloudDoesNotImportStateCostOrCommands(t *testing.T) {
	module := modulePath(t)
	var violations []string
	fsys := os.DirFS(".")
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		for _, v := range forbiddenImports(t, path, string(src), module) {
			violations = append(violations, path+": imports "+v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Errorf("internal/cloud must not import internal/state, internal/cost, or cmd/* (the provider-agnostic layer sits below them):\n  %s", strings.Join(violations, "\n  "))
	}
}

// The guard must fail when the forbidden import appears, not only pass on a
// clean tree.
func TestForbiddenImportsDetectsEachBoundary(t *testing.T) {
	const module = "example.com/m"
	for _, imp := range []string{module + "/internal/state", module + "/internal/cost", module + "/cmd/horde", module + "/cmd/internal/provision"} {
		src := "package cloud\n\nimport _ \"" + imp + "\"\n"
		if got := forbiddenImports(t, "x.go", src, module); len(got) != 1 || got[0] != imp {
			t.Errorf("import %s: forbiddenImports = %v, want [%s]", imp, got, imp)
		}
	}
	allowed := "package cloud\n\nimport (\n\t_ \"" + module + "/internal/naming\"\n\t_ \"" + module + "/internal/costing\"\n\t_ \"fmt\"\n)\n"
	if got := forbiddenImports(t, "x.go", allowed, module); len(got) != 0 {
		t.Errorf("allowed imports flagged: %v", got)
	}
}

// forbiddenImports returns the import paths in src that fall under a
// forbidden package or one of its subpackages (a sibling that merely shares a
// name prefix, such as internal/costing, is not under internal/cost).
func forbiddenImports(t *testing.T, name, src, module string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parsing %s: %v", name, err)
	}
	var out []string
	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatalf("%s: bad import %s", name, imp.Path.Value)
		}
		for _, f := range forbiddenFromCloud {
			if root := module + f; p == root || strings.HasPrefix(p, root+"/") {
				out = append(out, p)
			}
		}
	}
	return out
}

// modulePath reads the module path from go.mod so the guard follows a rename.
func modulePath(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	t.Fatal("go.mod has no module line")
	return ""
}
