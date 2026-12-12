# Fabrica

[![CI](https://github.com/jpvelasco/fabrica/actions/workflows/ci.yml/badge.svg)](https://github.com/jpvelasco/fabrica/actions/workflows/ci.yml)
[![npm](https://img.shields.io/npm/v/fabrica-cli)](https://www.npmjs.com/package/fabrica-cli)
[![golangci-lint](https://img.shields.io/badge/golangci--lint-enabled-brightgreen)](https://golangci-lint.run/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/jpvelasco/fabrica)](go.mod)

**Game studio infrastructure as code for AWS** — one binary and one YAML file to
provision Perforce (or Lore), Unreal Horde, Distributed DDC, CI, GameLift deploy,
and cloud workstations.

Fabrica is the sister tool to [Ludus](https://github.com/jpvelasco/ludus): Ludus
orchestrates builds; Fabrica gives them somewhere to run. Single Go binary, no
Terraform/Pulumi, no external CLIs — AWS Cloud Control API under the hood, cost
estimates before you write, DynamoDB-locked state so two engineers don't clobber
each other.

## Why Fabrica

Game studios aren't web apps. You need version control for terabyte asset
histories, a build farm for distributed cooks, a DDC that keeps iteration fast,
and a reliable way to stand all of it up without stitching Terraform modules,
bash scripts, and console clicks. Fabrica owns the full lifecycle — provision,
status, tear down — with typed-phrase confirmations and recoverable partial state.

## Current Status

**Current stable: v0.9.1** (2026-12-12). Maintainers can refresh coverage on demand from `main`, including the macOS report.

v0.9.0 (2026-12-11) introduced platform-specific binary packages for npm.
Horde agents support configurable root volumes and Perforce-backed Unreal jobs.
Workstation creation can resume after an EC2 capacity rejection.

v0.8.0 (2026-11-23) added pre-created
instance profiles, a resource name prefix, a VPC Block Public Access preflight, and a
generated Horde agent AMI, and fixed Horde 5.8 job submission. v0.7.2
(2026-11-16) updated the AWS SDK group. v0.7.1 (2026-11-15) fixed
`npm install -g fabrica-cli` on Windows
under PowerShell 7. v0.7.0
(2026-11-15) added TLS-secured Horde operations, configurable deployment ownership
(`cloud.aws.identity.managedBy`), safer state backend setup and persistence,
and a `--version` flag. Phase 0, Phase 1, Lore (v0.3: S3 store, `ami build`, TLS on
create, SSM on local store), and DDC (V1 + multi-region edge nodes) are
complete: Perforce, Horde, Lore, Distributed DDC (home + edge regions),
Workstation, CI, Deploy, Cost, drift detection with auto-remediation (`--fix`),
MCP server, IaC export, full-stack `destroy --all`, offline cost visibility,
and a CLI E2E suite. Install via `npm install -g fabrica-cli` or the matching
[GitHub Release](https://github.com/jpvelasco/fabrica/releases) — tagged
Releases are the source of truth for the current stable version. See
[ROADMAP.md](ROADMAP.md) for status and what's next.

Operational diagnostics are available on **stderr** via `--verbose` or
`FABRICA_LOG_LEVEL=debug` — normal stdout output (including `--json`) is not
affected.

| Module | Commands | Status |
|--------|----------|--------|
| `setup` / `doctor` / `status` / `drift` / `config show` | Foundation | Complete |
| `perforce` | `create`, `status`, `destroy`, `backup`, `backup schedule`, `backup verify`, `restore` | Complete |
| `horde` | `create`, `status`, `submit`, `destroy`, `ami build`, `agents schedule`, `agents metrics` | Complete |
| `lore` | `create`, `status`, `destroy`, `ami build` | Complete (AMI-first; local-store private path proven; S3 store provisioned, not re-verified on a known-good AMI) |
| `ddc` | `setup`, `status`, `destroy`, `region add`, `ami build`, `topology` | Complete (V1, home + edge regions) |
| `workstation` | `create`, `status`, `list`, `stop`, `start`, `schedule`, `terminate`, `ami build` | Complete |
| `ci` | `setup`, `trigger`, `status`, `logs`, `pipeline`, `destroy` | Complete |
| `deploy` | `setup`, `promote`, `rollback`, `status`, `destroy` | Complete |
| `cost` | `report`, `forecast`, `alerts` | Complete (offline, static price table) |
| `ops` | `export` | Complete (V1, local hooks) |
| `export` | `--format cloudformation\|terraform` | Complete (V2) |
| `destroy --all` | full-stack teardown | Complete |

Guidance, not provisioned: `ci pipeline` prints the CodePipeline path (no CodePipeline resource is created), `* schedule` commands print windows/hints (no EventBridge or cron is installed), `spot: true` only discounts estimates (no Spot capacity is requested), and `cost` is offline against a static us-east-1 price table, not live Pricing or Cost Explorer.

## Requirements

- Go 1.26.12+
- AWS credentials with permissions to create EC2 instances, security groups, S3 buckets, and DynamoDB tables. Studio IAM Identity Center / SSO is supported: set `cloud.aws.profile` to the named SSO profile and run `aws sso login` first. Expired sessions fail with an `aws sso login` hint on create/update/promote/destroy and `fabrica doctor`.
- IAM permission for `sts:GetCallerIdentity`

## Telemetry and network access

**Telemetry: none.** Fabrica sends nothing to the maintainer — no telemetry, no
update check, no crash reporting. It talks only to your AWS account, your own
provisioned hosts.

### CLI host (where you run `fabrica`)

| Destination | Why | Source |
|-------------|-----|--------|
| AWS APIs in your account (EC2, S3, DynamoDB, IAM, Cloud Control, CodeBuild, GameLift, SSM, STS) | All provisioning, state, and status work | AWS SDK v2, `internal/cloud/aws` |
| Your own provisioned hosts (private IPs): Horde `:5000`, DDC `/health/ready`, readiness TCP probes (`:1666`, `:5000`, `:41339`, `:8443`) | Status probes, `horde submit`, `ci trigger` | `cmd/horde/submit/client.go`, `internal/ddc/edges.go`, `cmd/internal/modstatus/modstatus.go` |

### Provisioned instances (fetched by the operator's instances at boot/bake, not by the CLI)

| Destination | Why | Source |
|-------------|-----|--------|
| `download.docker.com` | Docker Engine apt key + repo (Horde/agent docker bakes); key pinned by fingerprint | `cmd/horde/ami/pinned_apt.go` |
| `packages.microsoft.com` | .NET 8 apt key + repo (Horde native bakes); key pinned by fingerprint | `cmd/horde/ami/pinned_apt.go` |
| `www.mongodb.org` + `repo.mongodb.org` | MongoDB 7.0 apt key + repo (Horde native bakes); key pinned by fingerprint | `cmd/horde/ami/pinned_apt.go` |
| `awscli.amazonaws.com` | AWS CLI v2 zip + detached signature (Horde Packer bakes; signature checked against a pinned key) | `cmd/horde/ami/awscli_install.go` |
| `github.com` (`EpicGames/lore` releases) | Lore binary download (Lore Image Builder bakes) | `cmd/lore/ami/templates/component.yaml.tmpl` |
| `d1uj6qtbmh3dt5.cloudfront.net` | NICE DCV GPG key + pinned versioned tarball (workstation bakes) | `cmd/workstation/ami/templates/component.yaml.tmpl` |
| `package.perforce.com` | Helix Core apt key (pinned by fingerprint, dedicated keyring) + repo (Perforce + workstation cloud-init) | `internal/userdata/apt.go` (used by `internal/perforce/userdata.go`, `internal/workstation/userdata.go`) |

**Keep this list current:** whenever a new network destination is added to the
CLI or to any generated artifact (cloud-init, Image Builder components, Packer
HCL), add it to the table in the same change.

## Install

Fabrica ships as a single Go binary. Two ways to get it:

```bash
# Via npm (installs the prebuilt binary for your platform from the registry):
npm install -g fabrica-cli
# …or run without installing:
npx fabrica-cli --help

# Or via the Go toolchain:
go install github.com/jpvelasco/fabrica@latest
```

Prebuilt binaries for linux/macOS/windows (amd64) and linux/macOS (arm64) are
attached to each [GitHub Release](https://github.com/jpvelasco/fabrica/releases).

## Building

```bash
git clone https://github.com/jpvelasco/fabrica.git
cd fabrica
go build -o fabrica .
```

## Getting Started

Recommended first path: **foundation → DDC → Horde → deploy** (plus VCS when you
need a depot). Every create/setup command is idempotent, shows a plan + cost
estimate, and prompts before writing AWS (`--yes` skips; `--dry-run` previews).

### 1. Foundation (once per account)

```bash
go build -o fabrica .
cp fabrica.example.yaml fabrica.yaml   # set aws.region (accountId is optional)

fabrica setup --dry-run                # plan + ~$0.15/mo state backend estimate
fabrica setup                          # S3 state bucket + DynamoDB lock table
fabrica doctor                         # credentials, region, bucket, lock table
fabrica status                         # aggregate health (empty modules is fine)
```

### 2. Source of truth (pick one or both)

```bash
# Perforce Helix Core (terabyte asset history)
fabrica perforce create
fabrica perforce status                # TCP probe on 1666 → provisioning → ready

# Or Epic Lore (parallel alternative — see docs/lore-ami.md)
fabrica lore create && fabrica lore status -w
```

> **Private subnets:** these status commands probe the instance **private IP** and cannot succeed from a laptop outside the VPC — for private-only farms, verify with SSM (`aws ssm describe-instance-information` until `PingStatus` is `Online`) or from VPN/in-VPC. See [docs/ssm-private.md](docs/ssm-private.md).

### 3. Distributed DDC (keep cooks fast)

```bash
# AMI-first Unreal Cloud DDC (Jupiter) — see docs/ddc-ami.md
fabrica ddc setup                      # default backend: zen
fabrica ddc status --probe             # GET /health/ready
```

### 4. Horde build farm + CI

```bash
# Horde coordinator — job-capable Docker compose AMI (see docs/horde-ami.md)
fabrica horde create
fabrica horde status
fabrica ci setup
fabrica ci trigger examples/BuildGraph.sample.xml --wait
# low-level direct submit also works:
fabrica horde submit examples/BuildGraph.sample.xml   # needs horde.streamId and horde.templateId in fabrica.yaml; see docs/horde-jobs.md
```

### 5. Deploy to GameLift (blue/green)

Set `deploy.buildBucket` in `fabrica.yaml`. CI/Horde packages land at
`s3://<deploy.buildBucket>/builds/<version>/server.zip`.

The fleet's UDP inbound rule defaults to `0.0.0.0/0` (public — game clients
connect over the internet). For private or partner-only deployments, set
`deploy.allowedCidr` to a tighter CIDR; `promote` warns while the rule is
open. See [docs/deploy.md](docs/deploy.md).

```bash
fabrica deploy setup
fabrica deploy promote v1.0.0          # new fleet → wait ACTIVE → alias flip
fabrica deploy status
fabrica deploy rollback                # instant flip to previous fleet if needed
```

### Optional: workstations & cost

```bash
fabrica workstation create --template programmer
fabrica cost report
fabrica status --probe                 # aggregate view (VPN/in-VPC for private IPs)
fabrica destroy --all                  # full-stack teardown when you're done
```

### End-to-end pipeline (compressed)

```bash
fabrica setup --yes
fabrica ddc setup                      # optional but recommended for UE teams
fabrica horde create && fabrica ci setup
fabrica ci trigger examples/BuildGraph.sample.xml --wait
fabrica deploy setup && fabrica deploy promote v1.0.0
fabrica deploy status
```

## Commands

### Foundation

#### `fabrica doctor`

Checks your environment: Go version, AWS credentials, region, S3 state bucket, DynamoDB lock table, Perforce CIDR (runs when any `perforce.*` key is configured; perforce does not auto-resolve the VPC CIDR the way lore and horde do — port 1666 opens only to `10.0.0.0/8` unless `perforce.allowedCidr` is set), and network placement (VPC Block Public Access, plus the egress verdict for each module that sets `subnetId`; see [VPC Block Public Access](docs/ssm-private.md#vpc-block-public-access)).

#### `fabrica setup`

Creates the state backend for this account: the S3 bucket (versioning, encryption, and public-access block) and the DynamoDB lock table. Idempotent — re-running reconciles configuration and leaves existing resources in place.

Setup checks ownership before backend changes and asks for inspection when evidence is ambiguous. It preserves recorded state and local cache bytes, including on a compatible rerun.

- `fabrica setup --dry-run` — preview resource names and estimated monthly cost (~$0.15), no changes.
- `fabrica setup` — create the backend after a y/N confirmation.
- `fabrica setup --yes` — skip the prompt (CI / automation).

#### `fabrica status`

Read-only aggregate overview of every provisioned module plus the state backend: a one-line health summary, per-module status with `[OK]`/`[WARN]` indicators and resource counts, and context-aware next steps. `--json` for scripts; `--probe` adds TCP readiness checks (requires VPN / in-VPC reachability). Use `--verbose` or `FABRICA_LOG_LEVEL=debug` to enable operational diagnostics on **stderr** (normal stdout output is unaffected).

#### `fabrica drift`

Drift detection: compares recorded state (the profile's local state cache under `.fabrica/`, `.fabrica/state.json` for the default config) against live AWS resources and reports whether each resource is in sync, missing, extra (live but not in state), or has attribute mismatches. Checks the state backend (S3 bucket, DynamoDB table), EC2 instances (existence, state, instance type, AMI), security groups, IAM roles, and CodeBuild projects. Extra detection uses `ResourceClient.List` to enumerate live resources and diff against recorded state, reporting only resources Fabrica owns (the deployment’s configured `ManagedBy` identity tag — list results without tags are fetched once to resolve ownership, and unattributable results are skipped); CodeBuild projects are excluded since they have no List API. `--json` for machine-readable output.

By default `fabrica drift` is read-only. Add `--fix` to enable auto-remediation: missing managed resources (EC2 instances, security groups) are recreated from recorded state. `--fix --dry-run` shows the remediation plan without applying changes. Mismatch and Extra resources are report-only and skipped during remediation.

#### `fabrica config show`

Displays the current configuration as clean YAML, including resolved resource names.

#### `fabrica mcp`

Runs the Fabrica MCP (Model Context Protocol) server over stdio transport. Exposes read-only tools: `fabrica_version`, `fabrica_doctor`, `fabrica_status`, `fabrica_drift`, `fabrica_cost_report`, `fabrica_config_show`, plus V2 `fabrica_options` (wired `optionsSource`) and `fabrica_cost_forecast`. Reuses the same business logic as the CLI — no duplicated AWS paths. Redaction on `config_show` is unchanged. Connect an MCP client by running this command as a subprocess.

### Perforce

#### `fabrica perforce create`

Provisions a Perforce Helix Core server: creates an EC2 security group (port 1666) and launches an EC2 instance (IMDSv2 required, hop limit 1). Generates credentials to `.fabrica/perforce-credentials.yaml` (mode 0600). Stores the admin password in a per-create SSM SecureString (`/fabrica/perforce/<create-nonce>/admin-password`, never EC2 UserData). Cloud-init fetches it at boot and passes it to Helix configure. The instance role may `ssm:GetParameter` on that one parameter ARN only, and `perforce destroy` deletes the parameter before the instance. Writes state incrementally so partial failures are recoverable.

#### `fabrica perforce status`

Reads live state from AWS and TCP-probes port 1666. Transitions the module state from `provisioning` → `ready` once the server is reachable. Supports `--json` output. The probe targets the instance **private IP** — from a laptop outside the VPC the probe never succeeds and status stays `provisioning`; verify private instances via SSM or VPN/in-VPC ([docs/ssm-private.md](docs/ssm-private.md)).

#### `fabrica perforce destroy`

Terminates the EC2 instance, IAM instance profile/role, and security group in reverse order. Idempotent — already-terminated instances are skipped. The data volume is **retained** (`DeleteOnTermination=false`) so local backups survive as an orphan EBS volume; S3 exports are never deleted by destroy.

#### `fabrica perforce backup`

Creates a consistent Helix Core backup on the instance EBS volume (under `/hxdepots/fabrica-backups` by default) via SSM Run Command. Optional S3 export when `perforce.backup.s3Export` is set. Checkpoint briefly quiesces the server — prefer a quiet window. Requires a ready module and an SSM-managed instance profile (attached at `perforce create`).

```
--name           Optional short name appended to the backup id
--description    Stored in backup metadata
--no-s3          Skip S3 export even if configured
```

#### `fabrica perforce backup list`

Lists backups on the server (reads `metadata.json` over SSM). Supports `--json`.

#### `fabrica perforce backup delete`

Deletes a backup by id from the EBS volume (and S3 when metadata has `s3Uri`).

#### `fabrica perforce backup schedule`

Prints the configured backup cron (`perforce.backup.schedule`, 5 fields) plus the restore/verify runbook. Fabrica does not install cron or EventBridge — wire `fabrica perforce backup --yes` yourself. When a schedule is set, `cost report` includes a retained-backup storage line (`perforce.backup.retain`, default 7).

#### `fabrica perforce backup verify <backup-id>`

Prints the documented verify + restore path for a backup id. V1 does not open an SSM session and does not mutate state — it confirms the id shape and prints the runbook (list, inspect metadata, restore).

#### `fabrica perforce restore`

Restores Helix Core from a backup id: stops `helix-p4d`, restores checkpoint/journal artifacts, restarts. Requires `--force` when the server is ready (serving clients). Confirmation phrase: `restore perforce <account-id>`.

### Horde

> **AMI requirement:** `fabrica horde create` is AMI-first. Your AMI must be a Docker-compose-based stack (Ubuntu 22.04 + Docker CE) with MongoDB, Redis, and a **job-capable** Horde server under `/etc/horde/` — `GET /api/v1/jobs` must not return 404. Fabrica's cloud-init runs `docker compose up -d` (retried 8 × 20s on cold boot) and probes port 5000. See [docs/horde-ami.md](docs/horde-ami.md) for build instructions and bake-time verification.

#### `fabrica horde create`

Provisions an Unreal Horde build coordinator on an `m7i.2xlarge` instance using your pre-baked AMI. HTTP mode opens ports 5000 (API/UI) and 5002 (gRPC); opt-in TLS uses one configured HTTPS port for both. See [Horde TLS](docs/horde-tls.md) for the Docker runtime, operator-supplied certificate and trust requirements. Inbound traffic is restricted to `horde.allowedCidr`; when omitted, create resolves the VPC CIDR, falling back to `10.0.0.0/8`. Set an explicit CIDR for clients in other networks; do not open the Horde listeners to `0.0.0.0/0`. Generates MongoDB credentials to `.fabrica/horde-credentials.yaml` (mode 0600).

#### `fabrica horde status`

Reads live state and probes the recorded endpoint. HTTP mode uses TCP; TLS verifies the certificate and TLS-only listener report. Reports the UI/API URL and gRPC endpoint, with diagnostic probe errors in text and JSON. Requires VPN or in-VPC access to the private endpoint ([docs/ssm-private.md](docs/ssm-private.md)).

#### `fabrica horde tls render`

Generates local TLS migration files with `--output-dir`. Initializes no provider and refuses existing output files. Inspect the artifacts before installing them through SSM; see [the migration runbook](docs/horde-tls.md).

#### `fabrica horde tls adopt`

Verifies an operator-installed Docker TLS coordinator over SSM and pinned private-IP HTTPS, then records its connection under the state lock. `--dry-run` previews checks without remote verification or mutation. Adoption preserves the coordinator; legacy agent pools and CI projects require replacement.

#### `fabrica horde submit`

POSTs a job to the recorded Horde endpoint (private IP for HTTP; configured DNS identity for TLS). The job runs the stream's job template, so `horde.streamId` and `horde.templateId` in `fabrica.yaml` are required; both must exist in the coordinator's `globals.json`. See [docs/horde-jobs.md](docs/horde-jobs.md). An optional BuildGraph XML file is parsed locally to pick the target (the first `<Aggregate>`, or the first `<Node>` of the first `<Agent>`); the file is never uploaded, and Horde runs the script from the synced stream. Use `examples/BuildGraph.sample.xml` as a starting point. Options:

```
--stream ID     Horde stream to run in (overrides horde.streamId)
--template ID   Horde job template (overrides horde.templateId)
--change N      Perforce changelist to build (overrides horde.change; 0 lets Horde pick the latest)
--name NAME     Job name shown in the Horde web UI (default: the BuildGraph agent name)
--target NAME   Run this <Aggregate> or <Node> name instead of the default (warns if the name is not in the file)
--wait          Poll until the job completes. Exits non-zero when any step fails or any batch errors, the job state is not recognised, the wait times out, or polling is cancelled
--dry-run       Preview the request JSON, the target and why, and the coordinator address without submitting
```

Requires VPN or same-VPC access; no public IP is assigned in V1.

#### `fabrica horde destroy`

Permanently deletes the Horde coordinator and its AWS resources in reverse-creation order (EC2 instance, then security group). State is updated after each deletion, so a partial failure leaves a recoverable record and re-running skips resources already gone. The coordinator's root volume (MongoDB data and Horde configuration) is deleted with the instance. A coordinator created with 0.8.0 or earlier launched with that volume retained, so destroying it leaves an `available` volume tagged `FabricaModule=horde` that keeps billing: find it with `aws ec2 describe-volumes --filters Name=status,Values=available Name=tag:FabricaModule,Values=horde` and delete it once you no longer need the data. Typed-phrase confirmation; `--yes` to skip, `--dry-run` to preview.

#### `fabrica horde ami build`

Generates the files needed to build a Horde AMI. Produces an EC2 Image Builder component (`component.yaml`) and recipe (`image-builder-recipe.json`) by default, an optional Packer HCL template (`--include-packer`), and a `build-guide.md` with end-to-end instructions. No AWS calls are made — all output is written to a local directory.

Two install methods are supported:

```
--install docker   (default) Epic's official docker compose stack
--install native   .NET 8 + MongoDB 7 + Redis installed directly from apt
```

`--role agent` builds the dedicated agent AMI instead: the stock Horde Linux agent under the native agent contract, with a non-root `horde-agent.service`. It requires `--install native`, an S3 artifact (`--agent-artifact s3://…/horde-agent-linux-x64.tar.gz`), and its SHA-256 (`--agent-sha256 <64 hex>`, no default). Default AMI name: `fabrica-horde-agent-<version>`. See [docs/horde-agent-ami.md](docs/horde-agent-ami.md).

Key flags: `--horde-version`, `--base-image`, `--region`, `--output-dir`, `--include-packer`, `--role coordinator|agent`, `--agent-artifact`, `--agent-sha256`, `--dry-run`. `--region` defaults to `cloud.aws.region` (else `us-east-1`); `--base-image` defaults to the Canonical Ubuntu 22.04 SSM parameter (`ssm:/aws/service/canonical/ubuntu/server/22.04/stable/current/amd64/hvm/ebs-gp2/ami-id`). Pass an `ami-…` ID to pin.

#### `fabrica horde agents create`

Provisions a pool of Horde build agents on AWS. Creates an Auto Scaling Group with a Launch Template that launches agent instances in the configured subnet (`horde.agents.subnetId`, or the default VPC). Use a private subnet for production. The agents enroll against the existing Horde coordinator using its private IP address.

**AMI requirement:** `horde.agents.amiId` must be a **dedicated agent AMI** — not the coordinator AMI (`horde.amiId`). The agent AMI should contain only the Horde agent binary (or container), SSM agent, and Ubuntu 22.04. It must NOT include MongoDB, Redis, or the full Horde server stack. Fabrica fails `agents create` with a clear error if `horde.agents.amiId` is not set — it does not silently fall back to the coordinator AMI. See [docs/horde-agent-ami.md](docs/horde-agent-ami.md) for the build guide.

Creates five resources: agent security group (no inbound from internet), IAM role (SSM only), instance profile, launch template, and auto scaling group. CLI flags `--instance-type`, `--min-size`, `--desired-capacity`, `--max-size`, and `--volume-size` override config defaults. `horde.agents.volumeSize` (GiB) grows the root volume past the AMI's 50 GiB at launch; see [the agent AMI guide](docs/horde-agent-ami.md#root-volume-size). `--dry-run` shows the plan and cost estimate.

**Queue-based autoscaling** — add `--scaling-enabled` to provision two CloudWatch alarms and two SimpleScaling policies (one for scale-out, one for scale-in) that adjust the ASG based on a custom queue-depth metric. Configure thresholds with `--scale-out-threshold`, `--scale-in-threshold`, and `--scale-in-cooldown`. Min/max capacity act as hard bounds. Alarms are ready only after agents (or operator tooling) publish the configured metric. Fabrica does not scrape Horde. See [docs/horde-scaling.md](docs/horde-scaling.md) for details.

#### `fabrica horde agents status`

Shows agent pool status: ASG capacity (min/desired/max), launch template, instance type, agent AMI, and coordinator endpoint. `--json` for machine-readable output.

#### `fabrica horde agents schedule`

Prints `horde.agents.spot` and the weekly on/off window (`horde.agents.schedule`). Cost report applies a conservative Spot discount and duty-cycle factor. Fabrica does not install EventBridge.

#### `fabrica horde agents metrics`

Prints the CloudWatch metric name/namespace agents must publish for queue-based autoscaling (default `ASGQueueDepth` in `Fabrica/HordeAgents`). Fabrica does not scrape Horde.

#### `fabrica horde agents approve`

Lists the agents waiting for enrollment on the recorded coordinator and approves them. With no selector it only lists. Approve exact hostNames with `--host` (repeatable) or every pending agent with `--all`; `--host` and `--all` are mutually exclusive. Approval is all-or-nothing: if any requested host is not pending, or is pending more than once, nothing is approved. `--dry-run` lists and previews the selection without approving; `--yes` skips the prompt; `--json` prints the report. The command runs over SSM and prints only hostnames and counts, so enrollment keys and the Admin password never leave the coordinator. It does not take the Fabrica state lock because it changes Horde state, not Fabrica state.

#### `fabrica horde agents destroy`

Permanently deletes the agent pool and its AWS resources (ASG, launch template, IAM role/profile, security group) in reverse-creation order. The Horde coordinator is not affected. Typed-phrase confirmation; `--yes` to skip, `--dry-run` to preview.

### Lore

> **AMI requirement:** `fabrica lore create` is AMI-first. Your AMI must already contain the `loreserver` binary (and optional systemd unit). Fabrica only mounts the EBS store, writes local store config, and starts the service. See [docs/lore-ami.md](docs/lore-ami.md). Lore is a **parallel** VCS option alongside Perforce — both modules can coexist.

#### `fabrica lore create`

Provisions an Epic Lore (`loreserver`) server: security group opens TCP 41337 (gRPC), UDP 41337 (QUIC), and TCP 41339 (HTTP health); EC2 instance uses your pre-baked AMI with a gp3 data volume for local store. Connection notes go to `.fabrica/lore-credentials.yaml` (mode 0600). Default store is local/EBS and always attaches a slim SSM instance profile (no store-bucket access). `lore.allowedCidr` is resolved from the VPC CIDR when empty (fallback `10.0.0.0/8`) - on the AWS default VPC (`172.31.0.0/16`) leave it empty so in-VPC clients can reach the server. Set `lore.tls.enabled` with absolute AMI `certPath`/`keyPath` to enable TLS (certs must already be on the AMI). JWT is operator-configured. With `lore.storeBackend: s3` the create also provisions the versioned store bucket, the four DynamoDB store tables the 0.8.6 `aws` store plugin requires, and the instance role with S3 + DynamoDB permissions on top of SSM.

#### `fabrica lore status`

Reads live state and probes `GET /health_check` on port 41339. Transitions `provisioning` → `ready` when healthy. `--json` emits `loreUrl` and `loreGrpc`. Supports `--wait` / `-w`. The probe targets the instance **private IP** — `status -w` from a laptop outside the VPC is not the private path; verify private instances with SSM (or VPN/in-VPC), [docs/ssm-private.md](docs/ssm-private.md).

#### `fabrica lore destroy`

Terminates the EC2 instance, then the SSM instance profile and IAM role, then the security group. With `storeBackend: s3` the four DynamoDB store tables and the purged bucket are deleted after IAM. Idempotent. Typed-phrase confirmation; `--yes` to skip, `--dry-run` to preview.

#### `fabrica ddc ami build`

Generates a local `build-guide.md` for baking an Unreal Cloud DDC AMI (Jupiter unit, health endpoints, `fabrica.env`). No AWS calls. Record the AMI as `ddc.amiId` and copy it for edge regions. Flags: `--base-image` (default: the Canonical Ubuntu 22.04 SSM parameter), `--region` (default: `cloud.aws.region`, else `us-east-1`), `--output-dir`, `--backend zen|scylla`.

#### `fabrica lore ami build`

Generates the files needed to build a Lore AMI. Produces an EC2 Image Builder component (`component.yaml`) and recipe (`image-builder-recipe.json`) by default, an optional Packer HCL template (`--include-packer`), and a `build-guide.md` with end-to-end instructions. No AWS calls are made — all output is written to a local directory.

Key flags: `--lore-version`, `--base-image`, `--region`, `--output-dir`, `--include-packer`, `--dry-run`. `--region` defaults to `cloud.aws.region` (else `us-east-1`); `--base-image` defaults to the Canonical Ubuntu 22.04 SSM parameter (`ssm:/aws/service/canonical/ubuntu/server/22.04/stable/current/amd64/hvm/ebs-gp2/ami-id`). Pass an `ami-…` ID to pin.

### DDC

> **AMI requirement:** `fabrica ddc setup` is AMI-first. Your AMI must already contain Unreal Cloud DDC (Jupiter). Fabrica mounts the hot EBS volume, writes hybrid-storage config, and starts the service. See [docs/ddc-ami.md](docs/ddc-ami.md).
>
> **Current scope:** one home-region EC2 (co-located coordinator + edge roles) plus additional edge regions via `ddc region add`. Default backend is `zen`. Scylla is an optional single-node bootstrap path only (not production HA).

#### `fabrica ddc setup`

Provisions IAM role + instance profile, S3 blob bucket, security group, optional Scylla bootstrap EC2, and the DDC EC2 instance. Writes `.fabrica/ddc-endpoints.yaml`. Cost estimate and dry-run supported. Idempotent if already provisioned.

```
--backend    zen (default) or scylla (1-node bootstrap only — not HA)
```

#### `fabrica ddc region add REGION`

Provisions one additional DDC edge node in REGION (e.g. `eu-west-1`): a security group (public + internal API ports) and an AMI-first EC2 instance that reuses the home stack's IAM profile and shares the home blob bucket. The AMI must exist in REGION — copy the home AMI first (`aws ec2 copy-image --source-region <home> --region REGION --name ddc-edge`). Idempotent — re-running with an already-provisioned region exits cleanly. Cost estimate and dry-run supported.

```
--ami-id           AMI for this region (default: ddc.amiId; must exist in REGION)
--instance-type    EC2 instance type (default: ddc.instanceType or m7i.xlarge)
--volume-size      Hot volume size in GiB (default: ddc.volumeSize or 500)
--vpc-id           VPC in REGION (default: the region's default VPC)
--subnet-id        Subnet in REGION (default: the region's default subnet)
```

#### `fabrica ddc status`

Reads live state and probes `GET /health/ready` on the public API port. Transitions `provisioning` → `ready` when healthy. Supports `--wait` / `-w` and `--json`. The probe targets the instance **private IP** — private-only farms need SSM or VPN/in-VPC verification ([docs/ssm-private.md](docs/ssm-private.md)). Edge regions are probed live via region-scoped Cloud Control queries and optional health probes; each edge reports `ready`, `unreachable`, `stopped`, `terminated`, or `missing`. With `--json`, edge regions are listed in the `edges` array with live instance state, probe status, and private IP when available.

#### `fabrica ddc topology`

Prints the configured Scylla node/RF overlay and replication peers. `ddc.scylla.nodes>=3` documents production RF=3 cost. V1 still provisions one Scylla host; extra nodes stay operator-built. Peers are written into `fabrica.env` when `ddc.replication.enabled` is true.

#### `fabrica ddc destroy`

Deletes edge nodes first (each in its region), then home resources (instances → bucket → IAM → SG). Non-empty S3 buckets are not force-deleted. Typed-phrase confirmation; `--yes` to skip, `--dry-run` to preview.

### Workstation

> **AMI requirement:** `fabrica workstation create` is AMI-first. Your AMI must already have NICE DCV installed. Stock Ubuntu is rejected at create time. Generate bake artifacts with `fabrica workstation ami build` (see [docs/workstation-ami.md](docs/workstation-ami.md)). Fabrica only configures and starts the DCV session via cloud-init. Port 8443 (NICE DCV HTTPS) is opened inbound; restrict `workstation.allowedCidr` in `fabrica.yaml` for production, deploy in a private subnet with SSM VPC endpoints and no public IP, and never open 8443 to `0.0.0.0/0` (DCV binds every interface, so the security group is the only access control — see the private-subnet section of [docs/workstation-ami.md](docs/workstation-ami.md)). Verify private instances via SSM ([docs/ssm-private.md](docs/ssm-private.md)). Accounts that require an IAM path, a permissions boundary, or a volume request tag use `cloud.aws.iam` and `cloud.aws.volumeRequestTags` ([docs/guardrailed-accounts.md](docs/guardrailed-accounts.md)).

#### `fabrica workstation ami build`

Writes Image Builder component + recipe + build guide locally (no AWS calls). The component installs NICE DCV (Ubuntu 22.04 tarball) and fail-closed Amazon SSM Agent. `--region` defaults to `cloud.aws.region` (else `us-east-1`); `--base-image` defaults to the Canonical Ubuntu 22.04 SSM parameter. Recipes and AMI/snapshot tags carry `cloud.aws.tags`.

#### `fabrica workstation create`

Provisions a NICE DCV cloud workstation: stores the DCV session password in a per-create SSM SecureString (`/fabrica/workstation/<create-nonce>/dcv-password`, never EC2 UserData), creates an EC2 security group (port 8443), an IAM role (`AmazonSSMManagedInstanceCore`, `fabrica-ssm-output`, and `ssm:GetParameter` on that one parameter ARN only) with instance profile, and launches an EC2 instance attached to the profile. State records the parameter name (`sessionPasswordParameter`) on the security group before launch and on the instance after launch. Cloud-init reads exactly that name with `aws ssm get-parameter` and feeds it to `chpasswd` via a heredoc. The operator source of truth stays `.fabrica/workstation-credentials.yaml` (mode 0600). Terminate deletes exactly the recorded name and skips when none is recorded. After a fully successful teardown, terminate also removes the local credentials file and warns if it cannot.

On a fresh create, Fabrica deletes the DCV password parameter if prerequisite setup fails or EC2 rejects the launch for a reason other than insufficient capacity. If EC2 returns `InsufficientInstanceCapacity`, rerun `fabrica workstation create`. Fabrica verifies the recorded security group, IAM resources, and original DCV password parameter, then launches only the missing instance. You can retry with `--instance-type` or select a subnet in another availability zone within the same VPC. To abandon the attempt, run `fabrica workstation terminate`. Partial records from older versions and launches with an uncertain outcome still require cleanup before another create.

Key flags:

```
--instance-type    EC2 instance type (default: g4dn.xlarge)
--volume-size      EBS root volume size in GiB (default: 100)
--template         Preset: "artist" (g6.xlarge, 200 GiB) or "programmer" (c7i.xlarge, 100 GiB)
--mount-perforce   Install Perforce CLI and write ~/.p4config from local Fabrica state
```

When `--mount-perforce` is set, `create` reads the Perforce server's private IP from local state (requires `fabrica perforce create` to have run first) and writes `~/.p4config` on the workstation with `P4PORT` set. The developer still runs `p4 sync` manually.

#### `fabrica workstation status`

Shows the current status of the workstation: reads local state, queries the instance via Cloud Control for live details (instance type, private IP, EC2 state), and probes TCP 8443 to verify the DCV server is accepting connections. When the workstation transitions from `provisioning` to `ready` for the first time, status updates the local state file (which is what `list` and the aggregate `status` report from then on). `--wait` / `-w` polls every 15 seconds until the DCV server responds, timing out after 10 minutes. Instances reachable only from inside the VPC report "unreachable from this machine" — verify them via SSM ([docs/ssm-private.md](docs/ssm-private.md)). Supports `--json`.

#### `fabrica workstation list`

Displays provisioned workstation status and resource IDs. Supports `--json`.

#### `fabrica workstation stop`

Stops the EC2 instance to pause compute billing. Data and configuration are preserved. Supports `--dry-run`, `--yes`, `--json`.

#### `fabrica workstation start`

Starts a previously stopped workstation. Supports `--dry-run`, `--yes`, `--json`.

#### `fabrica workstation schedule`

Prints `workstation.spot` and the weekly on/off window. Cost report discounts compute (not EBS). Terminate still deletes the instance.

#### `fabrica workstation terminate`

Permanently terminates the workstation EC2 instance, IAM instance profile, IAM role, and security group, deleting the per-create DCV session-password SecureString first so a failed run cannot orphan it. Idempotent — already-terminated instances are skipped. Supports `--dry-run`, `--yes`, `--json`.

### CI

> **Orchestration over Horde:** `fabrica ci` provisions a CodeBuild project that orchestrates Horde BuildGraph jobs. CodeBuild is the conductor; Horde stays the executor. The IAM service role is created via Cloud Control; the CodeBuild project via the AWS SDK (Cloud Control does not support CodeBuild project creation).

#### `fabrica ci setup`

Provisions the CI infrastructure for this account: an IAM service role, a security group, and a CodeBuild project. Idempotent — existing resources are detected and left in place. Shows a plan + monthly cost estimate, then prompts before creating (use `--yes` to skip, `--dry-run` to preview).

By default the CodeBuild project is placed inside the account's default VPC (or the VPC/subnet from `ci.vpcId`/`ci.subnetId` in `fabrica.yaml`) so builds can reach a private-IP Horde coordinator. The CodeBuild ENI gets an IP from the VPC's subnet CIDR — ensure `horde.allowedCidr` includes that CIDR, or builds will be blocked by the Horde security group (common if your VPC is `172.31.0.0/16` but `allowedCidr` is still the default `10.0.0.0/8`). The project's security group is created by Fabrica. If no VPC can be resolved, setup still succeeds but the project runs VPC-less and cannot reach private endpoints.

#### `fabrica ci trigger <buildgraph.xml>`

Starts a build run. Parses the BuildGraph XML for the job name and target (first `<Agent>`'s first `<Node>` name), resolves the Horde coordinator's address from local state, and starts the CodeBuild project with those values as environment overrides; the build submits the job to Horde. Requires `fabrica ci setup` and a provisioned, reachable Horde coordinator. Use `--wait` to poll until the build reaches a terminal state, or `--dry-run` to preview the job, project, and Horde URL without starting a build.

If the BuildGraph has no `<Agent>`/`<Node>` elements, the command fails fast with an actionable error pointing to `examples/BuildGraph.sample.xml`.

#### `fabrica ci status`

Shows the CI infrastructure (CodeBuild project + IAM role) from local state, with `[OK]`/`[WARN]` indicators and a one-line summary. Pass `--build <id>` to also query live build status; `--json` for machine-readable output. Read-only.

#### `fabrica ci logs <build-id>`

Fetches the CloudWatch log output for a specific build.

#### `fabrica ci pipeline`

Prints the documented CodePipeline overlay. V1 does not provision a pipeline; `ci trigger` still starts CodeBuild. Enable `ci.pipeline` to include the standing cost line.

#### `fabrica ci destroy`

Tears down the CI infrastructure: deletes the CodeBuild project (via the AWS SDK), then the IAM service role (via Cloud Control). A missing project is not an error. Typed-phrase confirmation before any deletion; `--yes` to skip, `--dry-run` to preview.

**Example pipeline:**

```bash
# One-time: provision the CI infrastructure
fabrica ci setup

# Trigger a build for a BuildGraph script and watch it run
fabrica ci trigger examples/BuildGraph.sample.xml --wait

# Or fire-and-forget, then check status / logs by build ID
fabrica ci trigger examples/BuildGraph.sample.xml
fabrica ci status --build <build-id>
fabrica ci logs <build-id>
```

### Deploy

> **Orchestration over GameLift:** `fabrica deploy` rolls CI/Horde-produced server builds out to GameLift managed-EC2 fleets using alias-flip blue/green. Fabrica owns the build-to-deploy path; live runtime fleet operations (scaling, matchmaking, sessions) are outside Fabrica scope. GameLift Build/Fleet/Alias resources are created via Cloud Control; the 20–40 min fleet activation is tracked through an SDK auxiliary interface so you see live phase progress and real failure events.

#### `fabrica deploy setup`

Provisions the deploy infrastructure: an IAM role GameLift assumes to read builds from S3, and a GameLift alias used for blue/green promotion. Idempotent — existing resources are detected and left in place. Shows a plan + monthly cost estimate, then prompts before creating (`--yes` to skip, `--dry-run` to preview). Requires `deploy.buildBucket` in `fabrica.yaml`.

#### `fabrica deploy promote <build-version>`

Registers a packaged server build from S3 as a GameLift build, creates a new fleet for it, waits until the fleet is `ACTIVE` (printing phase transitions), then flips the alias to the new fleet. The previously-active fleet is retained for rollback and recorded on the new fleet as its explicit rollback target. By default the build is read from `s3://<deploy.buildBucket>/builds/<version>/server.zip` (override with `--s3-bucket`/`--s3-key`). Use `--no-wait` to start fleet creation without blocking (skips the alias flip). Re-running the same `promote <build-version>` while its build and fleet are recorded but not yet active **resumes** that pending deployment — it polls the existing fleet and flips the alias without registering a second build or creating a second fleet (this is the documented recovery after `--no-wait` and after a failure during polling or the alias flip). Recorded pending state that is ambiguous (two pending fleets, a pending fleet for another version, or a missing/duplicate build record) fails with a loud error naming the records. On fleet `ERROR` or timeout the alias is left untouched, the failure events are shown, and the error names the resume command.

#### `fabrica deploy rollback`

Flips the alias back to the fleet that served immediately before the current one. Each promote records that predecessor as the new fleet's explicit rollback target, so the target stays correct across repeated promote/rollback cycles. An instant blue/green rollback with no re-provisioning. Verifies the target fleet is still `ACTIVE` first, shows current → target, and prompts before flipping (`--yes` to skip, `--dry-run` to preview without changing anything). After a successful flip the module version is updated to the rolled-back build, so `fabrica status` reports the version that actually serves. State written by older fabrica versions has no recorded target and falls back to the most-recent retained fleet, with a warning.

#### `fabrica deploy status`

Read-only overview: the alias, the active fleet, and any retained rollback candidates, each with live GameLift fleet status (`[OK]`/`[....]`/`[FAIL]` indicators) and a one-line summary. `--json` for machine-readable output.

#### `fabrica deploy destroy`

Tears down deploy resources. By default deletes the fleets and builds but **preserves** the alias and IAM role (game backends reference the alias, which is meant to outlive individual deployments). Pass `--all` to remove the alias and role too. Typed-phrase confirmation; `--dry-run` to preview.

**Example pipeline:**

```bash
# One-time: provision the deploy infrastructure (IAM role + alias)
fabrica deploy setup

# Roll a build out to a new fleet (blue/green: waits for ACTIVE, flips alias)
fabrica deploy promote v1.2.3

# Check what's live and what you could roll back to
fabrica deploy status

# A bad build? Flip back to the previous fleet instantly
fabrica deploy rollback

# Tear down fleets/builds (keeps the alias + role for the next promote)
fabrica deploy destroy
```

### Cost

> **Offline cost visibility:** `fabrica cost` estimates monthly cost for the modules present in local state, preferring the deployed shape recorded in state (instance type, volume/fleet size) and falling back to your current `fabrica.yaml` for anything not recorded. Recorded DDC edge nodes each add a compute and a volume line at their recorded shape; edges share the home blob bucket, so the S3 line is not duplicated. Recorded workstation sizing keeps its configured Spot/schedule planning discount (an invalid schedule keeps the estimate-undiscounted naming). Fully offline — a static **us-east-1** Linux on-demand price table (2024-Q4/2025), not live Pricing or Cost Explorer. Totals can differ by region and over time. Spot/schedule factors are planning discounts only. Run `<module> status` to reconcile if state and reality have drifted.

#### `fabrica cost report`

Shows the estimated monthly cost broken down by provisioned module and resource, with a grand total and confidence level. Reads the deployed shape from local state where recorded, falling back to `fabrica.yaml` for cost inputs not yet in state. For deploy, every recorded GameLift fleet is priced by its own recorded shape — the active fleet, retained fleets kept for rollback, and pending fleets still acquiring capacity — so the total reflects the capacity actually running in the account. For workstation, recorded sizing is priced through the module's cost path, so the configured Spot/schedule planning discount is preserved. `--json` for machine-readable output.

#### `fabrica cost forecast`

Projects the current monthly estimate over a time horizon: daily burn rate, total over the horizon, and annualized cost. `--days <n>` sets the horizon (default 30). `--json` for machine-readable output.

#### `fabrica cost alerts`

Manages local budget thresholds (written to `fabrica.yaml` — no AWS Budgets resources are created) and checks the current estimate against them:

- `fabrica cost alerts list` — show configured thresholds.
- `fabrica cost alerts set <scope> <monthly> [--warn-pct N]` — upsert a threshold (`scope` is `total` or a module name; `--warn-pct` defaults to 80). Honors `--dry-run`.
- `fabrica cost alerts check` — evaluate the current estimate against thresholds and report OK/WARN/OVER. Informational (exit code stays 0). `--json` for machine-readable output.

### Ops

> **Optional observability:** `fabrica ops` writes local dashboard, log-group, and alarm hooks for Perforce, Horde, DDC, CI, and Deploy. Enable with `ops.enabled: true` in `fabrica.yaml`. Fabrica does not provision CloudWatch resources in V1 — import the export into CloudWatch or Grafana. When enabled, `cost report` includes the standing lines.

#### `fabrica ops export`

Writes `ops-export.json` (override with `--output`) listing log groups (`/fabrica/<module>`), unhealthy alarms, and metric namespaces. `--dry-run` / `--json` print the document without writing. Fails if `ops.enabled` is false.

```yaml
ops:
  enabled: true
  modules: [perforce, horde, ddc, ci, deploy]   # default: all five
  logRetentionDays: 30
```

### Other

#### `fabrica destroy --all`

Full-stack teardown: destroys every provisioned module in reverse dependency order (deploy → ci → workstation → ddc → horde → lore → perforce), then the state backend — but only if every module succeeded (a module failure preserves the backend so orphaned resources stay tracked for retry). One aggregate typed-phrase confirmation; `--yes` to skip, `--dry-run` to preview the full plan. Plain `fabrica destroy` (no `--all`) just prints usage.

**Leftovers.** Fabrica does not claim a clean account after a partial or failed destroy. Non-empty S3 buckets (DDC blobs, Lore store) are not force-deleted — empty the bucket and re-run. The state backend is different: `destroy --all` purges every version and delete marker of the state document it wrote, then deletes the bucket, but it refuses a state bucket that holds any other object and names those keys — move or delete them yourself and re-run. `destroy --all` keeps the state backend whenever any module fails so remaining managed resources stay tracked. Resources Fabrica never recorded (or dropped after a failed delete) show up as Extra on `fabrica drift`.

**AMI bakes are not Fabrica resources.** `horde ami build`, `lore ami build`, `ddc ami build`, and `workstation ami build` generate local files only (Image Builder recipes, Packer HCL, build guides) — they make no AWS calls. The Image Builder pipelines, components, recipes, infrastructure configurations, baked AMIs + snapshots, and any bake instances/volumes/SGs/IAM roles created while completing a bake are **outside `destroy --all`**: the teardown deletes only what Fabrica recorded in state and never touches unrelated Image Builder resources in the account (a silent default that did so would delete operator-owned bakes). Clean up bake leftovers yourself after a bake — the generated build guide lists what to remove: deregister the baked AMI and delete its snapshots, then delete the Image Builder pipeline / recipe / component / infrastructure configuration, then the bake instance, EBS volumes, security group, and any bake IAM roles/profiles.

**Perforce retains its data volume by design.** `perforce destroy` (and `destroy --all`) keeps the `/hxdepots` EBS volume (`DeleteOnTermination=false`) so local backups survive; S3 exports are never deleted. A successful `destroy --all` is therefore not "zero residue" when the optional Perforce path is in use — delete the volume and any S3 exports explicitly for a full purge.

#### `fabrica version`

Prints version, commit hash, Go toolchain version, and platform.

`fabrica --version` prints only the same version line, without loading
configuration or initializing the cloud provider.

#### `fabrica export`

Generates infrastructure-as-code templates from Fabrica's recorded local state and configuration. Reads the profile's local state cache under `.fabrica/` (`.fabrica/state.json` for the default config) and the config file (`fabrica.yaml` or `fabrica-<profile>.yaml`), then produces CloudFormation YAML or Terraform HCL for the resources Fabrica manages. No live AWS calls — all data comes from local state.

V2 covers all modules: state backend (S3 bucket, DynamoDB table), Horde, Perforce, Lore, DDC (home + edge regions), Workstation, CI, and Deploy.

```bash
# Export as CloudFormation YAML to stdout:
fabrica export --format cloudformation

# Export as Terraform HCL to a file:
fabrica export --format terraform --output infrastructure.tf

# Preview what would be exported (dry-run):
fabrica export --format cloudformation --dry-run
```

Key flags:

```
--format   Export format: cloudformation or terraform (required)
--output   Output file path (default: stdout)
```

UserData and credential-like fields are automatically redacted in the output.

## Configuration

```yaml
# fabrica.yaml
aws:
  account_id: "123456789012"   # auto-detected on first setup
  region: us-west-2

perforce:
  instance_type: c5.2xlarge
  ami_id: ami-xxxxxxxxxxxxxxxxx
  volume_size_gb: 500
  instanceProfile: ""           # optional — a pre-created profile name or ARN (see docs/guardrailed-accounts.md)

horde:
  instance_type: m7i.2xlarge
  ami_id: ami-xxxxxxxxxxxxxxxxx   # job-capable Docker compose AMI (MongoDB, Redis, Horde with jobs API)
  instanceProfile: ""           # optional — a pre-created profile name or ARN (see docs/guardrailed-accounts.md)
  agents:
    amiId: ami-yyyyyyyyyyyyyyyyy  # dedicated agent AMI (see docs/horde-agent-ami.md)
    instanceProfile: ""           # optional — a pre-created profile name or ARN (see docs/guardrailed-accounts.md)
    instanceType: m7i.xlarge
    minSize: 2
    desiredCapacity: 3
    maxSize: 10
    scaling:                      # optional — queue-based autoscaling
      enabled: false
      scaleOutThreshold: 5.0
      scaleInThreshold: 1.0
      scaleInCooldown: 300

lore:
  amiId: ami-xxxxxxxxxxxxxxxxx    # must contain loreserver (see docs/lore-ami.md)
  instanceType: m5.xlarge
  volumeSize: 500
  allowedCidr: ""                 # empty: resolved from the VPC CIDR at create (fallback 10.0.0.0/8)

ddc:
  amiId: ami-xxxxxxxxxxxxxxxxx    # Unreal Cloud DDC / Jupiter (see docs/ddc-ami.md)
  instanceType: m6i.xlarge
  volumeSize: 500
  backend: zen                    # or scylla (1-node bootstrap only — not HA)

ci:
  vpcId: vpc-0a1b2c3d4e5f67890   # optional — CodeBuild VPC for reaching a private-IP Horde
  subnetId: subnet-0123456789abcdef0   # optional — defaults to the account default VPC when unset

deploy:
  buildBucket: my-studio-builds   # S3 bucket where packaged server builds land
```

`cloud.aws.tags` adds your attribution tags (for example `project: my-project`) to every resource Fabrica creates, including the surfaces Cloud Control cannot tag through desired state: IAM instance profiles (tagged after create with `iam:TagInstanceProfile`), the workstation DCV session-password SSM parameter, and security-group ingress rules (tagged with `ec2:CreateTags` on the rule IDs, matched against `DescribeSecurityGroupRules` by protocol, ports, and address). The Fabrica identity tags (`ManagedBy`, `FabricaModule`, `FabricaVersion`, `FabricaCreateNonce`, `FabricaOwnershipVersion`) are owned by Fabrica: `cloud.aws.tags` entries under those key names are ignored, so tag-scoped sweeps keep their attribution.

Set `cloud.aws.identity.managedBy` to choose a deployment owner, for example `Studio-Tools` (default `fabrica`). The value is case-sensitive and must match `[A-Za-z0-9][A-Za-z0-9._-]{0,62}`; an omitted or empty value selects `fabrica`. Setup, module resources, volumes, SDK-created resources, generated Horde/Lore/workstation AMI artifacts, drift orphan detection, and IaC export use the same owner. Ordinary `cloud.aws.tags.ManagedBy` and `volumeRequestTags.ManagedBy` cannot override it.

Set `cloud.aws.identity.namePrefix` to rename the AWS resources Fabrica creates (for example `acme-perforce-sg` instead of `fabrica-perforce-sg`). The default is `fabrica`. The value is lowercase, 1 to 20 characters, letters, digits, and single hyphens, starts with a letter, and ends with a letter or digit. It must not be `sg`, `sg-*`, `xn-*`, or `sthree-*`. Invalid values fail at load with the reason. The prefix is bound in the state document: a deployment set up under one prefix refuses a different one, so restore the original value or run `fabrica destroy --all` and recreate. Before you use a non-default prefix, pin `state.bucket` and `state.table`, because the default backend names derive from the prefix; `doctor` warns when they are unpinned. `config show` and every create or setup dry run print the resolved prefix. A few in-instance identities stay fixed: the Horde `fabrica-ci` service account, the Perforce server ID, and the DDC Scylla cluster name.

Choose the owner before running `fabrica setup`. Custom ownership requires a compatible remote state bucket and lock table before module mutations. New custom backends carry `FabricaOwnershipVersion=1`; ambiguous existing backends are refused. Ownership is recorded in canonical state and remains fixed, including when its module inventory is empty. Legacy state without an owner belongs to `fabrica`. Changing the setting does not retag or migrate an existing deployment: restore its original setting, or use a separate state backend and config for a new deployment. Teardown deletes recorded resources and leaves unrelated owners alone. Match your IAM request/resource-tag conditions and manual AMI bake commands to the configured owner; examples in the bake guides use the default.

Accounts that require an IAM path and permissions boundary, or a project tag on both the instance and its root volume, set `cloud.aws.iam` and `cloud.aws.volumeRequestTags`. See [docs/guardrailed-accounts.md](docs/guardrailed-accounts.md).

Set `<module>.instanceProfile` (perforce, horde, horde.agents, lore, workstation, or ddc; a name or an instance-profile ARN) to launch under a profile the platform team pre-created. Fabrica then creates no IAM role or profile for that module and never deletes the profile. See [Pre-created instance profiles](docs/guardrailed-accounts.md#pre-created-instance-profiles).

## Architecture

```
cmd/* → internal/{config, state, cost, tags, prompt, cloud}
                                                    ↓
                                        internal/cloud/aws
```

`internal/*` packages are SDK-free pure plan layers. The `cmd/<module>` layer calls them, then executes via the AWS provider. See [AGENTS.md](AGENTS.md) for the full architecture and contribution guide.

## Contributing / Development

See [CONTRIBUTING.md](CONTRIBUTING.md) for the full workflow. Quick loop:

```bash
go test ./...                          # Windows
go test -race -coverprofile=coverage.out -covermode=atomic ./...  # Linux/macOS
golangci-lint run ./...
git config core.hooksPath .githooks    # once per clone
```

Pull requests go to `main`. Please follow the [Code of Conduct](CODE_OF_CONDUCT.md).
Report vulnerabilities via [SECURITY.md](SECURITY.md).

## License

MIT — see [LICENSE](LICENSE).
