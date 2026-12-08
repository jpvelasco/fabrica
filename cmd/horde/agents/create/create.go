package create

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"

	"github.com/jpvelasco/fabrica/cmd/globals"
	"github.com/jpvelasco/fabrica/cmd/internal/provision"
	"github.com/jpvelasco/fabrica/internal/cloud"
	"github.com/jpvelasco/fabrica/internal/config"
	fabricacost "github.com/jpvelasco/fabrica/internal/cost"
	"github.com/jpvelasco/fabrica/internal/ec2state"
	"github.com/jpvelasco/fabrica/internal/horde"
	"github.com/jpvelasco/fabrica/internal/oplog"
	"github.com/jpvelasco/fabrica/internal/prompt"
	fabricastate "github.com/jpvelasco/fabrica/internal/state"
	"github.com/jpvelasco/fabrica/internal/stateutil"
	"github.com/spf13/cobra"
)

const (
	moduleName = "horde"
)

type command struct {
	runtime      globals.Runtime
	dryRun       bool
	assumeYes    bool
	amiID        string
	instanceType string
	minSize      int
	volumeSize   int
	// minSizeSet distinguishes an explicit --min-size 0 from an omitted flag,
	// so zero can override a nonzero config value.
	minSizeSet bool
	desiredCap int
	maxSize    int
	// Scaling flags
	scalingEnabled    bool
	scaleOutThreshold float64
	scaleInThreshold  float64
	scaleInCooldown   int
	out               io.Writer
	costs             *fabricacost.Registry
	confirm           func(string, string) bool

	// seams for testing
	readState      func() (*fabricastate.State, error)
	writeState     func(*fabricastate.State) error
	createResource func(ctx context.Context, r *cloud.Resource) error
	deleteResource func(ctx context.Context, r *cloud.Resource) error
	getResource    func(ctx context.Context, r *cloud.Resource) error
	inspectImage   func(ctx context.Context, imageID string) (cloud.ImageInfo, error)
}

// New returns the "horde agents create" subcommand.
func New(runtimeSource globals.RuntimeSource, optionsSource globals.OptionsSource, out io.Writer) *cobra.Command {
	var amiID string
	var instanceType string
	var minSize int
	var volumeSize int
	var desiredCap int
	var maxSize int
	var scalingEnabled bool
	var scaleOutThreshold float64
	var scaleInThreshold float64
	var scaleInCooldown int

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Provision a Horde build agent pool",
		Long: `Provision a pool of Horde build agents on AWS.

Creates an Auto Scaling Group with a Launch Template that launches agent
instances. Each agent is configured through the native environment contract:
cloud-init writes /etc/horde/fabrica-agent.env (Horde__Server and the
Horde__ServerProfiles__fabrica__ Name/Url settings) and a systemd drop-in for
horde-agent.service. HTTP agents target the coordinator's private IP address.
TLS agents target the recorded DNS endpoint and the agent-side trust bundle.
The agent AMI must carry the native-agent contract marker
(/etc/horde/fabrica-native-agent-contract) and run horde-agent.service as a
non-root user. Agents wait for enrollment approval; approve them with
'fabrica horde agents approve'.

**AMI requirement:** horde.agents.amiId must be a dedicated agent AMI — not
the coordinator AMI (horde.amiId). The agent AMI should contain only the
Horde agent binary, SSM agent, and Ubuntu 22.04. It must NOT include MongoDB,
Redis, or the full Horde server stack. Fabrica fails with a clear error if
horde.agents.amiId is not set; it does not silently fall back to the
coordinator AMI. See docs/horde-agent-ami.md for the build guide.

The pool launches in the coordinator's VPC/subnet. Set horde.agents.vpcId and
horde.agents.subnetId together to place the pool explicitly.

Creates five resources in order:
  1. Security Group — no inbound from internet; coordinator SG allowed
  2. IAM Role — AmazonSSMManagedInstanceCore for SSM access
  3. IAM Instance Profile — attaches the role to agent instances
  4. Launch Template — agent AMI, instance type, user data, profile, SG
  5. Auto Scaling Group — min/desired/max capacity, subnets, LT

With --scaling-enabled, provisions two CloudWatch alarms and two
SimpleScaling policies (one for scale-out, one for scale-in) for
queue-based autoscaling (default metric: ASGQueueDepth in
Fabrica/HordeAgents). ` + horde.ScalingPublisherNote + `
Min/Max capacity act as hard bounds on scaling. See docs/horde-scaling.md.

Prerequisites:
  - 'fabrica horde create' must have been run first (coordinator required)
  - horde.agents.amiId must be set in fabrica.yaml or passed via --ami-id

With --dry-run, shows the provisioning plan and a monthly cost estimate
without making any AWS calls.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			rt, err := runtimeSource()
			if err != nil {
				return err
			}
			opts := optionsSource()

			c := command{
				runtime:           rt,
				dryRun:            opts.DryRun,
				assumeYes:         opts.AssumeYes,
				amiID:             amiID,
				instanceType:      instanceType,
				minSize:           minSize,
				volumeSize:        volumeSize,
				minSizeSet:        cmd.Flags().Changed("min-size"),
				desiredCap:        desiredCap,
				maxSize:           maxSize,
				scalingEnabled:    scalingEnabled,
				scaleOutThreshold: scaleOutThreshold,
				scaleInThreshold:  scaleInThreshold,
				scaleInCooldown:   scaleInCooldown,
				out:               out,
				costs:             fabricacost.Global,
				confirm:           prompt.ConfirmExact,
			}
			c.readState = func() (*fabricastate.State, error) { return provision.ReadState(cmd.Context(), rt) }
			if rt.Provider != nil {
				c.createResource = rt.Provider.Resources().Create
				c.deleteResource = rt.Provider.Resources().Delete
				c.getResource = rt.Provider.Resources().Get
				if insp, ok := rt.Provider.(cloud.ImageInspector); ok {
					c.inspectImage = insp.DescribeImage
				}
			}
			return c.run(cmd.Context())
		},
	}

	cmd.Flags().StringVar(&amiID, "ami-id", "", "Agent AMI ID (required, overrides horde.agents.amiId)")
	cmd.Flags().StringVar(&instanceType, "instance-type", "", "EC2 instance type (default: c7i.xlarge)")
	cmd.Flags().IntVar(&minSize, "min-size", 0, "Minimum ASG size (default: 0)")
	cmd.Flags().IntVar(&volumeSize, "volume-size", 0, "Root volume size in GiB (default: the AMI's own size; overrides horde.agents.volumeSize)")
	cmd.Flags().IntVar(&desiredCap, "desired-capacity", 0, "Desired ASG capacity (default: 1)")
	cmd.Flags().IntVar(&maxSize, "max-size", 0, "Maximum ASG size (default: 2)")
	cmd.Flags().BoolVar(&scalingEnabled, "scaling-enabled", false, "Enable queue-based autoscaling (CloudWatch alarms + scaling policy)")
	cmd.Flags().Float64Var(&scaleOutThreshold, "scale-out-threshold", 0, "Queue depth threshold to scale out (default: 5.0)")
	cmd.Flags().Float64Var(&scaleInThreshold, "scale-in-threshold", 0, "Queue depth threshold to scale in (default: 1.0)")
	cmd.Flags().IntVar(&scaleInCooldown, "scale-in-cooldown", 0, "Scale-in cooldown in seconds (default: 300, minimum: 60)")
	return cmd
}

func (c command) run(ctx context.Context) error {
	account, region, err := provision.ResolveIdentity(ctx, c.runtime.Provider)
	if err != nil {
		return err
	}

	ctx, releaseLock, err := provision.AcquireStateLockUnlessDryRun(ctx, c.runtime, "horde agents create", c.dryRun)
	if err != nil {
		return err
	}
	defer releaseLock()
	c.writeState = provision.BindStateWriter(ctx, c.runtime, c.writeState)

	agentsCfg := c.runtime.Config.Horde.Agents
	if c.amiID != "" {
		agentsCfg.AmiID = c.amiID
	}
	if c.instanceType != "" {
		agentsCfg.InstanceType = c.instanceType
	}
	if c.volumeSize > 0 {
		agentsCfg.VolumeSize = c.volumeSize
	}
	if c.desiredCap > 0 {
		agentsCfg.DesiredCapacity = c.desiredCap
	}
	if c.maxSize > 0 {
		agentsCfg.MaxSize = c.maxSize
	}
	// Zero is a valid explicit minimum; only an omitted flag inherits config.
	if c.minSize > 0 || c.minSizeSet {
		agentsCfg.MinSize = c.minSize
	}

	// Apply scaling flags — CLI flags override config.
	if c.scalingEnabled {
		agentsCfg.Scaling.Enabled = true
	}
	if c.scaleOutThreshold > 0 {
		agentsCfg.Scaling.ScaleOutThreshold = c.scaleOutThreshold
	}
	if c.scaleInThreshold > 0 {
		agentsCfg.Scaling.ScaleInThreshold = c.scaleInThreshold
	}
	if c.scaleInCooldown > 0 {
		agentsCfg.Scaling.ScaleInCooldown = c.scaleInCooldown
	}

	// Resolve coordinator details from state + Cloud Control.
	coordIP, coordPort, coordSGID, placement, err := c.resolveCoordinator(ctx)
	if err != nil {
		return err
	}
	// A half-known placement is useless (the SG needs the VPC, the ASG needs
	// the subnet), so fall back to the account default VPC and say so.
	if (agentsCfg.VPCID == "" || agentsCfg.SubnetID == "") && (placement.VPCID == "" || placement.SubnetID == "") {
		oplog.WithModule("horde-agents").Warn("could not determine the coordinator's VPC placement; agents launch in the account default VPC",
			"hint", "set horde.agents.vpcId and horde.agents.subnetId in fabrica.yaml to place the pool explicitly")
	}

	prefix, err := c.runtime.Config.ResolveNamePrefix()
	if err != nil {
		return err
	}

	plan, err := horde.NewAgentsCreatePlan(ctx, prefix, agentsCfg, horde.CoordinatorRef{
		PrivateIP: coordIP,
		Port:      coordPort,
		GRPCPort:  c.runtime.Config.Horde.GRPCPort,
		SGID:      coordSGID,
		VPCID:     placement.VPCID,
		SubnetID:  placement.SubnetID,
	}, account, region, provision.VPCResolver(c.runtime.Provider))
	if err != nil {
		return fmt.Errorf("building agents create plan: %w", err)
	}
	resolvedIAM, err := config.ResolveIAM(c.runtime.Config.Cloud.AWS.IAM, c.runtime.Config.Horde.IAM)
	if err != nil {
		return err
	}
	plan.IAM = resolvedIAM
	plan.OperatorTags = maps.Clone(c.runtime.Config.Cloud.AWS.Tags)
	plan.VolumeRequestTags = maps.Clone(c.runtime.Config.Cloud.AWS.VolumeRequestTags)
	plan.Connection, err = horde.ConnectionFromConfig(c.runtime.Config.Horde)
	if err != nil {
		return err
	}
	plan.CAPath = agentsCfg.CAPath
	if err := c.resolveRootDevice(ctx, plan); err != nil {
		return err
	}
	plan.CoordinatorPort, plan.CoordinatorGRPCPort = plan.Connection.Port, plan.Connection.GRPCPort

	// Check if agents are already provisioned.
	if !c.dryRun {
		st, err := c.readState()
		if err != nil {
			return fmt.Errorf("reading state: %w", err)
		}
		if agentsProvisioned(st) {
			fmt.Fprintln(c.out, "Horde agents are already provisioned. Run 'fabrica horde agents status' to check health.")
			fmt.Fprintln(c.out, "Use 'fabrica horde agents destroy' to remove them first.")
			return nil
		}
	}

	// Verified before any create, dry runs included.
	if err := provision.VerifyProfile(ctx, c.runtime.Provider, plan.Profile, "horde.agents.instanceProfile"); err != nil {
		return err
	}
	warnings, err := provision.NetworkPreflight(ctx, provision.NetworkInspector(c.runtime.Provider), provision.NetworkTarget{Module: "horde.agents", Placement: "horde.agents.vpcId and horde.agents.subnetId", VPCID: plan.VPCID, SubnetID: plan.SubnetID, DefaultVPC: plan.DefaultVPC})
	if err != nil {
		return err
	}
	if c.dryRun {
		c.printDryRun(plan, warnings)
		return nil
	}

	st, err := c.readState()
	if err != nil {
		return fmt.Errorf("reading state: %w", err)
	}

	provision.WriteWarnings(c.out, warnings)
	c.printApplyPlan(plan)
	if !provision.ConfirmCreate(c.out, moduleName, account, c.assumeYes, c.confirm) {
		return nil
	}

	return c.applyCreate(ctx, st, plan)
}

// resolveRootDevice reads the AMI's root device when a root volume size is
// requested, so the override lands on the real root. A provider that cannot
// inspect AMIs leaves the device empty, which only a dry run tolerates.
func (c command) resolveRootDevice(ctx context.Context, plan *horde.AgentsCreatePlan) error {
	if plan.VolumeSize <= 0 {
		return nil
	}
	if c.inspectImage != nil {
		info, err := c.inspectImage(ctx, plan.AmiID)
		if err != nil {
			return fmt.Errorf("inspecting horde.agents.amiId %s: %w", plan.AmiID, err)
		}
		plan.RootDeviceName, err = ec2state.RootDeviceFor("horde.agents.amiId", plan.AmiID, info.RootDeviceName, info.RootDeviceType)
		if err != nil {
			return err
		}
	}
	if plan.RootDeviceName == "" && !c.dryRun {
		return fmt.Errorf("cannot read the root device of horde.agents.amiId %s (the provider cannot inspect AMIs), so horde.agents.volumeSize cannot be applied; refusing to launch. Unset horde.agents.volumeSize to keep the AMI's size", plan.AmiID)
	}
	return nil
}

// rootVolumeFields is the plan row for a root volume override, empty when the
// AMI's own size is kept.
func rootVolumeFields(plan *horde.AgentsCreatePlan) []provision.PlanField {
	if plan.VolumeSize <= 0 {
		return nil
	}
	return []provision.PlanField{{Key: "Root volume", Value: fmt.Sprintf("%d GiB", plan.VolumeSize)}}
}

// resolveCoordinator returns the live coordinator details the agent pool
// reaches: private IP, the coordinator HTTP port, the coordinator security
// group, and the coordinator's VPC/subnet placement. Placement is resolved
// live (state records identifiers, not placement): the subnet from the
// instance and the VPC from the coordinator SG, whose Cloud Control actual
// state is the only place the VPC ID is exposed.
func (c command) resolveCoordinator(ctx context.Context) (ip string, port int, sgID string, placement horde.CoordinatorPlacement, err error) {
	st, err := c.readState()
	if err != nil {
		return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("reading state for coordinator: %w", err)
	}

	m := st.GetModule(moduleName)
	if m == nil {
		return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("Horde coordinator is not provisioned. Run 'fabrica horde create' first before creating agents")
	}
	var hordeCfg config.HordeConfig
	if c.runtime.Config != nil {
		hordeCfg = c.runtime.Config.Horde
	}
	connection, connErr := horde.ResolveConnection(hordeCfg, m)
	if connErr != nil {
		return "", 0, "", placement, connErr
	}
	hasAgents, hasTemplate := false, false
	for _, resource := range m.Resources {
		hasAgents = hasAgents || resource.Properties["role"] == "agent" || resource.TypeName == cloud.TypeAWSAutoScalingAutoScalingGroup
		if resource.TypeName == cloud.TypeAWSEC2LaunchTemplate {
			hasTemplate = true
			if err := horde.ValidateDependent(connection, resource, "hordeAgentContract"); err != nil {
				return "", 0, "", placement, err
			}
			if connection.TLS && resource.Properties["hordeAgentCAPath"] != hordeCfg.Agents.CAPath {
				return "", 0, "", placement, fmt.Errorf("agent trust path differs from its recorded TLS contract; restore configuration or replace the pool")
			}
		}
	}
	if connection.TLS && hasAgents && !hasTemplate {
		return "", 0, "", placement, fmt.Errorf("existing agent pool lacks its TLS launch-template contract; drain and replace it after coordinator adoption")
	}

	// Get coordinator instance ID from state.
	instRes, ok := horde.CoordinatorResource(m, cloud.TypeAWSEC2Instance)
	if !ok || instRes.Identifier == "" {
		return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("coordinator instance not found in state. Run 'fabrica horde create' first")
	}

	// Get coordinator SG from state.
	sgRes, ok := horde.CoordinatorResource(m, cloud.TypeAWSEC2SecurityGroup)
	if ok && sgRes.Identifier != "" {
		sgID = sgRes.Identifier
	}

	// Resolve private IP + subnet from Cloud Control.
	if c.getResource == nil {
		return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("no provider available to resolve coordinator IP")
	}

	cloudRes := &cloud.Resource{
		TypeName:   cloud.TypeAWSEC2Instance,
		Identifier: instRes.Identifier,
	}
	if err := c.getResource(ctx, cloudRes); err != nil {
		return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("querying coordinator instance %s: %w", instRes.Identifier, err)
	}

	var actual struct {
		PrivateIPAddress string `json:"PrivateIpAddress"`
		SubnetID         string `json:"SubnetId"`
	}
	if len(cloudRes.ActualState) == 0 {
		return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("coordinator instance %s has no state data; try again shortly", instRes.Identifier)
	}
	if err := json.Unmarshal(cloudRes.ActualState, &actual); err != nil || actual.PrivateIPAddress == "" {
		return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("could not determine coordinator private IP for instance %s", instRes.Identifier)
	}
	ip = actual.PrivateIPAddress
	placement.SubnetID = actual.SubnetID

	// Resolve port from config.
	port = connection.Port

	// Resolve the coordinator's VPC from its security group (the VPC is not
	// an instance attribute). A missing or unparseable SG state leaves the
	// placement half-known; the plan falls back to the default VPC and the
	// caller warns.
	if sgID != "" {
		sgCloudRes := &cloud.Resource{
			TypeName:   cloud.TypeAWSEC2SecurityGroup,
			Identifier: sgID,
		}
		if err := c.getResource(ctx, sgCloudRes); err != nil {
			return "", 0, "", horde.CoordinatorPlacement{}, fmt.Errorf("querying coordinator security group %s: %w", sgID, err)
		}
		var sgActual struct {
			VpcID string `json:"VpcId"`
		}
		if err := json.Unmarshal(sgCloudRes.ActualState, &sgActual); err == nil {
			placement.VPCID = sgActual.VpcID
		}
	}

	return ip, port, sgID, placement, nil
}

func (c command) applyCreate(ctx context.Context, st *fabricastate.State, plan *horde.AgentsCreatePlan) error {
	// Seed with existing module resources (coordinator) so UpsertModule
	// preserves them alongside the new agent resources.
	m := st.GetModule(moduleName)
	resources := m.Resources
	// Preserve the coordinator AMI as the module version — agents are
	// tracked via Properties["role"] = "agent", not a separate version.
	ver := m.Version

	// 1. Security Group
	fmt.Fprintln(c.out)
	fmt.Fprintf(c.out, "Creating agent security group %s...\n", plan.SGName)
	resources, err := provision.ExecuteStep(ctx, provision.CreateStep{
		Label:    "Agent security group",
		TypeName: cloud.TypeAWSEC2SecurityGroup,
		BuildDesiredState: func() ([]byte, error) {
			return horde.AgentSGDesiredState(plan)
		},
		Properties: map[string]string{"role": "agent"},
	}, moduleName, ver, "provisioning", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return fmt.Errorf("creating agent security group: %w", err)
	}
	sgID := resources[len(resources)-1].Identifier

	// 1b. Agent-to-coordinator ingress on the COORDINATOR security group.
	// Agents dial the coordinator (HTTP enrollment + gRPC), so the rule must
	// authorize coordinator inbound from the agent SG — not the reverse. One
	// Cloud Control resource per port.
	if plan.CoordinatorSGID != "" {
		fmt.Fprintln(c.out)
		fmt.Fprintf(c.out, "Authorizing agents on coordinator security group %s...\n", plan.CoordinatorSGID)
		resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
			Label:    "Agent-to-coordinator ingress",
			TypeName: cloud.TypeAWSEC2SecurityGroupIngress,
			BuildDesiredState: func() ([]byte, error) {
				return horde.AgentToCoordinatorIngressDesiredState(plan, sgID)
			},
			Properties: map[string]string{"role": "agent"},
		}, moduleName, ver, "provisioning", resources, st, c.out, c.createResource, c.writeState)
		if err != nil {
			return fmt.Errorf("creating agent-to-coordinator ingress: %w", err)
		}

		// 1c. gRPC ingress — agents use the gRPC port for enrollment traffic.
		// Skipped when it equals the HTTP port (the HTTP rule already covers
		// it).
		if plan.CoordinatorGRPCPort != plan.CoordinatorPort {
			resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
				Label:    "Agent-to-coordinator gRPC ingress",
				TypeName: cloud.TypeAWSEC2SecurityGroupIngress,
				BuildDesiredState: func() ([]byte, error) {
					return horde.AgentToCoordinatorGRPCIngressDesiredState(plan, sgID)
				},
				Properties: map[string]string{"role": "agent"},
			}, moduleName, ver, "provisioning", resources, st, c.out, c.createResource, c.writeState)
			if err != nil {
				return fmt.Errorf("creating agent-to-coordinator gRPC ingress: %w", err)
			}
		}
	}

	// 2-3. IAM role and instance profile. A referenced profile (horde.agents.instanceProfile)
	// is recorded as external: no role, no profile, and no IAM create call.
	if plan.Profile.External() {
		resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
			Label:      "Agent instance profile",
			TypeName:   cloud.TypeAWSIAMInstanceProfile,
			ExternalID: plan.Profile.Name,
			Properties: map[string]string{"role": "agent"},
		}, moduleName, ver, "provisioning", resources, st, c.out, c.createResource, c.writeState)
		if err != nil {
			return fmt.Errorf("recording agent instance profile: %w", err)
		}
	} else {
		resources, err = c.createAgentIAM(ctx, st, plan, resources, ver)
		if err != nil {
			return err
		}
	}

	// 4. Launch Template
	fmt.Fprintf(c.out, "Creating launch template %s...\n", plan.LaunchTemplateName)
	userData, err := horde.AgentUserData(horde.AgentUserDataConfig{
		Connection:      plan.Connection,
		CAPath:          plan.CAPath,
		CoordinatorIP:   plan.CoordinatorPrivateIP,
		CoordinatorPort: plan.CoordinatorPort,
	})
	if err != nil {
		return fmt.Errorf("generating agent user data: %w", err)
	}

	resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
		Label:    "Launch template",
		TypeName: cloud.TypeAWSEC2LaunchTemplate,
		BuildDesiredState: func() ([]byte, error) {
			return horde.LaunchTemplateDesiredState(plan, sgID, userData)
		},
		Properties: map[string]string{
			horde.ConnectionProperty: plan.Connection.Record(),
			"hordeAgentContract":     "1",
			"hordeAgentCAPath":       plan.CAPath,
			"role":                   "agent",
			"instanceType":           plan.InstanceType,
			"imageId":                plan.AmiID,
		},
	}, moduleName, ver, "provisioning", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return fmt.Errorf("creating launch template: %w", err)
	}
	ltID := resources[len(resources)-1].Identifier

	// 5. Auto Scaling Group
	fmt.Fprintf(c.out, "Creating auto scaling group %s...\n", plan.ASGName)
	resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
		Label:    "Auto Scaling Group",
		TypeName: cloud.TypeAWSAutoScalingAutoScalingGroup,
		BuildDesiredState: func() ([]byte, error) {
			return horde.ASGDesiredState(plan, ltID)
		},
		Properties: map[string]string{
			"role":            "agent",
			"minSize":         strconv.Itoa(plan.MinSize),
			"desiredCapacity": strconv.Itoa(plan.DesiredCapacity),
			"maxSize":         strconv.Itoa(plan.MaxSize),
			"instanceType":    plan.InstanceType,
			"imageId":         plan.AmiID,
		},
	}, moduleName, ver, "ready", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return fmt.Errorf("creating auto scaling group: %w", err)
	}

	// 6-9. Queue-based scaling resources (policies then alarms) — only when enabled.
	// Policies are created before alarms because AlarmActions reference the policy ARN.
	if plan.ScalingEnabled {
		resources, err = c.applyScalingResources(ctx, plan, resources, st, ver)
		if err != nil {
			return fmt.Errorf("creating scaling resources: %w", err)
		}
	}

	c.printPostCreate(plan, resources[len(resources)-1].Identifier)
	return nil
}

// createAgentIAM creates the agent IAM role and the instance profile that wraps it.
func (c command) createAgentIAM(ctx context.Context, st *fabricastate.State, plan *horde.AgentsCreatePlan, resources []fabricastate.ModuleResource, ver string) ([]fabricastate.ModuleResource, error) {
	fmt.Fprintf(c.out, "Creating agent IAM role %s...\n", plan.RoleName)
	resources, err := provision.ExecuteStep(ctx, provision.CreateStep{
		Label:             "Agent IAM role",
		TypeName:          cloud.TypeAWSIAMRole,
		BuildDesiredState: func() ([]byte, error) { return horde.AgentRoleDesiredState(plan) },
		Properties:        map[string]string{"role": "agent"},
	}, moduleName, ver, "provisioning", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return nil, fmt.Errorf("creating agent IAM role: %w", err)
	}

	fmt.Fprintf(c.out, "Creating agent instance profile %s...\n", plan.InstanceProfileName)
	resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
		Label:             "Agent instance profile",
		TypeName:          cloud.TypeAWSIAMInstanceProfile,
		BuildDesiredState: func() ([]byte, error) { return horde.AgentInstanceProfileDesiredState(plan) },
		ResourceIdentifier: func(created *cloud.Resource) string {
			name := plan.InstanceProfileName
			if created.Identifier != "" && !strings.HasPrefix(created.Identifier, "arn:") {
				name = created.Identifier
			}
			return name
		},
		Properties: map[string]string{"role": "agent"},
	}, moduleName, ver, "provisioning", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return nil, fmt.Errorf("creating agent instance profile: %w", err)
	}
	return resources, nil
}

func (c command) applyScalingResources(ctx context.Context, plan *horde.AgentsCreatePlan, resources []fabricastate.ModuleResource, st *fabricastate.State, ver string) ([]fabricastate.ModuleResource, error) {
	// 6. Scale-out policy (created before alarms so AlarmActions can reference its ARN)
	fmt.Fprintf(c.out, "Creating scale-out policy %s...\n", plan.ScaleOutPolicyName)
	oplog.WithModule("horde-agents").Debug("creating scale-out policy", "policy", plan.ScaleOutPolicyName)
	var err error
	resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
		Label:    "Scale-out policy",
		TypeName: cloud.TypeAWSAutoScalingScalingPolicy,
		BuildDesiredState: func() ([]byte, error) {
			return horde.ScaleOutPolicyDesiredState(plan)
		},
		Properties: map[string]string{
			"role":                 "agent",
			"scalingPolicy":        "scale-out",
			"scaleOutThreshold":    fmt.Sprintf("%g", plan.ScaleOutThreshold),
			"PolicyName":           plan.ScaleOutPolicyName,
			"AutoScalingGroupName": plan.ASGName,
		},
	}, moduleName, ver, "ready", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return resources, fmt.Errorf("creating scale-out policy: %w", err)
	}
	scaleOutPolicyARN := resources[len(resources)-1].Identifier

	// 7. Scale-in policy
	fmt.Fprintf(c.out, "Creating scale-in policy %s...\n", plan.ScaleInPolicyName)
	oplog.WithModule("horde-agents").Debug("creating scale-in policy", "policy", plan.ScaleInPolicyName)
	resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
		Label:    "Scale-in policy",
		TypeName: cloud.TypeAWSAutoScalingScalingPolicy,
		BuildDesiredState: func() ([]byte, error) {
			return horde.ScaleInPolicyDesiredState(plan)
		},
		Properties: map[string]string{
			"role":                 "agent",
			"scalingPolicy":        "scale-in",
			"cooldown":             fmt.Sprintf("%d", plan.ScaleInCooldown),
			"scaleInThreshold":     fmt.Sprintf("%g", plan.ScaleInThreshold),
			"PolicyName":           plan.ScaleInPolicyName,
			"AutoScalingGroupName": plan.ASGName,
		},
	}, moduleName, ver, "ready", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return resources, fmt.Errorf("creating scale-in policy: %w", err)
	}
	scaleInPolicyARN := resources[len(resources)-1].Identifier

	// 8. Scale-out alarm — uses the real policy ARN from Cloud Control.
	fmt.Fprintf(c.out, "Creating scale-out alarm %s...\n", plan.ScaleOutAlarmName)
	oplog.WithModule("horde-agents").Debug("creating scale-out alarm", "alarm", plan.ScaleOutAlarmName)
	resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
		Label:    "Scale-out alarm",
		TypeName: cloud.TypeAWSCloudWatchAlarm,
		BuildDesiredState: func() ([]byte, error) {
			return horde.ScaleOutAlarmDesiredState(plan, scaleOutPolicyARN)
		},
		Properties: map[string]string{
			"role":                 "agent",
			"scalingAlarm":         "scale-out",
			"threshold":            fmt.Sprintf("%g", plan.ScaleOutThreshold),
			"metricName":           plan.MetricName,
			"metricNs":             plan.MetricNamespace,
			"AlarmName":            plan.ScaleOutAlarmName,
			"AutoScalingGroupName": plan.ASGName,
		},
	}, moduleName, ver, "ready", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return resources, fmt.Errorf("creating scale-out alarm: %w", err)
	}

	// 9. Scale-in alarm — uses the real policy ARN from Cloud Control.
	fmt.Fprintf(c.out, "Creating scale-in alarm %s...\n", plan.ScaleInAlarmName)
	oplog.WithModule("horde-agents").Debug("creating scale-in alarm", "alarm", plan.ScaleInAlarmName)
	resources, err = provision.ExecuteStep(ctx, provision.CreateStep{
		Label:    "Scale-in alarm",
		TypeName: cloud.TypeAWSCloudWatchAlarm,
		BuildDesiredState: func() ([]byte, error) {
			return horde.ScaleInAlarmDesiredState(plan, scaleInPolicyARN)
		},
		Properties: map[string]string{
			"role":                 "agent",
			"scalingAlarm":         "scale-in",
			"threshold":            fmt.Sprintf("%g", plan.ScaleInThreshold),
			"metricName":           plan.MetricName,
			"metricNs":             plan.MetricNamespace,
			"AlarmName":            plan.ScaleInAlarmName,
			"AutoScalingGroupName": plan.ASGName,
		},
	}, moduleName, ver, "ready", resources, st, c.out, c.createResource, c.writeState)
	if err != nil {
		return resources, fmt.Errorf("creating scale-in alarm: %w", err)
	}

	return resources, nil
}

func (c command) printDryRun(plan *horde.AgentsCreatePlan, warnings []string) {
	extraFields := []provision.PlanField{
		{Key: "Agent AMI ID", Value: plan.AmiID},
		{Key: "Coordinator IP", Value: plan.CoordinatorPrivateIP},
		{Key: "Coordinator port", Value: fmt.Sprintf("%d", plan.CoordinatorPort)},
		{Key: "Min size", Value: fmt.Sprintf("%d", plan.MinSize)},
		{Key: "Desired capacity", Value: fmt.Sprintf("%d", plan.DesiredCapacity)},
		{Key: "Max size", Value: fmt.Sprintf("%d", plan.MaxSize)},
	}
	extraFields = append(extraFields, rootVolumeFields(plan)...)
	if plan.VPCID != "" {
		extraFields = append(extraFields, provision.PlanField{Key: "Placement", Value: plan.VPCID + " / " + plan.SubnetID})
	}
	if plan.ScalingEnabled {
		extraFields = append(extraFields,
			provision.PlanField{Key: "Scaling enabled", Value: "yes"},
			provision.PlanField{Key: "Scale-out threshold", Value: fmt.Sprintf("%g", plan.ScaleOutThreshold)},
			provision.PlanField{Key: "Scale-in threshold", Value: fmt.Sprintf("%g", plan.ScaleInThreshold)},
			provision.PlanField{Key: "Scale-in cooldown", Value: fmt.Sprintf("%ds", plan.ScaleInCooldown)},
			provision.PlanField{Key: "Metric", Value: fmt.Sprintf("%s/%s", plan.MetricNamespace, plan.MetricName)},
		)
	}

	resources := agentResourceLines(plan)
	if plan.ScalingEnabled {
		resources = append(resources,
			"Scale-out Policy:     "+plan.ScaleOutPolicyName,
			"Scale-in Policy:      "+plan.ScaleInPolicyName,
			"Scale-out Alarm:      "+plan.ScaleOutAlarmName,
			"Scale-in Alarm:       "+plan.ScaleInAlarmName,
		)
	}

	spec := provision.DryRunSpec{
		Title:         "Horde build agent pool",
		Info:          agentsPlanInfo(plan),
		ExtraFields:   extraFields,
		Resources:     resources,
		CostResources: plan.CostResources,
		Costs:         c.costs,
		OmitVolume:    true,
		Warnings:      warnings,
	}
	if plan.ScalingEnabled {
		spec.RawBetween = func(w io.Writer) {
			fmt.Fprintln(w)
			fmt.Fprintln(w, "  "+horde.ScalingPublisherNote)
		}
	}
	provision.DryRun(c.out, spec)
}

func (c command) printApplyPlan(plan *horde.AgentsCreatePlan) {
	fields := []provision.PlanField{
		{Key: "Agent AMI ID", Value: plan.AmiID},
		{Key: "Coordinator", Value: fmt.Sprintf("%s:%d", plan.CoordinatorPrivateIP, plan.CoordinatorPort)},
		{Key: "Capacity", Value: fmt.Sprintf("%d/%d/%d (min/desired/max)", plan.MinSize, plan.DesiredCapacity, plan.MaxSize)},
	}
	fields = append(fields, rootVolumeFields(plan)...)
	if plan.VPCID != "" {
		fields = append(fields, provision.PlanField{Key: "Placement", Value: plan.VPCID + " / " + plan.SubnetID})
	}
	provision.WriteApplyPlan(c.out, provision.ApplyPlanSpec{
		Title:       "Horde build agent pool",
		Info:        agentsPlanInfo(plan),
		ExtraFields: fields,
		OmitVolume:  true,
		Resources:   agentResourceLines(plan),
	})
}

// agentResourceLines lists the agent pool's base resources, then the IAM
// constraint lines. A referenced profile is one row, marked as not managed.
func agentResourceLines(plan *horde.AgentsCreatePlan) []string {
	lines := []string{"Agent Security Group:   " + plan.SGName}
	lines = append(lines, provision.ProfileLines(plan.Profile, "Agent IAM Role:         "+plan.RoleName, "Agent Instance Profile: "+plan.InstanceProfileName)...)
	lines = append(lines, "Launch Template:        "+plan.LaunchTemplateName, "Auto Scaling Group:     "+plan.ASGName)
	return append(lines, provision.IAMResourceLines(plan.IAM)...)
}

// agentsPlanInfo is the header shared by the agent-pool dry run and apply plan.
// The launch template sets no data volume (the AMI supplies it), so both
// callers pass OmitVolume.
func agentsPlanInfo(plan *horde.AgentsCreatePlan) provision.PlanInfo {
	return provision.PlanInfo{
		Account:      plan.Account,
		Region:       plan.Region,
		NamePrefix:   plan.Prefix.String(),
		InstanceType: plan.InstanceType,
	}
}

func (c command) printPostCreate(plan *horde.AgentsCreatePlan, asgID string) {
	details := []provision.PlanField{
		{Key: "Coordinator", Value: fmt.Sprintf("%s:%d", plan.CoordinatorPrivateIP, plan.CoordinatorPort)},
		{Key: "Capacity", Value: fmt.Sprintf("%d/%d/%d (min/desired/max)", plan.MinSize, plan.DesiredCapacity, plan.MaxSize)},
		{Key: "Launch Template", Value: plan.LaunchTemplateName},
	}
	if plan.ScalingEnabled {
		details = append(details,
			provision.PlanField{Key: "Scaling", Value: "enabled (queue-based)"},
			provision.PlanField{Key: "Metric", Value: fmt.Sprintf("%s/%s", plan.MetricNamespace, plan.MetricName)},
		)
	}

	provision.PostCreate(c.out, provision.PostCreateSpec{
		Title:        "Horde agent pool",
		InstanceID:   asgID,
		StatusDetail: fmt.Sprintf("provisioning (%d desired instances launching)", plan.DesiredCapacity),
		Details:      details,
		NextSteps: []string{
			"fabrica horde agents status    Check agent pool status",
			"fabrica horde agents approve   Approve pending agent enrollments",
			"fabrica horde status           Check coordinator health",
		},
		RawAfter: func(w io.Writer) {
			fmt.Fprintln(w)
			fmt.Fprintln(w, "  Note: Operator access is via AWS Systems Manager Session Manager.")
			fmt.Fprintln(w)
			fmt.Fprintln(w, "  If agents don't enroll within 5 minutes, check:")
			fmt.Fprintln(w, "    /var/log/fabrica-horde-agent-init.log  on each agent instance")
			fmt.Fprintln(w, "  Agents that reach Horde wait for approval: fabrica horde agents approve")
			if plan.ScalingEnabled {
				fmt.Fprintln(w)
				fmt.Fprintln(w, "  "+horde.ScalingPublisherNote)
			}
		},
	})
}

// agentsProvisioned returns true if the horde module has an ASG resource recorded.
func agentsProvisioned(st *fabricastate.State) bool {
	m := st.GetModule(moduleName)
	if m == nil {
		return false
	}
	_, ok := stateutil.ResourceByType(m, cloud.TypeAWSAutoScalingAutoScalingGroup)
	return ok
}
