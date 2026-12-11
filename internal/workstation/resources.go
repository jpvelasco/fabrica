package workstation

import (
	"encoding/json"
	"fmt"

	"github.com/jpvelasco/fabrica/internal/cloud"
	"github.com/jpvelasco/fabrica/internal/ec2state"
	"github.com/jpvelasco/fabrica/internal/iamrole"
	"github.com/jpvelasco/fabrica/internal/naming"
)

// SGDesiredState returns the Cloud Control desired-state JSON for the workstation
// security group. Allows TCP 8443 (NICE DCV HTTPS) inbound.
func SGDesiredState(plan *CreatePlan) (json.RawMessage, error) {
	return ec2state.SGDesiredState(
		plan.SGName,
		"Fabrica-managed security group for cloud workstation (NICE DCV)",
		plan.VPCID,
		[]ec2state.SGIngressRule{
			{IpProtocol: "tcp", FromPort: plan.DCVPort, ToPort: plan.DCVPort, CidrIp: plan.AllowedCIDR, Description: "NICE DCV HTTPS"},
		},
		map[string]string{"FabricaModule": "workstation"},
	)
}

// InstanceDesiredState returns the Cloud Control desired-state JSON for the
// workstation EC2 instance. The root EBS mapping goes on the AMI's own root
// device (plan.RootDeviceName, read from the AMI at create time) and is
// encrypted at launch (#507): the flag rides the Cloud Control desired state
// and the direct RunInstances path alike, so the root volume is encrypted
// even when the AMI snapshot is not and account EBS default encryption is
// off. There is no default device: an unset or malformed root device is an
// error, because a mapping on the wrong device would leave the real root
// unencrypted.
func InstanceDesiredState(plan *CreatePlan, sgID, userData string) (json.RawMessage, error) {
	if sgID == "" {
		return nil, fmt.Errorf("workstation security group ID is missing; check the recorded security group before launching")
	}
	if !ec2state.ValidRootDeviceName(plan.RootDeviceName) {
		return nil, fmt.Errorf("workstation root device %q is unset or invalid; refusing to build a launch without an encrypted root volume mapping", plan.RootDeviceName)
	}
	dsOpts := []ec2state.DesiredStateOption{
		ec2state.WithDeviceName(plan.RootDeviceName),
		ec2state.WithEncryptedVolume(),
		ec2state.WithIAMProfile(plan.InstanceProfileName),
		ec2state.WithExtraTags("FabricaModule", "workstation"),
	}
	if plan.CreateNonce != "" {
		// The per-create nonce narrows the SDK launch path's adoption lookup
		// to this create's own instance and keys the idempotency token on it.
		dsOpts = append(dsOpts, ec2state.WithExtraTags(cloud.CreateNonceTag, plan.CreateNonce))
	}
	return ec2state.Build(
		ec2state.InstanceSpec{
			ImageID:         plan.AmiID,
			InstanceType:    plan.InstanceType,
			SubnetID:        plan.SubnetID,
			SecurityGroupID: sgID,
			UserData:        userData,
			VolumeSize:      plan.VolumeSize,
			InstanceName:    plan.InstanceName,
		},
		dsOpts...,
	)
}

// DCVLicensePolicyName is the inline policy that grants s3:GetObject on the
// regional DCV license bucket (DCVLicenseBucket) and nothing else.
func DCVLicensePolicyName(p naming.Prefix) string {
	return p.For("workstation", "dcv", "license")
}

// DCVLicenseBucket is the regional S3 bucket the NICE DCV server reads its
// no-cost EC2 license object from; without the grant the server fails to
// serve sessions (server.log reports ORIGIN_OBJECT_FORBIDDEN_ACCESS).
func DCVLicenseBucket(region string) string {
	return "dcv-license." + region
}

// RoleDesiredState returns Cloud Control desired-state for the workstation EC2
// instance role: SSM managed instance core, the shared SSM output policy,
// ssm:GetParameter on the per-create DCV session password parameter only, and
// s3:GetObject on the regional DCV license bucket. The parameter name
// (plan.SessionPasswordParameter) is set by the create layer before the role
// is built so the role reads exactly one instance's secret.
func RoleDesiredState(plan *CreatePlan) (json.RawMessage, error) {
	parameterARN, err := SessionPasswordScope(plan.Prefix).ARN(plan.Region, plan.Account, plan.SessionPasswordParameter)
	if err != nil {
		return nil, err
	}
	return iamrole.RoleDocument(plan.RoleName, iamrole.ServiceEC2, []string{
		"arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore",
	}, []map[string]any{
		iamrole.SSMOutputPolicy(plan.Prefix, plan.Region, plan.Account),
		iamrole.SSMParameterReadPolicy(SessionPasswordPolicyName(plan.Prefix), parameterARN),
		iamrole.S3ObjectReadPolicy(DCVLicensePolicyName(plan.Prefix), DCVLicenseBucket(plan.Region)),
	}, map[string]string{"FabricaModule": "workstation"},
		iamrole.Options(plan.IAM.Path, plan.IAM.PermissionsBoundary)...)
}

// InstanceProfileDesiredState returns Cloud Control desired-state for the
// instance profile that wraps the workstation EC2 role.
func InstanceProfileDesiredState(plan *CreatePlan) (json.RawMessage, error) {
	return ec2state.InstanceProfileDesiredState(plan.InstanceProfileName, plan.RoleName, ec2state.ProfileOptions(plan.IAM.Path)...)
}
