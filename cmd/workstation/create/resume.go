package create

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jpvelasco/fabrica/internal/cloud"
	"github.com/jpvelasco/fabrica/internal/ec2state"
	"github.com/jpvelasco/fabrica/internal/instanceprofile"
	"github.com/jpvelasco/fabrica/internal/state"
	"github.com/jpvelasco/fabrica/internal/workstation"
)

const waitingForCapacity = "waiting-for-capacity"

func (c command) recordCapacityFailure(st *state.State, plan *workstation.CreatePlan, resources []state.ModuleResource, cause error) error {
	st.UpsertModule(moduleName, plan.AmiID, waitingForCapacity, resources)
	if err := c.writeState(st); err != nil {
		return fmt.Errorf("%w; persisting the capacity failure: %w. Run 'fabrica workstation terminate' before creating again", cause, err)
	}
	return fmt.Errorf("%w\nRun 'fabrica workstation create' again to launch only the missing instance using the retained DCV credentials", cause)
}

func (c command) prepareResume(ctx context.Context, mod *state.ModuleState, missing []string, plan *workstation.CreatePlan) (bool, error) {
	if mod.Status != waitingForCapacity || !slices.Equal(missing, []string{cloud.TypeAWSEC2Instance}) ||
		len(mod.Resources)+1 != len(plan.RequiredResources()) {
		return false, nil
	}
	param := workstation.RecordedSessionPassword(mod)
	if !workstation.SessionPasswordScope(plan.Prefix).IsName(param) {
		return false, nil
	}
	for _, rec := range mod.Resources {
		if err := c.verifyPrerequisite(ctx, plan, rec); err != nil {
			return false, fmt.Errorf("verifying retained %s %q: %w. Restore the original prerequisites or run 'fabrica workstation terminate' before creating again", rec.TypeName, rec.Identifier, err)
		}
	}
	store, ok := c.runtime.Provider.(cloud.SecureParameterInspector)
	if !ok {
		return false, fmt.Errorf("provider cannot verify the retained DCV password parameter; use the AWS provider to retry")
	}
	if err := store.CheckSecureParameter(ctx, param); err != nil {
		return false, fmt.Errorf("verifying retained DCV password parameter: %w. Check access or run 'fabrica workstation terminate' to start over", err)
	}
	plan.SessionPasswordParameter = param
	fmt.Fprintln(c.out, "Resuming workstation create. Only the EC2 instance will be launched. Existing prerequisites and DCV credentials will be reused.")
	return true, nil
}

func (c command) verifyPrerequisite(ctx context.Context, plan *workstation.CreatePlan, rec state.ModuleResource) error {
	if rec.Identifier == "" || c.getResource == nil {
		return fmt.Errorf("cannot read the recorded resource")
	}
	external := rec.TypeName == cloud.TypeAWSIAMInstanceProfile && plan.Profile.External()
	if external != instanceprofile.IsExternal(rec) {
		return fmt.Errorf("instance profile ownership has changed")
	}
	if external {
		// ProfilePreflight has already checked that this named external profile has one role.
		if rec.Identifier != plan.InstanceProfileName {
			return fmt.Errorf("configured instance profile has changed")
		}
		return nil
	}
	r := cloud.Resource{TypeName: rec.TypeName, Identifier: rec.Identifier}
	if err := c.getResource(ctx, &r); err != nil {
		return err
	}
	var actual struct {
		GroupName, VpcId, RoleName, InstanceProfileName, Path, PermissionsBoundary string
		SecurityGroupIngress                                                       []ec2state.SGIngressRule
		Roles                                                                      []string
	}
	if err := json.Unmarshal(r.ActualState, &actual); err != nil {
		return fmt.Errorf("reading resource properties: %w", err)
	}
	path := plan.IAM.Path
	if path == "" {
		path = "/"
	}
	switch rec.TypeName {
	case cloud.TypeAWSEC2SecurityGroup:
		if actual.VpcId != plan.VPCID || actual.GroupName != plan.SGName || len(actual.SecurityGroupIngress) != 1 {
			return fmt.Errorf("security group no longer matches the configured VPC, name or ingress")
		}
		rule := actual.SecurityGroupIngress[0]
		if rule.IpProtocol != "tcp" || rule.FromPort != plan.DCVPort || rule.ToPort != plan.DCVPort || rule.CidrIp != plan.AllowedCIDR {
			return fmt.Errorf("security group ingress no longer matches the configured DCV port and CIDR")
		}
	case cloud.TypeAWSIAMRole:
		if rec.Identifier != plan.RoleName || actual.RoleName != plan.RoleName || actual.Path != path || actual.PermissionsBoundary != plan.IAM.PermissionsBoundary {
			return fmt.Errorf("IAM role no longer matches the configured name, path or boundary")
		}
	case cloud.TypeAWSIAMInstanceProfile:
		if rec.Identifier != plan.InstanceProfileName || actual.InstanceProfileName != plan.InstanceProfileName || actual.Path != path || !slices.Equal(actual.Roles, []string{plan.RoleName}) {
			return fmt.Errorf("instance profile no longer matches the configured name, path or role")
		}
	}
	return nil
}
