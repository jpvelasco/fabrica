package config

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"strings"

	"github.com/jpvelasco/fabrica/internal/naming"
	"github.com/jpvelasco/fabrica/internal/tags"
	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"
)

const (
	DefaultFile      = "fabrica.yaml"
	DefaultProvider  = "aws"
	DefaultAWSRegion = "us-east-1"
)

// Path returns the config file selected by the explicit path/profile flags.
func Path(explicit, profile string) string {
	if explicit != "" || profile == "" {
		return explicit
	}
	return fmt.Sprintf("fabrica-%s.yaml", profile)
}

// Save writes the config to a YAML file at the given path.
// If path is empty, defaults to fabrica.yaml.
func (c *Config) Save(path string) error {
	data, err := c.YAML()
	if err != nil {
		return err
	}
	return writeConfigFile(configFilePath(path), data)
}

// YAML renders the config in the on-disk schema used by fabrica.yaml.
func (c *Config) YAML() ([]byte, error) {
	out, err := yaml.Marshal(c.fileConfig())
	if err != nil {
		return nil, fmt.Errorf("marshaling config: %w", err)
	}
	return out, nil
}

type Config struct {
	Cloud       Cloud             `mapstructure:"cloud"       yaml:"cloud"`
	State       State             `mapstructure:"state"       yaml:"state"`
	Perforce    PerforceConfig    `mapstructure:"perforce"    yaml:"perforce"`
	Horde       HordeConfig       `mapstructure:"horde"       yaml:"horde"`
	Lore        LoreConfig        `mapstructure:"lore"        yaml:"lore"`
	Workstation WorkstationConfig `mapstructure:"workstation" yaml:"workstation"`
	CI          CIConfig          `mapstructure:"ci"          yaml:"ci"`
	Deploy      DeployConfig      `mapstructure:"deploy"      yaml:"deploy"`
	DDC         DDCConfig         `mapstructure:"ddc"         yaml:"ddc"`
	Cost        CostConfig        `mapstructure:"cost"        yaml:"cost"`
	Ops         OpsConfig         `mapstructure:"ops"         yaml:"ops"`
}

// PerforceConfig holds the perforce: section of fabrica.yaml.
type PerforceConfig struct {
	Version      string               `mapstructure:"version"      yaml:"version"`
	InstanceType string               `mapstructure:"instanceType" yaml:"instanceType"`
	VolumeSize   int                  `mapstructure:"volumeSize"   yaml:"volumeSize"`
	VPCId        string               `mapstructure:"vpcId"        yaml:"vpcId"`
	SubnetId     string               `mapstructure:"subnetId"     yaml:"subnetId"`
	AllowedCIDR  string               `mapstructure:"allowedCidr"  yaml:"allowedCidr"`
	Backup       PerforceBackupConfig `mapstructure:"backup"       yaml:"backup"`
	// IAM overrides cloud.aws.iam for this module when a field is set.
	IAM IAM `mapstructure:"iam" yaml:"iam,omitempty"`
	// InstanceProfile names a pre-created instance profile (a name or an
	// instance-profile ARN). Empty means Fabrica creates the role and profile.
	InstanceProfile string `mapstructure:"instanceProfile" yaml:"instanceProfile,omitempty"`
}

// PerforceBackupConfig holds the perforce.backup: section of fabrica.yaml.
// Defaults are applied in the perforce plan layer (path, S3 prefix).
type PerforceBackupConfig struct {
	Path     string `mapstructure:"path"     yaml:"path"`
	S3Export bool   `mapstructure:"s3Export" yaml:"s3Export"`
	S3Bucket string `mapstructure:"s3Bucket" yaml:"s3Bucket"`
	S3Prefix string `mapstructure:"s3Prefix" yaml:"s3Prefix"`
	// Schedule is a cron expression (5 fields). Empty means no schedule.
	// When set, cost report includes backup-storage lines and `backup schedule`
	// prints the runbook for cron/EventBridge + restore/verify.
	Schedule string `mapstructure:"schedule" yaml:"schedule"`
	// Retain is how many completed backups to keep when a schedule is set.
	Retain int `mapstructure:"retain" yaml:"retain"`
}

// HordeConfig holds the horde: section of fabrica.yaml.
type HordeConfig struct {
	AmiID        string            `mapstructure:"amiId"        yaml:"amiId"`
	InstanceType string            `mapstructure:"instanceType" yaml:"instanceType"`
	VolumeSize   int               `mapstructure:"volumeSize"   yaml:"volumeSize"`
	VPCId        string            `mapstructure:"vpcId"        yaml:"vpcId"`
	SubnetId     string            `mapstructure:"subnetId"     yaml:"subnetId"`
	Port         int               `mapstructure:"port"         yaml:"port"`
	GRPCPort     int               `mapstructure:"grpcPort"     yaml:"grpcPort"`
	TLS          HordeTLSConfig    `mapstructure:"tls"          yaml:"tls"`
	ClientCAPath string            `mapstructure:"clientCAPath" yaml:"clientCAPath"`
	AllowedCIDR  string            `mapstructure:"allowedCidr"  yaml:"allowedCidr"`
	Agents       HordeAgentsConfig `mapstructure:"agents"       yaml:"agents"`
	// StreamID and TemplateID name a stream and job template in the
	// coordinator's globals.json (docs/horde-jobs.md). Change 0 means latest.
	StreamID   string `mapstructure:"streamId"   yaml:"streamId"`
	TemplateID string `mapstructure:"templateId" yaml:"templateId"`
	Change     int    `mapstructure:"change"     yaml:"change"`
	// IAM overrides cloud.aws.iam for the coordinator and the agent pool.
	IAM IAM `mapstructure:"iam" yaml:"iam,omitempty"`
	// InstanceProfile names a pre-created instance profile for the coordinator (name or ARN).
	InstanceProfile string `mapstructure:"instanceProfile" yaml:"instanceProfile,omitempty"`
}

// HordeTLSConfig names operator-supplied PEM material on the coordinator.
type HordeTLSConfig struct {
	Enabled    bool   `mapstructure:"enabled"    yaml:"enabled"`
	ServerName string `mapstructure:"serverName" yaml:"serverName"`
	CertPath   string `mapstructure:"certPath"   yaml:"certPath"`
	KeyPath    string `mapstructure:"keyPath"    yaml:"keyPath"`
	CAPath     string `mapstructure:"caPath"     yaml:"caPath"`
}

// HordeAgentsConfig holds the horde.agents: section of fabrica.yaml.
// Used by `fabrica horde agents create` to provision an Auto Scaling Group
// of Horde build agents.
type HordeAgentsConfig struct {
	CAPath          string `mapstructure:"caPath"          yaml:"caPath"`
	AmiID           string `mapstructure:"amiId"           yaml:"amiId"`
	InstanceType    string `mapstructure:"instanceType"    yaml:"instanceType"`
	MinSize         int    `mapstructure:"minSize"         yaml:"minSize"`
	DesiredCapacity int    `mapstructure:"desiredCapacity" yaml:"desiredCapacity"`
	MaxSize         int    `mapstructure:"maxSize"         yaml:"maxSize"`
	// VPCID and SubnetID place the agent pool explicitly. They must be set
	// together; when both are omitted the pool follows the coordinator's
	// placement, falling back to the account default VPC.
	VPCID    string                   `mapstructure:"vpcId"           yaml:"vpcId"`
	SubnetID string                   `mapstructure:"subnetId"        yaml:"subnetId"`
	Spot     bool                     `mapstructure:"spot"            yaml:"spot"`
	Schedule CapacitySchedule         `mapstructure:"schedule"        yaml:"schedule"`
	Scaling  HordeAgentsScalingConfig `mapstructure:"scaling"        yaml:"scaling"`
	// InstanceProfile names a pre-created instance profile for the agent pool (name or ARN).
	InstanceProfile string `mapstructure:"instanceProfile" yaml:"instanceProfile,omitempty"`
	// VolumeSize is the agent root volume in GiB. Zero keeps the AMI's own root
	// size; a larger value is applied at launch (the filesystem grows on boot),
	// so a UE stream sync does not need a different AMI.
	VolumeSize int `mapstructure:"volumeSize" yaml:"volumeSize,omitempty"`
}

// HordeAgentsScalingConfig holds queue-based autoscaling settings for the
// Horde agent pool. When Enabled is true, the create path provisions a
// CloudWatch alarm pair and a target-tracking scaling policy attached to the
// ASG. Min/Max from the parent config act as hard bounds.
type HordeAgentsScalingConfig struct {
	Enabled           bool    `mapstructure:"enabled"           yaml:"enabled"`
	ScaleOutThreshold float64 `mapstructure:"scaleOutThreshold" yaml:"scaleOutThreshold"`
	ScaleInThreshold  float64 `mapstructure:"scaleInThreshold"  yaml:"scaleInThreshold"`
	ScaleInCooldown   int     `mapstructure:"scaleInCooldown"   yaml:"scaleInCooldown"`
	MetricName        string  `mapstructure:"metricName"        yaml:"metricName"`
	MetricNamespace   string  `mapstructure:"metricNamespace"   yaml:"metricNamespace"`
}

// LoreConfig holds the lore: section of fabrica.yaml.
// AMI-first: lore.amiId must point at an AMI that already contains loreserver.
type LoreConfig struct {
	AmiID        string `mapstructure:"amiId"        yaml:"amiId"`
	InstanceType string `mapstructure:"instanceType" yaml:"instanceType"`
	VolumeSize   int    `mapstructure:"volumeSize"   yaml:"volumeSize"`
	VPCId        string `mapstructure:"vpcId"        yaml:"vpcId"`
	SubnetId     string `mapstructure:"subnetId"     yaml:"subnetId"`
	AllowedCIDR  string `mapstructure:"allowedCidr"  yaml:"allowedCidr"`
	// StoreBackend selects the Lore store backend: "local" (default, EBS-only)
	// or "s3" (S3-backed immutable/mutable/lock stores). When "s3", Fabrica
	// provisions the versioned S3 bucket, the four DynamoDB store tables the
	// 0.8.6 aws store plugin requires (fragments, metadata, mutable, locks),
	// and an IAM role/instance profile with S3 + DynamoDB permissions.
	StoreBackend string `mapstructure:"storeBackend" yaml:"storeBackend"`
	// StoreBucket is the S3 bucket name for the Lore store (used when storeBackend
	// is "s3"). Defaults to "fabrica-lore-store-<account>-<region>" if empty.
	// DynamoDB table names derive from it: <bucket>-fragments/-metadata/-mutable/-locks.
	StoreBucket string `mapstructure:"storeBucket" yaml:"storeBucket"`
	// TLSConfig holds optional TLS settings for the Lore server.
	// When Enabled, create writes the cert/key paths into cloud-init and
	// the instance verifies those files exist on the AMI at boot.
	TLSConfig LoreTLSConfig `mapstructure:"tls" yaml:"tls"`
	// IAM overrides cloud.aws.iam for this module when a field is set.
	IAM IAM `mapstructure:"iam" yaml:"iam,omitempty"`
	// InstanceProfile names a pre-created instance profile (name or ARN).
	InstanceProfile string `mapstructure:"instanceProfile" yaml:"instanceProfile,omitempty"`
}

// LoreTLSConfig holds optional TLS settings for the Lore server.
// When Enabled is true, CertPath and KeyPath must be absolute AMI paths;
// Fabrica does not provision or rotate the files.
type LoreTLSConfig struct {
	Enabled  bool   `mapstructure:"enabled"  yaml:"enabled"`
	CertPath string `mapstructure:"certPath" yaml:"certPath"`
	KeyPath  string `mapstructure:"keyPath"  yaml:"keyPath"`
}

// CIConfig holds the ci: section of fabrica.yaml. Defaults are applied in the
// ci plan layer (internal/ci), matching the Horde/Workstation pattern.
// VPCId and SubnetId place the CodeBuild project inside a VPC so builds can
// reach a private-IP Horde; empty values fall back to the account default VPC.
type CIConfig struct {
	HordeCAPath  string `mapstructure:"hordeCAPath"  yaml:"hordeCAPath"`
	ProjectName  string `mapstructure:"projectName"  yaml:"projectName"`
	ComputeType  string `mapstructure:"computeType"  yaml:"computeType"`
	Image        string `mapstructure:"image"        yaml:"image"`
	BuildTimeout int    `mapstructure:"buildTimeout" yaml:"buildTimeout"`
	VPCId        string `mapstructure:"vpcId"        yaml:"vpcId"`
	SubnetId     string `mapstructure:"subnetId"     yaml:"subnetId"`
	Pipeline     bool   `mapstructure:"pipeline"     yaml:"pipeline"`
	// IAM overrides cloud.aws.iam for the CodeBuild role when a field is set.
	IAM IAM `mapstructure:"iam" yaml:"iam,omitempty"`
}

// DeployConfig holds the deploy: section of fabrica.yaml. Defaults are applied
// in the deploy plan layer (internal/deploy), matching the CI/Horde pattern.
type DeployConfig struct {
	AliasName        string `mapstructure:"aliasName"                yaml:"aliasName"`
	RoleName         string `mapstructure:"roleName"                 yaml:"roleName"`
	FleetName        string `mapstructure:"fleetName"                yaml:"fleetName"`
	InstanceType     string `mapstructure:"instanceType"             yaml:"instanceType"`
	FleetType        string `mapstructure:"fleetType"                yaml:"fleetType"`
	LaunchPath       string `mapstructure:"launchPath"               yaml:"launchPath"`
	BuildBucket      string `mapstructure:"buildBucket"              yaml:"buildBucket"`
	BuildOS          string `mapstructure:"buildOs"                  yaml:"buildOs"`
	FromPort         int    `mapstructure:"fromPort"                 yaml:"fromPort"`
	ToPort           int    `mapstructure:"toPort"                   yaml:"toPort"`
	DesiredInstances int    `mapstructure:"desiredInstances"         yaml:"desiredInstances"`
	// MinimumInstances bounds the fleet's EC2 count from below
	// (LocationCapacity.MinimumNumberOfInstances). Zero means no lower bound.
	MinimumInstances int `mapstructure:"minimumInstances" yaml:"minimumInstances"`
	// MaximumInstances bounds the fleet's EC2 count from above
	// (LocationCapacity.MaximumNumberOfInstances). Zero defaults to
	// DesiredInstances, so the fleet comes up exactly at the planned size.
	MaximumInstances         int `mapstructure:"maximumInstances" yaml:"maximumInstances"`
	ActivationTimeoutMinutes int `mapstructure:"activationTimeoutMinutes" yaml:"activationTimeoutMinutes"`
	// AllowedCIDR is the inbound CIDR granted UDP access to the fleet's
	// server port(s). Empty defaults to 0.0.0.0/0 (public UDP).
	AllowedCIDR string `mapstructure:"allowedCidr" yaml:"allowedCidr"`
}

// DDCConfig holds the ddc: section of fabrica.yaml.
// AMI-first Unreal Cloud DDC (Jupiter / Zen). Single home-region in V1.
type DDCConfig struct {
	Backend            string               `mapstructure:"backend"            yaml:"backend"` // zen|scylla; default zen
	AmiID              string               `mapstructure:"amiId"              yaml:"amiId"`
	ScyllaAmiID        string               `mapstructure:"scyllaAmiId"        yaml:"scyllaAmiId"`
	InstanceType       string               `mapstructure:"instanceType"       yaml:"instanceType"`
	VolumeSize         int                  `mapstructure:"volumeSize"         yaml:"volumeSize"`
	ScyllaInstanceType string               `mapstructure:"scyllaInstanceType" yaml:"scyllaInstanceType"`
	ScyllaVolumeSize   int                  `mapstructure:"scyllaVolumeSize"   yaml:"scyllaVolumeSize"`
	VPCId              string               `mapstructure:"vpcId"              yaml:"vpcId"`
	SubnetId           string               `mapstructure:"subnetId"           yaml:"subnetId"`
	AllowedCIDR        string               `mapstructure:"allowedCidr"        yaml:"allowedCidr"`
	InternalCIDR       string               `mapstructure:"internalCidr"       yaml:"internalCidr"`
	PublicPort         int                  `mapstructure:"publicPort"         yaml:"publicPort"`
	InternalPort       int                  `mapstructure:"internalPort"       yaml:"internalPort"`
	Bucket             string               `mapstructure:"bucket"             yaml:"bucket"`
	Namespace          string               `mapstructure:"namespace"          yaml:"namespace"`
	OIDC               DDCOIDCConfig        `mapstructure:"oidc"             yaml:"oidc"`
	Scylla             DDCScyllaConfig      `mapstructure:"scylla"           yaml:"scylla"`
	Replication        DDCReplicationConfig `mapstructure:"replication"    yaml:"replication"`
	// IAM overrides cloud.aws.iam for this module when a field is set.
	IAM IAM `mapstructure:"iam" yaml:"iam,omitempty"`
	// InstanceProfile names a pre-created instance profile (name or ARN), shared by the home and edge regions.
	InstanceProfile string `mapstructure:"instanceProfile" yaml:"instanceProfile,omitempty"`
}

// DDCScyllaConfig is the production Scylla topology overlay. Nodes=1 remains
// the V1 bootstrap. Nodes>=3 is the documented RF=3 production shape.
type DDCScyllaConfig struct {
	Nodes       int    `mapstructure:"nodes"       yaml:"nodes"`
	Replication int    `mapstructure:"replication" yaml:"replication"` // RF
	Datacenter  string `mapstructure:"datacenter"  yaml:"datacenter"`
}

// DDCReplicationConfig lists operator-managed DDC edge peers to write into
// cloud-init. Fabrica does not open replication sockets itself.
type DDCReplicationConfig struct {
	Enabled bool     `mapstructure:"enabled" yaml:"enabled"`
	Peers   []string `mapstructure:"peers"   yaml:"peers"`
}

// DDCOIDCConfig is optional OIDC for Cloud DDC. Disabled by default so
// existing static/CIDR auth stays unchanged.
type DDCOIDCConfig struct {
	Enabled      bool   `mapstructure:"enabled"      yaml:"enabled"`
	Issuer       string `mapstructure:"issuer"       yaml:"issuer"`
	ClientID     string `mapstructure:"clientId"     yaml:"clientId"`
	Audience     string `mapstructure:"audience"     yaml:"audience"`
	RedirectPath string `mapstructure:"redirectPath" yaml:"redirectPath"`
}

// WorkstationConfig holds the workstation: section of fabrica.yaml.
type WorkstationConfig struct {
	AmiID              string           `mapstructure:"amiId"              yaml:"amiId"`
	InstanceType       string           `mapstructure:"instanceType"       yaml:"instanceType"`
	VolumeSize         int              `mapstructure:"volumeSize"         yaml:"volumeSize"`
	VPCId              string           `mapstructure:"vpcId"              yaml:"vpcId"`
	SubnetId           string           `mapstructure:"subnetId"           yaml:"subnetId"`
	IdleTimeoutMinutes int              `mapstructure:"idleTimeoutMinutes" yaml:"idleTimeoutMinutes"`
	AllowedCIDR        string           `mapstructure:"allowedCidr"        yaml:"allowedCidr"`
	Spot               bool             `mapstructure:"spot"               yaml:"spot"`
	Schedule           CapacitySchedule `mapstructure:"schedule"           yaml:"schedule"`
	// IAM overrides cloud.aws.iam for this module when a field is set.
	IAM IAM `mapstructure:"iam" yaml:"iam,omitempty"`
	// InstanceProfile names a pre-created instance profile (name or ARN).
	InstanceProfile string `mapstructure:"instanceProfile" yaml:"instanceProfile,omitempty"`
}

// CapacitySchedule is a weekly on/off window used by Horde agents and
// workstations. Hours are 0–23 in timezone (IANA, default UTC).
type CapacitySchedule struct {
	Enabled  bool   `mapstructure:"enabled"  yaml:"enabled"`
	Timezone string `mapstructure:"timezone" yaml:"timezone"`
	Days     string `mapstructure:"days"     yaml:"days"` // e.g. Mon-Fri
	Start    string `mapstructure:"start"    yaml:"start"`
	Stop     string `mapstructure:"stop"     yaml:"stop"`
}

// CostConfig holds the cost: section of fabrica.yaml.
type CostConfig struct {
	Budgets []BudgetThreshold `mapstructure:"budgets" yaml:"budgets"`
}

// OpsConfig holds the optional ops: observability section of fabrica.yaml.
// When Enabled, `fabrica ops export` writes local dashboard/log/alarm hooks
// and cost report includes the standing CloudWatch lines. Fabrica does not
// provision dashboards or alarms in V1.
type OpsConfig struct {
	Enabled          bool     `mapstructure:"enabled"          yaml:"enabled"`
	Modules          []string `mapstructure:"modules"          yaml:"modules"`
	LogRetentionDays int      `mapstructure:"logRetentionDays" yaml:"logRetentionDays"`
}

// BudgetThreshold is a single local budget guardrail. Scope is "total" or a
// module name; Monthly is the USD/month ceiling; WarnPct is the warn threshold
// as a percent of Monthly (0 → engine default of 80).
type BudgetThreshold struct {
	Scope   string  `mapstructure:"scope"   yaml:"scope"`
	Monthly float64 `mapstructure:"monthly" yaml:"monthly"`
	WarnPct int     `mapstructure:"warnPct" yaml:"warnPct,omitempty"`
}

type Cloud struct {
	Provider string `mapstructure:"provider" yaml:"provider"`
	AWS      AWS    `mapstructure:"aws" yaml:"aws"`
}

// IAM is the path and permissions boundary for roles Fabrica creates.
// A per-module iam block wins field-by-field over cloud.aws.iam.
// Empty fields are omitted from desired state, which leaves the AWS default
// path "/" and no permissions boundary.
type IAM struct {
	Path                string `mapstructure:"path" yaml:"path,omitempty"`
	PermissionsBoundary string `mapstructure:"permissionsBoundary" yaml:"permissionsBoundary,omitempty"`
}

type AWS struct {
	Region    string            `mapstructure:"region" yaml:"region"`
	Profile   string            `mapstructure:"profile" yaml:"profile"`
	AccountID string            `mapstructure:"accountId" yaml:"accountId"`
	Tags      map[string]string `mapstructure:"tags" yaml:"tags"`
	Identity  AWSIdentity       `mapstructure:"identity" yaml:"identity,omitempty"`
	// IAM applies to EC2-module roles (workstation, horde including agents,
	// lore, perforce, ddc) and the CI CodeBuild role. Deploy ignores it.
	IAM IAM `mapstructure:"iam" yaml:"iam,omitempty"`
	// VolumeRequestTags must be present on the RunInstances request for both
	// the instance and the root volume. Cloud Control cannot tag the volume
	// it creates, so a non-empty map selects the EC2 SDK launch path.
	VolumeRequestTags map[string]string `mapstructure:"volumeRequestTags" yaml:"volumeRequestTags,omitempty"`
}

// AWSIdentity selects deployment ownership and the resource-name prefix; it has
// no per-module override.
type AWSIdentity struct {
	ManagedBy string `mapstructure:"managedBy" yaml:"managedBy,omitempty"`
	// NamePrefix prefixes every physical resource name. Empty or "fabrica"
	// selects the default; other values must pass naming.Resolve.
	NamePrefix string `mapstructure:"namePrefix" yaml:"namePrefix,omitempty"`
}

// ResolveNamePrefix returns the resource-name prefix. Invalid values fail with
// the naming validator's message, which names the rule that was broken.
func (c *Config) ResolveNamePrefix() (naming.Prefix, error) {
	value := ""
	if c != nil {
		value = c.Cloud.AWS.Identity.NamePrefix
	}
	return naming.Resolve(value)
}

// ResolveIdentity validates ownership for loaded and programmatic config.
func (c *Config) ResolveIdentity() (tags.Identity, error) {
	value := ""
	if c != nil {
		value = c.Cloud.AWS.Identity.ManagedBy
	}
	identity, err := tags.ResolveIdentity(value)
	if err != nil {
		return tags.Identity{}, fmt.Errorf("cloud.aws.identity.managedBy: %w", err)
	}
	return identity, nil
}

type State struct {
	Bucket   string `mapstructure:"bucket" yaml:"bucket"`
	Table    string `mapstructure:"table" yaml:"table"`
	KMSKeyID string `mapstructure:"kmsKeyId" yaml:"kmsKeyId"`
}

type fileConfig struct {
	Cloud       Cloud             `yaml:"cloud"`
	State       State             `yaml:"state"`
	Perforce    PerforceConfig    `yaml:"perforce"`
	Horde       HordeConfig       `yaml:"horde"`
	Lore        LoreConfig        `yaml:"lore"`
	Workstation WorkstationConfig `yaml:"workstation"`
	CI          CIConfig          `yaml:"ci"`
	Deploy      DeployConfig      `yaml:"deploy"`
	DDC         DDCConfig         `yaml:"ddc"`
	Cost        CostConfig        `yaml:"cost"`
	Ops         OpsConfig         `yaml:"ops"`
}

func (c *Config) fileConfig() fileConfig {
	return fileConfig{
		Cloud:       c.Cloud,
		State:       c.State,
		Perforce:    c.Perforce,
		Horde:       c.Horde,
		Lore:        c.Lore,
		Workstation: c.Workstation,
		CI:          c.CI,
		Deploy:      c.Deploy,
		DDC:         c.DDC,
		Cost:        c.Cost,
		Ops:         c.Ops,
	}
}

// Defaults returns a pre-populated Config with sensible defaults.
func Defaults() *Config {
	return &Config{
		Cloud: Cloud{
			Provider: DefaultProvider,
			AWS: AWS{
				Region: DefaultAWSRegion,
				Tags:   make(map[string]string),
			},
		},
	}
}

// Clone returns a deep copy of the config.
func (c *Config) Clone() *Config {
	out := *c
	out.Cloud.AWS.Tags = make(map[string]string, len(c.Cloud.AWS.Tags))
	maps.Copy(out.Cloud.AWS.Tags, c.Cloud.AWS.Tags)
	out.Cloud.AWS.VolumeRequestTags = maps.Clone(c.Cloud.AWS.VolumeRequestTags)
	if c.Ops.Modules != nil {
		out.Ops.Modules = append([]string(nil), c.Ops.Modules...)
	}
	return &out
}

// Load reads configuration from the given YAML file path, merges with defaults,
// and returns a fully populated Config. If path is empty, it searches for
// fabrica.yaml in the current directory.
func Load(path string) (*Config, error) {
	cfg := Defaults()

	v := viper.New()
	v.SetConfigType("yaml")

	if path != "" {
		v.SetConfigFile(path)
	} else {
		v.SetConfigFile(DefaultFile)
	}

	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); ok {
			return cfg, nil
		}
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("reading config: %w", err)
	}

	if err := v.Unmarshal(cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	// Viper lowercases map keys. Request-tag policies and tag conditions
	// compare the key exactly, so re-read the AWS tag maps from YAML and
	// keep the case the operator wrote.
	if err := restoreAWSTagMaps(v.ConfigFileUsed(), cfg); err != nil {
		return nil, err
	}
	cfg.normalize()
	if _, err := cfg.ResolveIdentity(); err != nil {
		return nil, err
	}
	if _, err := cfg.ResolveNamePrefix(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// readConfigFile is the file reader restoreAWSTagMaps uses. It is a test
// seam: Viper's successful first read makes a re-read failure unreachable
// otherwise, so tests swap it to exercise that error path.
var readConfigFile = os.ReadFile

// restoreAWSTagMaps re-reads cloud.aws.tags and cloud.aws.volumeRequestTags
// from the config file with their original key case. Viper lowercases map
// keys on unmarshal, and case-sensitive tag keys (for example Project) would
// otherwise fail request-tag policies and conditions. A missing file or a
// missing key leaves the unmarshaled value in place.
func restoreAWSTagMaps(path string, cfg *Config) error {
	if path == "" || cfg == nil {
		return nil
	}
	data, err := readConfigFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("reading AWS tag maps: %w", err)
	}
	var raw struct {
		Cloud struct {
			AWS struct {
				Tags              map[string]string `yaml:"tags"`
				VolumeRequestTags map[string]string `yaml:"volumeRequestTags"`
			} `yaml:"aws"`
		} `yaml:"cloud"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parsing AWS tag maps: %w", err)
	}
	if raw.Cloud.AWS.Tags != nil {
		cfg.Cloud.AWS.Tags = raw.Cloud.AWS.Tags
	}
	if raw.Cloud.AWS.VolumeRequestTags != nil {
		cfg.Cloud.AWS.VolumeRequestTags = raw.Cloud.AWS.VolumeRequestTags
	}
	return nil
}

func (c *Config) normalize() {
	if c.Cloud.Provider == "" {
		c.Cloud.Provider = DefaultProvider
	}
	if c.Cloud.AWS.Region == "" {
		c.Cloud.AWS.Region = DefaultAWSRegion
	}
	if c.Cloud.AWS.Tags == nil {
		c.Cloud.AWS.Tags = make(map[string]string)
	}
}

// Validate checks a path and permissions boundary. An empty IAM is valid.
// Path is the AWS root "/" or must start and end with "/" (for example
// "/fabrica/") and must not contain an empty segment. The boundary must be
// a customer or AWS managed policy ARN in the commercial, GovCloud, or
// China partition.
func (i IAM) Validate() error {
	if err := validateIAMPath(i.Path); err != nil {
		return err
	}
	return validatePermissionsBoundary(i.PermissionsBoundary)
}

func validateIAMPath(path string) error {
	if path == "" || path == "/" {
		return nil
	}
	if !strings.HasPrefix(path, "/") || !strings.HasSuffix(path, "/") || strings.Contains(path, "//") {
		return fmt.Errorf("iam.path %q must start and end with /", path)
	}
	return nil
}

func validatePermissionsBoundary(arn string) error {
	if arn == "" {
		return nil
	}
	if !iamPolicyARN(arn) {
		return fmt.Errorf("iam.permissionsBoundary %q must be an IAM policy ARN", arn)
	}
	return nil
}

// iamPolicyARN accepts policy ARNs only. A role ARN shares the iam:: prefix
// and must not be accepted as a permissions boundary.
func iamPolicyARN(arn string) bool {
	switch {
	case strings.HasPrefix(arn, "arn:aws:iam::"),
		strings.HasPrefix(arn, "arn:aws-us-gov:iam::"),
		strings.HasPrefix(arn, "arn:aws-cn:iam::"):
	default:
		return false
	}
	const marker = ":policy/"
	idx := strings.Index(arn, marker)
	if idx < 0 {
		return false
	}
	name := arn[idx+len(marker):]
	return name != "" && name != "/"
}

// ResolveIAM returns the constraints to put on a role. A non-empty module
// field replaces the global cloud.aws.iam value. Deploy does not call this.
func ResolveIAM(global, module IAM) (IAM, error) {
	out := global
	if module.Path != "" {
		out.Path = module.Path
	}
	if module.PermissionsBoundary != "" {
		out.PermissionsBoundary = module.PermissionsBoundary
	}
	if err := out.Validate(); err != nil {
		return IAM{}, err
	}
	return out, nil
}

// ValidateIAM checks the global block and every EC2 module override.
func (c *Config) ValidateIAM() error {
	if c == nil {
		return nil
	}
	for _, module := range []IAM{c.Perforce.IAM, c.Horde.IAM, c.Lore.IAM, c.Workstation.IAM, c.DDC.IAM, {}} {
		if _, err := ResolveIAM(c.Cloud.AWS.IAM, module); err != nil {
			return err
		}
	}
	return nil
}

var (
	instanceProfileNameRE = regexp.MustCompile(`^[\w+=,.@-]{1,128}$`)
	instanceProfileARNRE  = regexp.MustCompile(`^arn:(?:aws|aws-us-gov|aws-cn):iam::[0-9]{12}:instance-profile/(?:[\w+=,.@-]+/)*([\w+=,.@-]{1,128})$`)
)

// InstanceProfileName resolves <module>.instanceProfile to a profile name: a
// name, or an instance-profile ARN reduced to its last segment. Empty returns
// "" (Fabrica manages the profile). A role ARN or other malformed value fails.
func InstanceProfileName(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, "arn:") {
		if !instanceProfileNameRE.MatchString(value) {
			return "", fmt.Errorf("instanceProfile %q must be an instance profile name (1-128 letters, digits, or +=,.@_-) or an instance-profile ARN such as arn:aws:iam::123456789012:instance-profile/name", value)
		}
		return value, nil
	}
	match := instanceProfileARNRE.FindStringSubmatch(value)
	if match == nil {
		return "", fmt.Errorf("instanceProfile %q is not an instance-profile ARN. Use arn:aws:iam::<account-id>:instance-profile/<name> (a role ARN is not accepted), or set the profile name instead", value)
	}
	return match[1], nil
}
