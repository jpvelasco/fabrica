package ami

// Tests for the encrypted, tagged bake (#507, #509): the generated recipe
// encrypts the root volume and tags the output AMI, generation fails closed
// on a recipe that would bake an unencrypted root snapshot, the build guide
// documents the encrypted bake paths, and the generated verify-ami.sh gate
// (executed under bash against a fake aws CLI) passes only an AMI whose EBS
// snapshots are all encrypted and tagged with the selected ManagedBy value.

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jpvelasco/fabrica/internal/tags"
)

// renderBuild runs the generator into a temp dir and returns it.
func renderBuild(t *testing.T) string {
	t.Helper()
	return renderBuildRoot(t, defaultRootDevice)
}

// renderBuildRoot runs the generator for a base image whose root device is
// root and returns the output dir.
func renderBuildRoot(t *testing.T, root string) string {
	t.Helper()
	return renderBuildIdentity(t, root, tags.Identity{})
}

func renderBuildIdentity(t *testing.T, root string, identity tags.Identity) string {
	t.Helper()
	dir := t.TempDir()
	c := buildCommand{
		out:       &bytes.Buffer{},
		cfg:       BuildConfig{Identity: identity, BaseImage: defaultBaseImage, Region: "us-west-2", Name: "fabrica-workstation-dcv", OutputDir: dir, RootDevice: root},
		writeFile: os.WriteFile,
		mkdirAll:  os.MkdirAll,
	}
	if err := c.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	return dir
}

func TestOwnershipArtifacts(t *testing.T) {
	identity, err := tags.ResolveIdentity("Studio_Tools.v1")
	if err != nil {
		t.Fatal(err)
	}
	dir := renderBuildIdentity(t, "/dev/xvda", identity)
	raw, err := os.ReadFile(filepath.Join(dir, "image-builder-recipe.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recipe struct {
		ParentImage string            `json:"parentImage"`
		Tags        map[string]string `json:"tags"`
		AMITags     map[string]string `json:"amiTags"`
	}
	if err := json.Unmarshal(raw, &recipe); err != nil {
		t.Fatal(err)
	}
	for _, tagSet := range []map[string]string{recipe.Tags, recipe.AMITags} {
		if tagSet["ManagedBy"] != identity.ManagedBy() || tagSet["Name"] != "fabrica-workstation-dcv" {
			t.Fatalf("wrong selected ownership or name: %v", tagSet)
		}
	}
	if recipe.ParentImage != defaultBaseImage || recipe.AMITags["FabricaModule"] != "workstation" {
		t.Fatalf("base image or module changed: %+v", recipe)
	}
	guide, err := os.ReadFile(filepath.Join(dir, "build-guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ManagedBy=Studio_Tools.v1", "Key=ManagedBy,Value=Studio_Tools.v1",
		"ResourceType=image,Tags=[{Key=ManagedBy,Value=Studio_Tools.v1}",
		"ResourceType=snapshot,Tags=[{Key=ManagedBy,Value=Studio_Tools.v1}",
	} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("guide missing %q", want)
		}
	}
	if strings.Contains(string(guide), "ManagedBy=fabrica") || strings.Contains(string(guide), "Key=ManagedBy,Value=fabrica") {
		t.Fatal("custom guide retained a default-owner selector")
	}
}

func TestBuildRecipeRootVolumeEncryptedAndAMITagged(t *testing.T) {
	dir := renderBuild(t)
	raw, err := os.ReadFile(filepath.Join(dir, "image-builder-recipe.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recipe struct {
		BlockDeviceMappings []struct {
			DeviceName string `json:"deviceName"`
			Ebs        struct {
				Encrypted *bool `json:"encrypted"`
			} `json:"ebs"`
		} `json:"blockDeviceMappings"`
		AmiTags map[string]string `json:"amiTags"`
	}
	if err := json.Unmarshal(raw, &recipe); err != nil {
		t.Fatalf("recipe JSON: %v", err)
	}
	if len(recipe.BlockDeviceMappings) != 1 || recipe.BlockDeviceMappings[0].DeviceName != "/dev/sda1" {
		t.Fatalf("blockDeviceMappings = %+v, want the /dev/sda1 root only", recipe.BlockDeviceMappings)
	}
	if enc := recipe.BlockDeviceMappings[0].Ebs.Encrypted; enc == nil || !*enc {
		t.Fatalf("root ebs.encrypted = %v, want true", enc)
	}
	for k, want := range map[string]string{"ManagedBy": "fabrica", "FabricaModule": "workstation", "Name": "fabrica-workstation-dcv"} {
		if got := recipe.AmiTags[k]; got != want {
			t.Errorf("amiTags[%s] = %q, want %q", k, got, want)
		}
	}
}

func TestValidateRecipeEncryption(t *testing.T) {
	for _, tc := range []struct {
		name, root, recipe, wantErr string
	}{
		{name: "encrypted root", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/sda1","ebs":{"encrypted":true}}]}`},
		{name: "encrypted mapping on another device than the root", root: "/dev/xvda", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/sda1","ebs":{"encrypted":true}}]}`, wantErr: "no /dev/xvda"},
		{name: "encrypted xvda root", root: "/dev/xvda", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/xvda","ebs":{"encrypted":true}}]}`},
		{name: "invalid root device", root: "xvda", recipe: `{"blockDeviceMappings":[{"deviceName":"xvda","ebs":{"encrypted":true}}]}`, wantErr: "not an EC2 device name"},
		{name: "empty root device", root: "-", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/sda1","ebs":{"encrypted":true}}]}`, wantErr: "not an EC2 device name"},
		{name: "encrypted false", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/sda1","ebs":{"encrypted":false}}]}`, wantErr: `"encrypted": true`},
		{name: "encrypted absent", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/sda1","ebs":{"volumeSize":50}}]}`, wantErr: `"encrypted": true`},
		{name: "no ebs block", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/sda1"}]}`, wantErr: `"encrypted": true`},
		{name: "only a data volume", recipe: `{"blockDeviceMappings":[{"deviceName":"/dev/sdf","ebs":{"encrypted":true}}]}`, wantErr: "no /dev/sda1"},
		{name: "no mappings", recipe: `{}`, wantErr: "no /dev/sda1"},
		{name: "invalid json", recipe: `{`, wantErr: "not valid JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.root
			switch root {
			case "":
				root = defaultRootDevice
			case "-":
				root = ""
			}
			err := validateRecipeEncryption([]byte(tc.recipe), root)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

// TestBuildRecipeUsesRootDeviceFlag: --root-device /dev/xvda puts the
// encrypted mapping (and the guide's run-instances mapping) on /dev/xvda.
func TestBuildRecipeUsesRootDeviceFlag(t *testing.T) {
	dir := renderBuildRoot(t, "/dev/xvda")
	raw, err := os.ReadFile(filepath.Join(dir, "image-builder-recipe.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := validateRecipeEncryption(raw, "/dev/xvda"); err != nil {
		t.Fatalf("recipe for /dev/xvda: %v", err)
	}
	if strings.Contains(string(raw), "/dev/sda1") {
		t.Errorf("recipe for an xvda base still maps /dev/sda1:\n%s", raw)
	}
	guide, err := os.ReadFile(filepath.Join(dir, "build-guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guide), "DeviceName=/dev/xvda,Ebs={") {
		t.Errorf("guide run-instances mapping is not on /dev/xvda")
	}
}

// TestBuildRunRefusesUnencryptedRecipe: run() returns the encryption
// check's error and does not write the recipe.
func TestBuildRunRefusesUnencryptedRecipe(t *testing.T) {
	dir := t.TempDir()
	realCmd := buildCommand{}
	c := buildCommand{
		out:      io.Discard,
		cfg:      BuildConfig{BaseImage: defaultBaseImage, Region: "us-west-2", Name: "x", OutputDir: dir, RootDevice: defaultRootDevice},
		mkdirAll: os.MkdirAll,
		writeFile: func(path string, data []byte, perm os.FileMode) error {
			if filepath.Base(path) == "image-builder-recipe.json" {
				t.Fatal("run wrote the recipe after the encryption check failed")
			}
			return os.WriteFile(path, data, perm)
		},
		renderFile: func(name string, data any) ([]byte, error) {
			if name == "image-builder.json.tmpl" {
				return []byte(`{"blockDeviceMappings":[{"deviceName":"/dev/sda1","ebs":{"encrypted":false}}]}`), nil
			}
			return realCmd.render(name, data)
		},
	}
	err := c.run()
	if err == nil || !strings.Contains(err.Error(), `"encrypted": true`) {
		t.Fatalf("err = %v, want the encryption refusal", err)
	}
}

func TestBuildValidateRootDevice(t *testing.T) {
	for _, bad := range []string{"", "xvda", "/dev/nvme0n1", "/dev/sda1 --x"} {
		c := buildCommand{cfg: BuildConfig{BaseImage: defaultBaseImage, Region: "us-west-2", Name: "x", OutputDir: "out", RootDevice: bad}}
		if err := c.validate(); err == nil || !strings.Contains(err.Error(), "--root-device") {
			t.Errorf("validate(--root-device %q) = %v, want a --root-device error", bad, err)
		}
	}
}

func TestBuildGuideDocumentsEncryptedTaggedBake(t *testing.T) {
	dir := renderBuild(t)
	raw, err := os.ReadFile(filepath.Join(dir, "build-guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	g := string(raw)
	for _, want := range []string{
		`"encrypted": true`,
		"Encrypted=true",
		"DeviceName=/dev/sda1",
		"ResourceType=image,Tags=[{Key=ManagedBy,Value=fabrica}",
		"ResourceType=snapshot,Tags=[{Key=ManagedBy,Value=fabrica}",
		"aws ec2 create-tags --region us-west-2",
		"./verify-ami.sh",
		"Exit 0 is the only pass",
		"--query 'Images[0].RootDeviceName'",
		"customer managed key (CMK)",
	} {
		if !strings.Contains(g, want) {
			t.Errorf("build guide missing %q", want)
		}
	}
}

func TestBuildWritesExecutableVerifyScript(t *testing.T) {
	dir := renderBuild(t)
	path := filepath.Join(dir, "verify-ami.sh")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
		t.Errorf("verify-ami.sh mode = %v, want owner-executable", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{"set -euo pipefail", `REGION="us-west-2"`, "describe-images", "describe-snapshots", "ManagedBy"} {
		if !strings.Contains(s, want) {
			t.Errorf("verify-ami.sh missing %q", want)
		}
	}
	// The gate is read-only: it never creates, tags, copies, or deletes.
	for _, banned := range []string{"aws ec2 create-", "aws ec2 copy-", "aws ec2 delete-", "aws ec2 deregister-"} {
		for _, line := range strings.Split(s, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), banned) {
				t.Errorf("verify-ami.sh runs a mutating command: %q", line)
			}
		}
	}
}

// fakeAWS is a stand-in aws CLI. It answers the four queries verify-ami.sh
// makes from environment variables and fails when FAKE_AWS_FAIL is set.
const fakeAWS = `#!/usr/bin/env bash
if [ -n "${FAKE_AWS_FAIL:-}" ]; then echo "fake aws: AccessDenied" >&2; exit 254; fi
args="$*"
case "$args" in
  *describe-images*RootDeviceName*) printf '%s\n' "$FAKE_ROOT_DEVICE" ;;
  *describe-images*DeviceName==*) printf '%s\n' "$FAKE_ROOT_ENCRYPTED" ;;
  *describe-images*Ebs.Encrypted*) printf '%s\n' "$FAKE_IMAGE_ENCRYPTED" ;;
  *describe-images*Ebs.SnapshotId*) printf '%s\n' "$FAKE_SNAPSHOTS" ;;
  *describe-snapshots*Snapshots\[0\].Encrypted*) printf '%s\n' "$FAKE_SNAPSHOT_ENCRYPTED" ;;
  *describe-snapshots*ManagedBy*) printf '%s\n' "$FAKE_SNAPSHOT_MANAGEDBY" ;;
  *) echo "fake aws: unexpected call: $args" >&2; exit 99 ;;
esac
`

func TestVerifyAMIScriptGate(t *testing.T) {
	for _, owner := range []string{"", "Studio_Tools.v1"} {
		t.Run(owner, func(t *testing.T) {
			identity, err := tags.ResolveIdentity(owner)
			if err != nil {
				t.Fatal(err)
			}
			testVerifyAMIScriptGate(t, identity)
		})
	}
}

func testVerifyAMIScriptGate(t *testing.T, identity tags.Identity) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("executed gate runs under a POSIX shell; the linux and macOS legs run it")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	dir := renderBuildIdentity(t, defaultRootDevice, identity)
	script := filepath.Join(dir, "verify-ami.sh")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(fakeAWS), 0o755); err != nil { // #nosec G306 -- test-only fake CLI must be executable
		t.Fatal(err)
	}

	pass := map[string]string{
		"FAKE_ROOT_DEVICE":        "/dev/sda1",
		"FAKE_ROOT_ENCRYPTED":     "True",
		"FAKE_IMAGE_ENCRYPTED":    "True",
		"FAKE_SNAPSHOTS":          "test-root-snapshot",
		"FAKE_SNAPSHOT_ENCRYPTED": "True",
		"FAKE_SNAPSHOT_MANAGEDBY": identity.ManagedBy(),
	}
	with := func(over map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range pass {
			m[k] = v
		}
		for k, v := range over {
			m[k] = v
		}
		return m
	}
	otherOwner := "fabrica"
	if identity.ManagedBy() == otherOwner {
		otherOwner = "Studio_Tools.v1"
	}
	mismatch := "not tagged ManagedBy=" + identity.ManagedBy()
	for _, tc := range []struct {
		name     string
		args     []string
		env      map[string]string
		wantCode int
		wantOut  string
	}{
		{name: "encrypted and tagged passes", args: []string{"test-image"}, env: pass, wantCode: 0, wantOut: "OK: AMI test-image root /dev/sda1 is encrypted; 1 EBS snapshot(s), all encrypted and tagged ManagedBy=" + identity.ManagedBy()},
		{name: "xvda root encrypted passes", args: []string{"test-image"}, env: with(map[string]string{"FAKE_ROOT_DEVICE": "/dev/xvda"}), wantCode: 0, wantOut: "root /dev/xvda is encrypted"},
		{name: "missing root device name fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_ROOT_DEVICE": "None"}), wantCode: 1, wantOut: "no usable root device name (RootDeviceName=None)"},
		{name: "malformed root device name fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_ROOT_DEVICE": "/dev/sda1' || true"}), wantCode: 1, wantOut: "no usable root device name"},
		{name: "root mapping not encrypted fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_ROOT_DEVICE": "/dev/xvda", "FAKE_ROOT_ENCRYPTED": "False"}), wantCode: 1, wantOut: "root device /dev/xvda of AMI test-image is not an encrypted EBS mapping (Encrypted=False)"},
		{name: "root device without a mapping fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_ROOT_DEVICE": "/dev/xvda", "FAKE_ROOT_ENCRYPTED": "None"}), wantCode: 1, wantOut: "Encrypted=None"},
		{name: "two snapshots pass", args: []string{"test-image"}, env: with(map[string]string{"FAKE_IMAGE_ENCRYPTED": "True\tTrue", "FAKE_SNAPSHOTS": "root\tdata"}), wantCode: 0, wantOut: "2 EBS snapshot(s)"},
		{name: "unencrypted image mapping fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_IMAGE_ENCRYPTED": "False"}), wantCode: 1, wantOut: "not encrypted (Encrypted=False)"},
		{name: "one of two unencrypted fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_IMAGE_ENCRYPTED": "True\tFalse"}), wantCode: 1, wantOut: "not encrypted"},
		{name: "missing image (None) fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_IMAGE_ENCRYPTED": "None"}), wantCode: 1, wantOut: "Encrypted=None"},
		{name: "no EBS snapshots fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_IMAGE_ENCRYPTED": ""}), wantCode: 1, wantOut: "no EBS snapshots"},
		{name: "unencrypted snapshot fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_SNAPSHOT_ENCRYPTED": "False"}), wantCode: 1, wantOut: "snapshot test-root-snapshot of AMI test-image is not encrypted"},
		{name: "untagged snapshot fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_SNAPSHOT_MANAGEDBY": "None"}), wantCode: 1, wantOut: mismatch},
		{name: "other valid owner fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_SNAPSHOT_MANAGEDBY": otherOwner}), wantCode: 1, wantOut: "Key=ManagedBy,Value=" + identity.ManagedBy()},
		{name: "different owner fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_SNAPSHOT_MANAGEDBY": "studio-other"}), wantCode: 1, wantOut: mismatch},
		{name: "case-only mismatch fails", args: []string{"test-image"}, env: with(map[string]string{"FAKE_SNAPSHOT_MANAGEDBY": strings.ToUpper(identity.ManagedBy())}), wantCode: 1, wantOut: mismatch},
		{name: "aws error fails closed", args: []string{"test-image"}, env: with(map[string]string{"FAKE_AWS_FAIL": "1"}), wantCode: 254, wantOut: "AccessDenied"},
		{name: "missing argument", args: nil, env: pass, wantCode: 2, wantOut: "usage:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bash, append([]string{script}, tc.args...)...) // #nosec G204 -- test runs the generated gate script
			env := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			for k, v := range tc.env {
				env = append(env, k+"="+v)
			}
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				exitErr, ok := err.(*exec.ExitError)
				if !ok {
					t.Fatalf("running gate: %v", err)
				}
				code = exitErr.ExitCode()
			}
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d; output:\n%s", code, tc.wantCode, out)
			}
			if !strings.Contains(string(out), tc.wantOut) {
				t.Fatalf("output missing %q:\n%s", tc.wantOut, out)
			}
		})
	}
}
