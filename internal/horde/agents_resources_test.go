package horde

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func newTestAgentsPlan() *AgentsCreatePlan {
	return &AgentsCreatePlan{
		Account:              "123456789012",
		Region:               "us-east-1",
		AmiID:                "ami-agent123",
		InstanceType:         "c7i.xlarge",
		MinSize:              0,
		DesiredCapacity:      1,
		MaxSize:              2,
		VPCID:                "vpc-test",
		SubnetID:             "subnet-test",
		CoordinatorPrivateIP: "10.0.1.10",
		CoordinatorPort:      5000,
		CoordinatorGRPCPort:  5002,
		CoordinatorSGID:      "sg-coord123",
		SGName:               "fabrica-horde-agents-sg",
		RoleName:             "fabrica-horde-agents-role",
		InstanceProfileName:  "fabrica-horde-agents-profile",
		LaunchTemplateName:   "fabrica-horde-agents-lt",
		ASGName:              "fabrica-horde-agents-asg",
	}
}

func TestAgentSGDesiredState(t *testing.T) {
	plan := newTestAgentsPlan()
	ds, err := AgentSGDesiredState(plan)
	if err != nil {
		t.Fatalf("AgentSGDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["GroupName"] != plan.SGName {
		t.Errorf("GroupName = %v, want %s", doc["GroupName"], plan.SGName)
	}
	if doc["VpcId"] != plan.VPCID {
		t.Errorf("VpcId = %v, want %s", doc["VpcId"], plan.VPCID)
	}

	// Agents only dial OUT to the coordinator; the agent SG must have no
	// inbound rules at all. Agent-to-coordinator authorization lives on the
	// coordinator SG as a standalone ingress resource.
	if _, has := doc["SecurityGroupIngress"]; has {
		t.Errorf("agent SG must have no inbound rules; got %v", doc["SecurityGroupIngress"])
	}
}

func TestAgentSGDesiredStateNoCoordinatorSG(t *testing.T) {
	plan := newTestAgentsPlan()
	plan.CoordinatorSGID = ""
	ds, err := AgentSGDesiredState(plan)
	if err != nil {
		t.Fatalf("AgentSGDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// No ingress rules when coordinator SG is not set.
	if _, has := doc["SecurityGroupIngress"]; has {
		t.Error("should not have SecurityGroupIngress when coordinator SG is empty")
	}
}

// TestAgentToCoordinatorIngressDesiredState verifies the standalone rule
// authorizes coordinator inbound from the agent SG on the coordinator port.
func TestAgentToCoordinatorIngressDesiredState(t *testing.T) {
	plan := newTestAgentsPlan()
	ds, err := AgentToCoordinatorIngressDesiredState(plan, "sg-agent456")
	if err != nil {
		t.Fatalf("AgentToCoordinatorIngressDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["GroupId"] != plan.CoordinatorSGID {
		t.Errorf("GroupId = %v, want coordinator SG %s", doc["GroupId"], plan.CoordinatorSGID)
	}
	if doc["SourceSecurityGroupId"] != "sg-agent456" {
		t.Errorf("SourceSecurityGroupId = %v, want agent SG sg-agent456", doc["SourceSecurityGroupId"])
	}
	if doc["FromPort"] != float64(plan.CoordinatorPort) || doc["ToPort"] != float64(plan.CoordinatorPort) {
		t.Errorf("ports = %v/%v, want %d", doc["FromPort"], doc["ToPort"], plan.CoordinatorPort)
	}
	if _, has := doc["Tags"]; has {
		t.Error("AWS::EC2::SecurityGroupIngress has no Tags property; none must be emitted")
	}
}

// TestAgentToCoordinatorGRPCIngressDesiredState verifies the standalone gRPC
// rule authorizes coordinator inbound from the agent SG on the gRPC port.
func TestAgentToCoordinatorGRPCIngressDesiredState(t *testing.T) {
	plan := newTestAgentsPlan()
	ds, err := AgentToCoordinatorGRPCIngressDesiredState(plan, "sg-agent456")
	if err != nil {
		t.Fatalf("AgentToCoordinatorGRPCIngressDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["GroupId"] != plan.CoordinatorSGID {
		t.Errorf("GroupId = %v, want coordinator SG %s", doc["GroupId"], plan.CoordinatorSGID)
	}
	if doc["SourceSecurityGroupId"] != "sg-agent456" {
		t.Errorf("SourceSecurityGroupId = %v, want agent SG sg-agent456", doc["SourceSecurityGroupId"])
	}
	if doc["FromPort"] != float64(plan.CoordinatorGRPCPort) || doc["ToPort"] != float64(plan.CoordinatorGRPCPort) {
		t.Errorf("ports = %v/%v, want %d", doc["FromPort"], doc["ToPort"], plan.CoordinatorGRPCPort)
	}
	if doc["Description"] == "Horde agents to coordinator (Fabrica-managed)" {
		t.Error("gRPC rule must carry its own description, not the HTTP one")
	}
}

func TestAgentRoleDesiredState(t *testing.T) {
	plan := newTestAgentsPlan()
	ds, err := AgentRoleDesiredState(plan)
	if err != nil {
		t.Fatalf("AgentRoleDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["RoleName"] != plan.RoleName {
		t.Errorf("RoleName = %v, want %s", doc["RoleName"], plan.RoleName)
	}

	// Check SSM policy is attached.
	policiesRaw, ok := doc["ManagedPolicyArns"].([]any)
	if !ok {
		t.Fatal("ManagedPolicyArns not found")
	}
	found := false
	for _, p := range policiesRaw {
		if s, ok := p.(string); ok && s == "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore" {
			found = true
			break
		}
	}
	if !found {
		t.Error("SSM managed policy not found in ManagedPolicyArns")
	}

	// The SSM output inline policy must be attached.
	policies, ok := doc["Policies"].([]any)
	if !ok {
		t.Fatal("Policies not found in role")
	}
	if len(policies) != 1 {
		t.Fatalf("Policies len = %d, want 1 (SSM output)", len(policies))
	}
	if pm := policies[0].(map[string]any); pm["PolicyName"] != "fabrica-ssm-output" {
		t.Errorf("Policies[0] = %v, want fabrica-ssm-output", pm["PolicyName"])
	}
}

func TestAgentInstanceProfileDesiredState(t *testing.T) {
	plan := newTestAgentsPlan()
	ds, err := AgentInstanceProfileDesiredState(plan)
	if err != nil {
		t.Fatalf("AgentInstanceProfileDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["InstanceProfileName"] != plan.InstanceProfileName {
		t.Errorf("InstanceProfileName = %v, want %s", doc["InstanceProfileName"], plan.InstanceProfileName)
	}
	roles, ok := doc["Roles"].([]any)
	if !ok || len(roles) != 1 {
		t.Fatalf("expected 1 role, got %d", len(roles))
	}
	if roles[0] != plan.RoleName {
		t.Errorf("Role = %v, want %s", roles[0], plan.RoleName)
	}
}

func TestLaunchTemplateDesiredState(t *testing.T) {
	plan := newTestAgentsPlan()
	ds, err := LaunchTemplateDesiredState(plan, "sg-agent123", "dXNlci1kYXRh")
	if err != nil {
		t.Fatalf("LaunchTemplateDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["LaunchTemplateName"] != plan.LaunchTemplateName {
		t.Errorf("LaunchTemplateName = %v, want %s", doc["LaunchTemplateName"], plan.LaunchTemplateName)
	}

	data, ok := doc["LaunchTemplateData"].(map[string]any)
	if !ok {
		t.Fatal("LaunchTemplateData not found")
	}
	if data["ImageId"] != plan.AmiID {
		t.Errorf("ImageId = %v, want %s", data["ImageId"], plan.AmiID)
	}
	if data["InstanceType"] != plan.InstanceType {
		t.Errorf("InstanceType = %v, want %s", data["InstanceType"], plan.InstanceType)
	}
	// Agents run the same hardened metadata as single-instance modules.
	meta, ok := data["MetadataOptions"].(map[string]any)
	if !ok {
		t.Fatal("MetadataOptions missing from launch template data")
	}
	if meta["HttpTokens"] != "required" || meta["HttpPutResponseHopLimit"] != float64(1) {
		t.Errorf("MetadataOptions = %v, want HttpTokens=required HttpPutResponseHopLimit=1", meta)
	}
}

func TestLaunchTemplateVolumeRequestTags(t *testing.T) {
	plan := newTestAgentsPlan()
	plan.VolumeRequestTags = map[string]string{"Project": "fabrica-e2e", "": "skip", "ManagedBy": "other"}
	plan.IAM.Path = "/horde/"
	plan.IAM.PermissionsBoundary = "arn:aws:iam::123456789012:policy/fabrica-boundary"
	ds, err := LaunchTemplateDesiredState(plan, "sg-agent123", "dXNlci1kYXRh")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatal(err)
	}
	data := doc["LaunchTemplateData"].(map[string]any)
	specs := data["TagSpecifications"].([]any)
	if len(specs) != 2 {
		t.Fatalf("TagSpecifications = %d, want instance and volume", len(specs))
	}
	foundVolume := false
	for _, spec := range specs {
		m := spec.(map[string]any)
		if m["ResourceType"] != "volume" {
			continue
		}
		foundVolume = true
		keys := map[string]bool{}
		for _, tag := range m["Tags"].([]any) {
			keys[tag.(map[string]any)["Key"].(string)] = true
		}
		for _, want := range []string{"ManagedBy", "Name", "FabricaModule", "FabricaRole", "Project"} {
			if !keys[want] {
				t.Errorf("volume missing %s in %v", want, m["Tags"])
			}
		}
		for _, tag := range m["Tags"].([]any) {
			pair := tag.(map[string]any)
			if pair["Key"] == "ManagedBy" && pair["Value"] != "fabrica" {
				t.Errorf("ManagedBy = %v, want the identity tag", pair["Value"])
			}
			if pair["Key"] == "" {
				t.Errorf("empty tag key was copied: %v", pair)
			}
		}
	}
	if !foundVolume {
		t.Fatal("volume TagSpecification missing")
	}
	role, err := AgentRoleDesiredState(plan)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(role), `"/horde/"`) || !strings.Contains(string(role), "fabrica-boundary") {
		t.Fatalf("agent role missing guardrails: %s", role)
	}
}

func TestASGDesiredState(t *testing.T) {
	plan := newTestAgentsPlan()
	ds, err := ASGDesiredState(plan, "lt-12345")
	if err != nil {
		t.Fatalf("ASGDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["AutoScalingGroupName"] != plan.ASGName {
		t.Errorf("AutoScalingGroupName = %v, want %s", doc["AutoScalingGroupName"], plan.ASGName)
	}
	if doc["MinSize"] != "0" {
		t.Errorf("MinSize = %v, want 0", doc["MinSize"])
	}
	if doc["MaxSize"] != "2" {
		t.Errorf("MaxSize = %v, want 2", doc["MaxSize"])
	}
	if doc["DesiredCapacity"] != "1" {
		t.Errorf("DesiredCapacity = %v, want 1", doc["DesiredCapacity"])
	}

	lt, ok := doc["LaunchTemplate"].(map[string]any)
	if !ok {
		t.Fatal("LaunchTemplate not found")
	}
	if lt["LaunchTemplateId"] != "lt-12345" {
		t.Errorf("LaunchTemplateId = %v, want lt-12345", lt["LaunchTemplateId"])
	}
}

func newTestScalingPlan() *AgentsCreatePlan {
	p := newTestAgentsPlan()
	p.ScalingEnabled = true
	p.ScaleOutThreshold = 10.0
	p.ScaleInThreshold = 2.0
	p.ScaleInCooldown = 120
	p.MetricName = "ASGQueueDepth"
	p.MetricNamespace = "Fabrica/HordeAgents"
	p.ScaleOutAlarmName = "fabrica-horde-agents-scale-out"
	p.ScaleInAlarmName = "fabrica-horde-agents-scale-in"
	p.ScaleOutPolicyName = "fabrica-horde-agents-scale-out-policy"
	p.ScaleInPolicyName = "fabrica-horde-agents-scale-in-policy"
	return p
}

func TestScaleOutPolicyDesiredState(t *testing.T) {
	plan := newTestScalingPlan()
	ds, err := ScaleOutPolicyDesiredState(plan)
	if err != nil {
		t.Fatalf("ScaleOutPolicyDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["AutoScalingGroupName"] != plan.ASGName {
		t.Errorf("AutoScalingGroupName = %v, want %s", doc["AutoScalingGroupName"], plan.ASGName)
	}
	if doc["PolicyName"] != plan.ScaleOutPolicyName {
		t.Errorf("PolicyName = %v, want %s", doc["PolicyName"], plan.ScaleOutPolicyName)
	}
	if doc["PolicyType"] != "SimpleScaling" {
		t.Errorf("PolicyType = %v, want SimpleScaling", doc["PolicyType"])
	}
	if doc["ScalingAdjustment"] != float64(1) {
		t.Errorf("ScalingAdjustment = %v, want 1", doc["ScalingAdjustment"])
	}
	if doc["AdjustmentType"] != "ChangeInCapacity" {
		t.Errorf("AdjustmentType = %v, want ChangeInCapacity", doc["AdjustmentType"])
	}
	if doc["Cooldown"] != fmt.Sprintf("%d", plan.ScaleInCooldown) {
		t.Errorf("Cooldown = %v, want %d (string)", doc["Cooldown"], plan.ScaleInCooldown)
	}
}

func TestScaleInPolicyDesiredState(t *testing.T) {
	plan := newTestScalingPlan()
	ds, err := ScaleInPolicyDesiredState(plan)
	if err != nil {
		t.Fatalf("ScaleInPolicyDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["AutoScalingGroupName"] != plan.ASGName {
		t.Errorf("AutoScalingGroupName = %v, want %s", doc["AutoScalingGroupName"], plan.ASGName)
	}
	if doc["PolicyName"] != plan.ScaleInPolicyName {
		t.Errorf("PolicyName = %v, want %s", doc["PolicyName"], plan.ScaleInPolicyName)
	}
	if doc["PolicyType"] != "SimpleScaling" {
		t.Errorf("PolicyType = %v, want SimpleScaling", doc["PolicyType"])
	}
	if doc["ScalingAdjustment"] != float64(-1) {
		t.Errorf("ScalingAdjustment = %v, want -1", doc["ScalingAdjustment"])
	}
	if doc["AdjustmentType"] != "ChangeInCapacity" {
		t.Errorf("AdjustmentType = %v, want ChangeInCapacity", doc["AdjustmentType"])
	}
}

func TestScaleOutAlarmDesiredState(t *testing.T) {
	plan := newTestScalingPlan()
	testPolicyARN := "arn:aws:autoscaling:us-east-1:123456789012:scalingPolicy:a1b2c3d4-e5f6-7890-abcd-ef1234567890:autoScalingGroupName/fabrica-horde-agents-asg:policyName/fabrica-horde-agents-scale-out-policy"
	ds, err := ScaleOutAlarmDesiredState(plan, testPolicyARN)
	if err != nil {
		t.Fatalf("ScaleOutAlarmDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["AlarmName"] != plan.ScaleOutAlarmName {
		t.Errorf("AlarmName = %v, want %s", doc["AlarmName"], plan.ScaleOutAlarmName)
	}
	if doc["MetricName"] != plan.MetricName {
		t.Errorf("MetricName = %v, want %s", doc["MetricName"], plan.MetricName)
	}
	if doc["Namespace"] != plan.MetricNamespace {
		t.Errorf("Namespace = %v, want %s", doc["Namespace"], plan.MetricNamespace)
	}
	if doc["Threshold"] != plan.ScaleOutThreshold {
		t.Errorf("Threshold = %v, want %g", doc["Threshold"], plan.ScaleOutThreshold)
	}
	if doc["ComparisonOperator"] != "GreaterThanThreshold" {
		t.Errorf("ComparisonOperator = %v, want GreaterThanThreshold", doc["ComparisonOperator"])
	}
	if doc["TreatMissingData"] != "notBreaching" {
		t.Errorf("TreatMissingData = %v, want notBreaching", doc["TreatMissingData"])
	}

	// AlarmActions must contain the exact policy ARN passed to the builder.
	actions, ok := doc["AlarmActions"].([]any)
	if !ok || len(actions) != 1 {
		t.Fatalf("expected 1 AlarmAction, got %d", len(actions))
	}
	actionARN, ok := actions[0].(string)
	if !ok {
		t.Fatal("AlarmAction is not a string")
	}
	if actionARN != testPolicyARN {
		t.Errorf("AlarmAction ARN = %q, want %q", actionARN, testPolicyARN)
	}
}

func TestScaleInAlarmDesiredState(t *testing.T) {
	plan := newTestScalingPlan()
	testPolicyARN := "arn:aws:autoscaling:us-east-1:123456789012:scalingPolicy:deadbeef-1234-5678-9abc-def012345678:autoScalingGroupName/fabrica-horde-agents-asg:policyName/fabrica-horde-agents-scale-in-policy"
	ds, err := ScaleInAlarmDesiredState(plan, testPolicyARN)
	if err != nil {
		t.Fatalf("ScaleInAlarmDesiredState: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if doc["AlarmName"] != plan.ScaleInAlarmName {
		t.Errorf("AlarmName = %v, want %s", doc["AlarmName"], plan.ScaleInAlarmName)
	}
	if doc["MetricName"] != plan.MetricName {
		t.Errorf("MetricName = %v, want %s", doc["MetricName"], plan.MetricName)
	}
	if doc["Threshold"] != plan.ScaleInThreshold {
		t.Errorf("Threshold = %v, want %g", doc["Threshold"], plan.ScaleInThreshold)
	}
	if doc["ComparisonOperator"] != "LessThanThreshold" {
		t.Errorf("ComparisonOperator = %v, want LessThanThreshold", doc["ComparisonOperator"])
	}

	// AlarmActions must contain the exact policy ARN passed to the builder.
	actions, ok := doc["AlarmActions"].([]any)
	if !ok || len(actions) != 1 {
		t.Fatalf("expected 1 AlarmAction, got %d", len(actions))
	}
	actionARN, ok := actions[0].(string)
	if !ok {
		t.Fatal("AlarmAction is not a string")
	}
	if actionARN != testPolicyARN {
		t.Errorf("AlarmAction ARN = %q, want %q", actionARN, testPolicyARN)
	}
}

// decodeDoc unmarshals a desired-state document into a generic map.
func decodeDoc(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal desired state: %v", err)
	}
	return doc
}

// tagValues decodes a Cloud Control Tags array into key→value and fails on
// a duplicate key, which Cloud Control rejects.
func tagValues(t *testing.T, raw any) map[string]string {
	t.Helper()
	pairs, ok := raw.([]any)
	if !ok {
		t.Fatalf("Tags = %T, want array", raw)
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		m := p.(map[string]any)
		key := m["Key"].(string)
		if _, dup := out[key]; dup {
			t.Errorf("duplicate tag key %q in %v", key, pairs)
		}
		out[key] = m["Value"].(string)
	}
	return out
}

// tagSpecsByType decodes TagSpecifications into resource type → tag values.
func tagSpecsByType(t *testing.T, raw any) map[string]map[string]string {
	t.Helper()
	specs, ok := raw.([]any)
	if !ok {
		t.Fatalf("TagSpecifications = %T, want array", raw)
	}
	out := make(map[string]map[string]string, len(specs))
	for _, s := range specs {
		m := s.(map[string]any)
		out[m["ResourceType"].(string)] = tagValues(t, m["Tags"])
	}
	return out
}

func launchTemplateDoc(t *testing.T, plan *AgentsCreatePlan) map[string]any {
	t.Helper()
	raw, err := LaunchTemplateDesiredState(plan, "sg-agent123", "dXNlci1kYXRh")
	if err != nil {
		t.Fatalf("LaunchTemplateDesiredState: %v", err)
	}
	return decodeDoc(t, raw)
}

func asgDoc(t *testing.T, plan *AgentsCreatePlan) map[string]any {
	t.Helper()
	raw, err := ASGDesiredState(plan, "lt-12345")
	if err != nil {
		t.Fatalf("ASGDesiredState: %v", err)
	}
	return decodeDoc(t, raw)
}

// assertIdentityTags fails unless tags carry the protected identity values.
func assertIdentityTags(t *testing.T, where string, tags map[string]string, name string) {
	t.Helper()
	want := map[string]string{
		"ManagedBy":     "fabrica",
		"FabricaModule": "horde",
		"FabricaRole":   "agent",
		"Name":          name,
	}
	for k, v := range want {
		if tags[k] != v {
			t.Errorf("%s: %s = %q, want %q (tags %v)", where, k, tags[k], v, tags)
		}
	}
}

func TestOperatorTagsReachLaunchTemplateInstancesVolumesAndASG(t *testing.T) {
	plan := newTestAgentsPlan()
	plan.OperatorTags = map[string]string{"project": "studio"}

	lt := launchTemplateDoc(t, plan)
	if got := tagSpecsByType(t, lt["TagSpecifications"])["launch-template"]["project"]; got != "studio" {
		t.Errorf("launch template project tag = %q, want studio", got)
	}
	data := lt["LaunchTemplateData"].(map[string]any)
	specs := tagSpecsByType(t, data["TagSpecifications"])
	for _, rt := range []string{"instance", "volume"} {
		if got := specs[rt]["project"]; got != "studio" {
			t.Errorf("%s project tag = %q, want studio (specs %v)", rt, got, specs)
		}
	}

	asg := asgDoc(t, plan)
	tags := asg["Tags"].([]any)
	if got := tagValues(t, tags)["project"]; got != "studio" {
		t.Errorf("ASG project tag = %q, want studio", got)
	}
	for _, tag := range tags {
		if tag.(map[string]any)["PropagateAtLaunch"] != true {
			t.Errorf("ASG tag %v must propagate at launch", tag)
		}
	}
}

func TestVolumeRequestTagsOverrideOperatorTagsOnInstanceAndVolume(t *testing.T) {
	plan := newTestAgentsPlan()
	plan.OperatorTags = map[string]string{"Project": "ops", "CostCenter": "finance"}
	plan.VolumeRequestTags = map[string]string{"Project": "volume"}

	lt := launchTemplateDoc(t, plan)
	specs := tagSpecsByType(t, lt["LaunchTemplateData"].(map[string]any)["TagSpecifications"])
	for _, rt := range []string{"instance", "volume"} {
		if got := specs[rt]["Project"]; got != "volume" {
			t.Errorf("%s Project = %q, want volumeRequestTags value volume", rt, got)
		}
		if got := specs[rt]["CostCenter"]; got != "finance" {
			t.Errorf("%s CostCenter = %q, want operator value finance", rt, got)
		}
	}
	if got := tagSpecsByType(t, lt["TagSpecifications"])["launch-template"]["Project"]; got != "ops" {
		t.Errorf("launch template Project = %q, want operator value ops", got)
	}
	if got := tagValues(t, asgDoc(t, plan)["Tags"])["Project"]; got != "ops" {
		t.Errorf("ASG Project = %q, want operator value ops", got)
	}
}

func TestOperatorTagsCannotOverrideIdentityTags(t *testing.T) {
	plan := newTestAgentsPlan()
	hijack := map[string]string{
		"ManagedBy":     "other",
		"FabricaModule": "lore",
		"FabricaRole":   "ops",
		"Name":          "hijack",
		"":              "skip",
	}
	plan.OperatorTags = hijack
	plan.VolumeRequestTags = hijack

	lt := launchTemplateDoc(t, plan)
	specs := tagSpecsByType(t, lt["TagSpecifications"])
	assertIdentityTags(t, "launch template", specs["launch-template"], plan.LaunchTemplateName)

	data := lt["LaunchTemplateData"].(map[string]any)
	instanceSpecs := tagSpecsByType(t, data["TagSpecifications"])
	for _, rt := range []string{"instance", "volume"} {
		assertIdentityTags(t, rt, instanceSpecs[rt], "fabrica-horde-agent")
	}
	assertIdentityTags(t, "ASG", tagValues(t, asgDoc(t, plan)["Tags"]), "fabrica-horde-agent")

	for _, tags := range []map[string]string{specs["launch-template"], instanceSpecs["instance"]} {
		if _, ok := tags[""]; ok {
			t.Errorf("empty operator tag key was applied: %v", tags)
		}
	}
}

func TestAgentInstanceTagSpecificationsWithoutOperatorTags(t *testing.T) {
	lt := launchTemplateDoc(t, newTestAgentsPlan())
	specs := tagSpecsByType(t, lt["LaunchTemplateData"].(map[string]any)["TagSpecifications"])
	for _, rt := range []string{"instance", "volume"} {
		assertIdentityTags(t, rt, specs[rt], "fabrica-horde-agent")
	}
}

func TestLaunchTemplateRootVolumeOverride(t *testing.T) {
	plan := newTestAgentsPlan()
	plan.VolumeSize = 1000
	plan.RootDeviceName = "/dev/sda1"
	ds, err := LaunchTemplateDesiredState(plan, "sg-agent123", "dXNlci1kYXRh")
	if err != nil {
		t.Fatalf("LaunchTemplateDesiredState: %v", err)
	}
	var doc struct {
		LaunchTemplateData struct {
			BlockDeviceMappings []struct {
				DeviceName string
				Ebs        struct{ VolumeSize int }
			}
		}
	}
	if err := json.Unmarshal(ds, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	maps := doc.LaunchTemplateData.BlockDeviceMappings
	if len(maps) != 1 || maps[0].DeviceName != "/dev/sda1" || maps[0].Ebs.VolumeSize != 1000 {
		t.Errorf("BlockDeviceMappings = %+v, want one 1000 GiB mapping on /dev/sda1", maps)
	}
}

func TestLaunchTemplateKeepsAMIRootWhenVolumeSizeUnset(t *testing.T) {
	ds, err := LaunchTemplateDesiredState(newTestAgentsPlan(), "sg-agent123", "dXNlci1kYXRh")
	if err != nil {
		t.Fatalf("LaunchTemplateDesiredState: %v", err)
	}
	if strings.Contains(string(ds), "BlockDeviceMappings") {
		t.Errorf("an unset volumeSize must leave the AMI's root alone, got:\n%s", ds)
	}
}

func TestLaunchTemplateRefusesVolumeSizeWithoutRootDevice(t *testing.T) {
	plan := newTestAgentsPlan()
	plan.VolumeSize = 1000
	_, err := LaunchTemplateDesiredState(plan, "sg-agent123", "dXNlci1kYXRh")
	if err == nil || !strings.Contains(err.Error(), "root device") {
		t.Fatalf("err = %v, want a refusal naming the unknown root device", err)
	}
}
