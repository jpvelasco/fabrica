// Package workflows pins the safety properties of the Dependabot auto-merge
// workflow, which is the one workflow here that acts on PRs without a human.
package workflows_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var repo = os.DirFS(filepath.Join("..", ".."))

func TestDependabotAutoMergeStaysNarrow(t *testing.T) {
	data, err := fs.ReadFile(repo, ".github/workflows/dependabot-auto-merge.yml")
	if err != nil {
		t.Fatalf("reading the auto-merge workflow: %v", err)
	}
	wf := string(data)

	required := map[string]string{
		"github.actor == 'dependabot[bot]'":       "must only run for Dependabot",
		"version-update:semver-patch":             "patch bumps are the eligible set",
		"version-update:semver-minor":             "minor bumps are the eligible set",
		"gh pr merge \"$PR_URL\" --auto --squash": "must enable auto-merge, never merge directly",
		".github/workflows/release.yml)":          "must refuse the publish workflow",
		"grep -q 'npm publish'":                   "must refuse any workflow that runs npm publish",
		"permissions: {}":                         "the workflow default must grant nothing",
		"dependabot/fetch-metadata@":              "update type comes from fetch-metadata",
	}
	for needle, why := range required {
		if !strings.Contains(wf, needle) {
			t.Errorf("auto-merge workflow lost %q: %s", needle, why)
		}
	}

	forbidden := map[string]string{
		"pull_request_target":  "would run with write access on attacker-influenced refs",
		"--admin":              "auto-merge must wait for the required checks",
		"semver-major)":        "majors are never eligible",
		"gh pr merge --squash": "a direct merge skips the required checks wait",
	}
	for needle, why := range forbidden {
		if strings.Contains(wf, needle) {
			t.Errorf("auto-merge workflow contains %q: %s", needle, why)
		}
	}
}
