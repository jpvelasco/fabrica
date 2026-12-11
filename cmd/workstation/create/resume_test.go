package create

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jpvelasco/fabrica/cmd/internal/testutil"
	"github.com/jpvelasco/fabrica/internal/cloud"
	"github.com/jpvelasco/fabrica/internal/state"
	"github.com/jpvelasco/fabrica/internal/workstation"
)

type retryProvider struct {
	testutil.InstanceProfileProvider
	parameterErr error
}

func (p *retryProvider) CheckSecureParameter(_ context.Context, name string) error {
	if len(p.PutParameters) != 1 || p.PutParameters[0].Name != name {
		return cloud.ErrParameterNotFound
	}
	return p.parameterErr
}

func capacityFixture(t *testing.T, external bool) (command, *retryProvider, *state.State) {
	t.Helper()
	t.Chdir(t.TempDir())
	p := &retryProvider{}
	st := testutil.NewTestState()
	var out bytes.Buffer
	c := newTestCommand(&out, p, st)
	if external {
		c.runtime.Config.Workstation.InstanceProfile = "workload"
		p.Profiles = testutil.OneRoleProfile("workload")
	}
	p.GetResources = make(map[string]cloud.Resource)
	c.createResource = func(ctx context.Context, r *cloud.Resource) error {
		if err := p.Resources().Create(ctx, r); err != nil {
			return err
		}
		switch r.TypeName {
		case cloud.TypeAWSIAMRole:
			r.Identifier = "fabrica-workstation-role"
		case cloud.TypeAWSIAMInstanceProfile:
			r.Identifier = "fabrica-workstation-profile"
		}
		var actual map[string]any
		if err := json.Unmarshal(r.DesiredState, &actual); err != nil {
			t.Fatal(err)
		}
		actual["Path"] = "/"
		doc, err := json.Marshal(actual)
		if err != nil {
			t.Fatal(err)
		}
		p.GetResources[r.TypeName] = cloud.Resource{Identifier: r.Identifier, ActualState: doc}
		return nil
	}
	c.getResource = p.Resources().Get
	p.CreateErr = map[string]error{cloud.TypeAWSEC2Instance: cloud.ErrInsufficientInstanceCapacity}
	if err := c.run(context.Background()); err == nil || !strings.Contains(err.Error(), "launch only the missing instance") {
		t.Fatalf("first launch error = %v", err)
	}
	p.CreatedTypes = nil
	p.CreateErr = nil
	return c, p, st
}

func TestCreateRetriesOnlyInstanceAfterCapacityFailure(t *testing.T) {
	ctx := context.Background()
	c, p, st := capacityFixture(t, false)
	if len(p.PutParameters) != 1 || len(p.DeletedParameters) != 0 {
		t.Fatal("capacity failure must keep the original DCV parameter for retry")
	}
	first, err := os.ReadFile(workstation.CredentialsFile)
	if err != nil {
		t.Fatal(err)
	}
	c.instanceType = "c7i.xlarge"
	if err := c.run(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.CreatedTypes, []string{cloud.TypeAWSEC2Instance}) {
		t.Fatalf("retry created %v", p.CreatedTypes)
	}
	inst, ok := st.GetModuleResource(moduleName, cloud.TypeAWSEC2Instance)
	if !ok || inst.Properties["sessionPasswordParameter"] != p.PutParameters[0].Name || inst.Properties["instanceType"] != c.instanceType {
		t.Fatal("retry did not reuse the parameter and requested instance type")
	}
	second, err := os.ReadFile(workstation.CredentialsFile)
	if err != nil || !bytes.Equal(first, second) || len(p.PutParameters) != 1 {
		t.Fatal("retry changed the credentials")
	}
}

func TestCapacityRetryExternalProfileAndConfirmation(t *testing.T) {
	c, p, st := capacityFixture(t, true)
	ctx := context.Background()
	c.confirm = func(_, _ string) bool { return false }
	if err := c.run(ctx); err != nil || len(p.CreatedTypes) != 0 || st.GetModule(moduleName).Status != waitingForCapacity {
		t.Fatalf("declined retry changed the inventory: %v", err)
	}
	c.assumeYes = true
	p.CreateErr = map[string]error{cloud.TypeAWSEC2Instance: cloud.ErrInsufficientInstanceCapacity}
	if err := c.run(ctx); !errors.Is(err, cloud.ErrInsufficientInstanceCapacity) || st.GetModule(moduleName).Status != waitingForCapacity {
		t.Fatalf("second capacity failure did not preserve the retry: %v", err)
	}
	p.CreateErr = nil
	if err := c.run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx); err != nil || len(p.CreatedTypes) != 2 || len(p.PutParameters) != 1 || len(p.DeletedParameters) != 0 {
		t.Fatalf("expected one launch per retry and an idempotent completed create: %v", err)
	}
}

func TestCapacityRetryRejectsUnverifiedInventory(t *testing.T) {
	unreadable := errors.New("unreadable")
	for _, tc := range []struct {
		name   string
		change func(*command, *retryProvider, *state.ModuleState)
	}{
		{"unknown failure", func(_ *command, _ *retryProvider, m *state.ModuleState) { m.Status = "provisioning" }},
		{"duplicate", func(_ *command, _ *retryProvider, m *state.ModuleState) {
			m.Resources = append(m.Resources, m.Resources[0])
		}},
		{"missing role", func(_ *command, _ *retryProvider, m *state.ModuleState) {
			m.Resources = slices.Delete(m.Resources, 1, 2)
		}},
		{"empty ID", func(_ *command, _ *retryProvider, m *state.ModuleState) { m.Resources[0].Identifier = "" }},
		{"foreign parameter", func(_ *command, _ *retryProvider, m *state.ModuleState) {
			m.Resources[0].Properties[workstation.SessionPasswordProperty] = "/other"
		}},
		{"unreadable resource", func(c *command, _ *retryProvider, _ *state.ModuleState) {
			c.getResource = func(context.Context, *cloud.Resource) error { return unreadable }
		}},
		{"malformed properties", func(_ *command, p *retryProvider, _ *state.ModuleState) { delete(p.GetResources, cloud.TypeAWSIAMRole) }},
		{"other VPC", func(c *command, _ *retryProvider, _ *state.ModuleState) {
			c.runtime.Config.Workstation.VPCId = "vpc-other"
		}},
		{"changed ingress", func(c *command, _ *retryProvider, _ *state.ModuleState) {
			c.runtime.Config.Workstation.AllowedCIDR = "192.0.2.0/24"
		}},
		{"changed role path", func(c *command, _ *retryProvider, _ *state.ModuleState) {
			c.runtime.Config.Workstation.IAM.Path = "/changed/"
		}},
		{"wrong profile", func(_ *command, _ *retryProvider, m *state.ModuleState) { m.Resources[2].Identifier = "different" }},
		{"ownership mismatch", func(_ *command, _ *retryProvider, m *state.ModuleState) {
			m.Resources[2].Properties = map[string]string{"external": "true"}
		}},
		{"parameter missing", func(_ *command, p *retryProvider, _ *state.ModuleState) { p.parameterErr = cloud.ErrParameterNotFound }},
		{"cannot inspect parameters", func(c *command, _ *retryProvider, _ *state.ModuleState) {
			c.runtime.Provider = &testutil.TestProvider{}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p, st := capacityFixture(t, false)
			tc.change(&c, p, st.GetModule(moduleName))
			if err := c.run(context.Background()); err == nil || len(p.CreatedTypes) != 0 || len(p.PutParameters) != 1 || len(p.DeletedParameters) != 0 {
				t.Fatalf("unverified retry mutated the workstation or returned success: %v", err)
			}
		})
	}
}

func TestCapacityRetryConsumesPermissionBeforeLaunching(t *testing.T) {
	c, p, st := capacityFixture(t, false)
	ctx := context.Background()
	write := c.writeState
	c.writeState = func(*state.State) error { return errors.New("state unavailable") }
	if err := c.run(ctx); err == nil || !strings.Contains(err.Error(), "before launch") || len(p.CreatedTypes) != 0 {
		t.Fatalf("launched without recording the attempt: %v", err)
	}
	// The previous durable record still permits a retry after the failed write.
	st.GetModule(moduleName).Status = waitingForCapacity
	c.writeState = write
	p.CreateErr = map[string]error{cloud.TypeAWSEC2Instance: errors.New("request timed out")}
	if err := c.run(ctx); err == nil || st.GetModule(moduleName).Status == waitingForCapacity || len(p.DeletedParameters) != 0 {
		t.Fatalf("uncertain launch left another retry enabled or deleted the credential: %v", err)
	}
	if err := c.run(ctx); err == nil || len(p.CreatedTypes) != 1 {
		t.Fatalf("relaunched after an uncertain outcome: %v", err)
	}
}

func TestCapacityFailureStateWriteError(t *testing.T) {
	c, p, _ := capacityFixture(t, true)
	p.CreateErr = map[string]error{cloud.TypeAWSEC2Instance: cloud.ErrInsufficientInstanceCapacity}
	c.writeState = func(st *state.State) error {
		if st.GetModule(moduleName).Status == waitingForCapacity {
			return errors.New("state unavailable")
		}
		return nil
	}
	if err := c.run(context.Background()); err == nil || !strings.Contains(err.Error(), "persisting the capacity failure") {
		t.Fatalf("lost the persistence error: %v", err)
	}
	if len(p.DeletedParameters) != 0 {
		t.Fatal("failed checkpoint discarded the recorded credential")
	}
}

func TestCreateRefusesLaunchWithoutSecurityGroupID(t *testing.T) {
	t.Chdir(t.TempDir())
	p := &testutil.TestProvider{}
	c := newTestCommand(&bytes.Buffer{}, p, testutil.NewTestState())
	c.createResource = func(ctx context.Context, r *cloud.Resource) error {
		if r.TypeName == cloud.TypeAWSEC2SecurityGroup {
			return nil // A successful provider response without a physical ID.
		}
		return p.Resources().Create(ctx, r)
	}
	err := c.run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "security group ID") {
		t.Fatalf("create returned %v, want a missing security group ID error", err)
	}
	if slices.Contains(p.CreatedTypes, cloud.TypeAWSEC2Instance) || len(p.DeletedParameters) != 1 {
		t.Fatalf("created %v, deleted %d password parameters", p.CreatedTypes, len(p.DeletedParameters))
	}
}
