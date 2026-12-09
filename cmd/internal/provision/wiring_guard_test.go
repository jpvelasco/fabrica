package provision

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Create and setup commands must pass provision.VPCResolver(rt.Provider) into
// the plan constructors that take a resolver, so a plan resolves the account
// default VPC when config omits vpcId/subnetId. A nil resolver silently skips
// that resolution, and an inline type assertion drifts from the helper. AGENTS.md
// states the rule; this test enforces it.
//
// ddc.NewEdgePlan is deliberately absent: a region add/destroy gets its VPC
// lookups from the region-scoped view, not from the provider.
var resolverConstructors = map[string]bool{
	"ci.NewCreatePlan":          true,
	"ddc.NewSetupPlan":          true,
	"horde.NewAgentsCreatePlan": true,
	"horde.NewCreatePlan":       true,
	"lore.NewCreatePlan":        true,
	"perforce.NewCreatePlan":    true,
	"workstation.NewCreatePlan": true,
}

// vpcHelperFile is the one place allowed to type-assert a provider to
// cloud.VPCResolver: it is the helper every command goes through.
const vpcHelperFile = "internal/vpc.go"

func TestCommandsWireVPCResolverThroughTheHelper(t *testing.T) {
	fsys := os.DirFS(filepath.Join("..", "..")) // cmd/
	var violations []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel := path
		if rel == vpcHelperFile || strings.HasSuffix(rel, "/provision/vpc.go") {
			return nil
		}
		src, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		for _, v := range wiringViolations(t, rel, string(src)) {
			violations = append(violations, rel+": "+v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Errorf("VPC resolver wiring must go through provision.VPCResolver(rt.Provider):\n  %s", strings.Join(violations, "\n  "))
	}
}

func TestWiringViolationsDetectsBypasses(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"nil resolver", `package p
func f() { _, _ = horde.NewCreatePlan(ctx, prefix, cfg, account, region, nil, nil) }`, "horde.NewCreatePlan"},
		{"inline type assertion", `package p
func f() { vr, _ := p.(cloud.VPCResolver); _, _ = ci.NewCreatePlan(ctx, prefix, cfg, a, r, u, vr) }`, "type assertion"},
		{"helper through a variable", `package p
func f() { r := provision.VPCResolver(p); _, _ = ddc.NewSetupPlan(ctx, prefix, cfg, a, r, r) }`, "ddc.NewSetupPlan"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(wiringViolations(t, "x.go", tc.src), "\n")
			if !strings.Contains(got, tc.want) {
				t.Errorf("wiringViolations = %q, want it to mention %q", got, tc.want)
			}
		})
	}
	clean := `package p
func f() { _, _ = horde.NewCreatePlan(ctx, prefix, cfg, a, r, provision.VPCResolver(rt.Provider), cidr); _ = ddc.NewEdgePlan(ctx, view.VPCs) }`
	if got := wiringViolations(t, "x.go", clean); len(got) != 0 {
		t.Errorf("the helper call and the exempt region constructor were flagged: %v", got)
	}
}

// wiringViolations parses src and reports plan-constructor calls that do not
// pass a provision.VPCResolver(...) call, and inline type assertions to
// cloud.VPCResolver. Matching is by the identifiers a file uses for these
// packages, which every command in this repo imports unaliased.
func wiringViolations(t *testing.T, name, src string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parsing %s: %v", name, err)
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if key := selectorName(x.Fun); resolverConstructors[key] && !hasHelperArg(x) {
				out = append(out, key+" must be passed provision.VPCResolver(<provider>); do not pass nil or a hand-built resolver")
			}
		case *ast.TypeAssertExpr:
			if selectorName(x.Type) == "cloud.VPCResolver" {
				out = append(out, "inline type assertion to cloud.VPCResolver; call provision.VPCResolver instead")
			}
		}
		return true
	})
	return out
}

// selectorName renders pkg.Name for a selector expression, or "".
func selectorName(e ast.Expr) string {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	return id.Name + "." + sel.Sel.Name
}

// hasHelperArg reports whether any argument is a call to provision.VPCResolver.
func hasHelperArg(call *ast.CallExpr) bool {
	for _, a := range call.Args {
		if c, ok := a.(*ast.CallExpr); ok && selectorName(c.Fun) == "provision.VPCResolver" {
			return true
		}
	}
	return false
}
