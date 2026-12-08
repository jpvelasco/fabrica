package horde

import (
	"encoding/json"

	"github.com/jpvelasco/fabrica/internal/ec2state"
	"github.com/jpvelasco/fabrica/internal/iamrole"
)

// SGDesiredState returns the Cloud Control desired-state JSON for the Horde
// security group. Opens the unique application listeners to AllowedCIDR.
func SGDesiredState(plan *CreatePlan) (json.RawMessage, error) {
	var rules []ec2state.SGIngressRule
	connection := Connection{Port: plan.Port, GRPCPort: plan.GRPCPort}
	for i, port := range connection.ListenerPorts() {
		description := "Horde API + web UI"
		if i > 0 {
			description = "Horde gRPC (agent connections)"
		}
		rules = append(rules, ec2state.SGIngressRule{IpProtocol: "tcp", FromPort: port, ToPort: port, CidrIp: plan.AllowedCIDR, Description: description})
	}
	return ec2state.SGDesiredState(
		plan.SGName,
		"Fabrica-managed security group for Horde coordinator",
		plan.VPCID,
		rules,
		map[string]string{"FabricaModule": "horde"},
	)
}

// InstanceDesiredState returns the Cloud Control desired-state JSON for the
// Horde EC2 instance. ImageId is the user-provided AMI ID from HordeConfig.
// When instanceProfileName is non-empty, the instance is attached to that IAM
// instance profile (required for SSM access).
//
// The single block device mapping is the root volume on the AMI's own root
// device (plan.RootDeviceName), encrypted at launch so the root is protected
// even when the AMI snapshot is not and account EBS default encryption is
// off (#513). It is deleted with the instance (#758): the coordinator has no
// separate data volume, so a retained root would be an orphan that keeps billing.
func InstanceDesiredState(plan *CreatePlan, sgID, userData, instanceProfileName string) (json.RawMessage, error) {
	spec := ec2state.InstanceSpec{
		ImageID:         plan.AmiID,
		InstanceType:    plan.InstanceType,
		SubnetID:        plan.SubnetID,
		SecurityGroupID: sgID,
		UserData:        userData,
		VolumeSize:      plan.VolumeSize,
		InstanceName:    plan.InstanceName,
	}

	dsOpts := []ec2state.DesiredStateOption{
		ec2state.WithDeleteOnTermination(true),
		ec2state.WithDeviceName(plan.RootDeviceName),
		ec2state.WithEncryptedVolume(),
		ec2state.WithExtraTags("FabricaModule", "horde"),
	}
	if instanceProfileName != "" {
		dsOpts = append(dsOpts, ec2state.WithIAMProfile(instanceProfileName))
	}

	return ec2state.Build(spec, dsOpts...)
}

// RoleDesiredState returns Cloud Control desired-state for the Horde EC2
// instance role (SSM managed instance core). When the plan names a service-
// token parameter, the role may also overwrite exactly that SecureString so
// cloud-init can publish the Horde service-account token.
func RoleDesiredState(plan *CreatePlan) (json.RawMessage, error) {
	policies := []map[string]any{iamrole.SSMOutputPolicy(plan.Prefix, plan.Region, plan.Account)}
	if plan.ServiceTokenParameter != "" {
		arn, err := ServiceTokenParameterARN(plan.Region, plan.Account, plan.ServiceTokenParameter)
		if err != nil {
			return nil, err
		}
		policies = append(policies, iamrole.SSMParameterWritePolicy(ServiceTokenPolicyName(plan.Prefix), arn))
	}
	return iamrole.RoleDocument(plan.RoleName, iamrole.ServiceEC2, []string{
		"arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore",
	}, policies, map[string]string{"FabricaModule": "horde"},
		iamrole.Options(plan.IAM.Path, plan.IAM.PermissionsBoundary)...)
}

// InstanceProfileDesiredState returns Cloud Control desired-state for the
// instance profile that wraps the Horde EC2 role.
func InstanceProfileDesiredState(plan *CreatePlan) (json.RawMessage, error) {
	return ec2state.InstanceProfileDesiredState(plan.InstanceProfileName, plan.RoleName, ec2state.ProfileOptions(plan.IAM.Path)...)
}
