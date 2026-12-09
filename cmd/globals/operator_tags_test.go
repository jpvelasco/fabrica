package globals_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jpvelasco/fabrica/cmd/globals"
	"github.com/jpvelasco/fabrica/internal/config"
)

// Directories that may touch Config.Cloud.AWS.Tags: the config package that
// defines and loads it, this package's accessor, the AWS provider that merges
// it onto every Cloud Control create, and the fixture seeder tests share.
var operatorTagOwners = []string{
	"cmd/globals/",
	"cmd/internal/testutil/",
	"internal/cloud/aws/",
	"internal/config/",
}

func TestOperatorTagsAreOnlyReadThroughTheRuntime(t *testing.T) {
	fsys := os.DirFS(filepath.Join("..", ".."))
	var violations []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Dot-directories (.git, .private scratch copies) and vendored or
			// installed trees are not this module's source.
			if name := d.Name(); path != "." && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || ownsOperatorTags(path) {
			return nil
		}
		src, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		for _, v := range operatorTagReads(t, path, string(src)) {
			violations = append(violations, path+": "+v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Errorf("read operator tags through Runtime.OperatorTags(), not Config.Cloud.AWS.Tags (a read that skips the accessor is how new create paths lost cloud.aws.tags):\n  %s", strings.Join(violations, "\n  "))
	}
}

func TestOperatorTagReadsAreDetected(t *testing.T) {
	bad := `package p
func f() { _ = c.runtime.Config.Cloud.AWS.Tags }`
	if got := operatorTagReads(t, "x.go", bad); len(got) != 1 {
		t.Errorf("direct read: operatorTagReads = %v, want one violation", got)
	}
	ok := `package p
func f() { _ = c.runtime.OperatorTags(); _ = cfg.Cloud.AWS.Region; _ = cfg.Cloud.AWS.VolumeRequestTags }`
	if got := operatorTagReads(t, "x.go", ok); len(got) != 0 {
		t.Errorf("accessor and sibling fields flagged: %v", got)
	}
}

func ownsOperatorTags(path string) bool {
	for _, dir := range operatorTagOwners {
		if strings.HasPrefix(path, dir) {
			return true
		}
	}
	return false
}

// operatorTagReads reports every <expr>.Cloud.AWS.Tags selector in src.
func operatorTagReads(t *testing.T, name, src string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parsing %s: %v", name, err)
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && isAWSTagsSelector(sel) {
			out = append(out, "reads Cloud.AWS.Tags directly; use Runtime.OperatorTags()")
		}
		return true
	})
	return out
}

func isAWSTagsSelector(sel *ast.SelectorExpr) bool {
	if sel.Sel.Name != "Tags" {
		return false
	}
	aws, ok := sel.X.(*ast.SelectorExpr)
	if !ok || aws.Sel.Name != "AWS" {
		return false
	}
	cloud, ok := aws.X.(*ast.SelectorExpr)
	return ok && cloud.Sel.Name == "Cloud"
}

func TestOperatorTagsReturnsACopy(t *testing.T) {
	cfg := config.Defaults()
	cfg.Cloud.AWS.Tags = map[string]string{"team": "platform"}
	rt := globals.Runtime{Config: cfg}

	got := rt.OperatorTags()
	if got["team"] != "platform" {
		t.Fatalf("OperatorTags = %v, want team=platform", got)
	}
	got["team"] = "mutated"
	if cfg.Cloud.AWS.Tags["team"] != "platform" {
		t.Error("mutating the returned map changed the config")
	}
}

func TestOperatorTagsNilWhenUnsetOrUnloaded(t *testing.T) {
	if got := (globals.Runtime{}).OperatorTags(); got != nil {
		t.Errorf("unloaded runtime: OperatorTags = %v, want nil", got)
	}
	if got := (globals.Runtime{Config: config.Defaults()}).OperatorTags(); got != nil {
		t.Errorf("no tags configured: OperatorTags = %v, want nil", got)
	}
}
