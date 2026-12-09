// Package npmlayout checks the shape of the npm distribution (manifests,
// workflow wiring) in the Go test run; the launcher's own behavior is covered
// by `npm test`, which the Test job runs. The binary ships inside per-platform
// optional dependencies; the old postinstall download-and-extract path (with
// the Windows ZIP step that broke in #691) must not come back.
package npmlayout_test

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type manifest struct {
	Name                 string            `json:"name"`
	Version              string            `json:"version"`
	Scripts              map[string]string `json:"scripts"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	OS                   []string          `json:"os"`
	CPU                  []string          `json:"cpu"`
	Files                []string          `json:"files"`
	BinaryChecksums      json.RawMessage   `json:"binaryChecksums"`
}

// repo is the repository root; every read goes through it so a path can never
// leave the checkout.
var repo = os.DirFS(filepath.Join("..", ".."))

func readManifest(t *testing.T, path string) manifest {
	t.Helper()
	data, err := fs.ReadFile(repo, path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	return m
}

func TestLauncherHasNoInstallTimeDownload(t *testing.T) {
	launcher := readManifest(t, "npm/package.json")
	for _, hook := range []string{"preinstall", "install", "postinstall", "prepare"} {
		if cmd, ok := launcher.Scripts[hook]; ok {
			t.Errorf("npm/package.json declares scripts.%s (%q); the binary ships in the platform packages, so nothing may run at install time", hook, cmd)
		}
	}
	if launcher.BinaryChecksums != nil {
		t.Error("npm/package.json has binaryChecksums; the registry's integrity check covers the platform packages")
	}
	if _, err := fs.Stat(repo, "npm/install.js"); err == nil {
		t.Error("npm/install.js exists; the archive download and extraction path was removed on purpose")
	}
}

func TestPlatformPackagesMatchTheLauncher(t *testing.T) {
	launcher := readManifest(t, "npm/package.json")
	entries, err := fs.ReadDir(repo, "npm/packages")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := e.Name()
		pkg := readManifest(t, "npm/packages/"+dir+"/package.json")
		names = append(names, pkg.Name)
		if len(pkg.OS) != 1 || len(pkg.CPU) != 1 || dir != "fabrica-cli-"+pkg.OS[0]+"-"+pkg.CPU[0] {
			t.Errorf("%s: build directory does not match manifest os/cpu %v/%v", dir, pkg.OS, pkg.CPU)
		}
		if pin := launcher.OptionalDependencies[pkg.Name]; pkg.Version != pin {
			t.Errorf("%s: version %s does not match the launcher's pin %s", pkg.Name, pkg.Version, pin)
		}
		if !slices.Contains(pkg.Files, "bin/") {
			t.Errorf("%s: files = %v, must include bin/", dir, pkg.Files)
		}
	}
	slices.Sort(names)
	if declared := slices.Sorted(maps.Keys(launcher.OptionalDependencies)); !slices.Equal(names, declared) {
		t.Errorf("platform package names = %v, launcher optionalDependencies = %v", names, declared)
	}
}

// Publishing stays on OIDC trusted publishing with no npm token.
func TestReleasePublishesWithOIDCAndNoNPMToken(t *testing.T) {
	data, err := fs.ReadFile(repo, ".github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	wf := string(data)
	if !strings.Contains(wf, "id-token: write") {
		t.Error("release.yml no longer grants id-token: write, which npm trusted publishing needs")
	}
	if strings.Contains(wf, "secrets.NPM_TOKEN") {
		t.Error("release.yml reads secrets.NPM_TOKEN; publishing uses OIDC trusted publishing with no npm token")
	}
	for _, step := range []string{"copy-binaries.js", "Publish platform packages"} {
		if !strings.Contains(wf, step) {
			t.Errorf("release.yml is missing %q; the platform packages must be built and published before the launcher", step)
		}
	}
}
