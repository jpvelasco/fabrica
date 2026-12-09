// Package npmlayout checks the shape of the npm distribution (manifests,
// workflow wiring) in the Go test run; the launcher's own behavior is covered
// by `npm test`, which the Test job runs. The binary ships inside per-platform
// optional dependencies; the old postinstall download-and-extract path (with
// the Windows ZIP step that broke in #691) must not come back.
package npmlayout_test

import (
	"encoding/json"
	"io/fs"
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
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	var declared []string
	for name := range launcher.OptionalDependencies {
		declared = append(declared, name)
	}
	slices.Sort(dirs)
	slices.Sort(declared)
	if !slices.Equal(dirs, declared) {
		t.Fatalf("npm/packages = %v, launcher optionalDependencies = %v; they must match exactly", dirs, declared)
	}
	for _, dir := range dirs {
		pkg := readManifest(t, "npm/packages/"+dir+"/package.json")
		platform, arch, ok := strings.Cut(strings.TrimPrefix(dir, "fabrica-cli-"), "-")
		if !ok {
			t.Fatalf("%s: name is not fabrica-cli-<os>-<cpu>", dir)
		}
		if pkg.Name != dir || !slices.Equal(pkg.OS, []string{platform}) || !slices.Equal(pkg.CPU, []string{arch}) {
			t.Errorf("%s: manifest name/os/cpu = %s/%v/%v, want %s/[%s]/[%s]", dir, pkg.Name, pkg.OS, pkg.CPU, dir, platform, arch)
		}
		if pkg.Version != launcher.OptionalDependencies[dir] {
			t.Errorf("%s: version %s does not match the launcher's pin %s", dir, pkg.Version, launcher.OptionalDependencies[dir])
		}
		if !slices.Contains(pkg.Files, "bin/") {
			t.Errorf("%s: files = %v, must include bin/", dir, pkg.Files)
		}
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
