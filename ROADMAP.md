# Fabrica Roadmap

This document tracks what Fabrica ships today and where it's headed next.
The `README.md` describes how to use what exists; this file tracks status and
sequencing. When they disagree, this file wins.

Last updated: 2026-11-07 (v0.6.1).

## What Fabrica Is

A single-binary Go CLI that provisions and manages game studio cloud
infrastructure on AWS — Perforce/Lore version control, Unreal Horde build
farms, Distributed DDC, CI/CD, GameLift deployment, and cloud workstations.
One YAML config, cost estimates before any write, DynamoDB-locked remote
state in S3 + DynamoDB so two engineers don't clobber each other's runs.

Sister tool to [Ludus](https://github.com/jpvelasco/ludus): Ludus orchestrates
game builds; Fabrica gives them somewhere to run.

## Design Principles

These govern every structural decision and carry across all phases.

1. **CLI-first.** Every capability ships as a Cobra command first. MCP tools wrap the same business-logic functions.
2. **Cost before write.** Every mutating operation estimates monthly cost before execution. `--dry-run` prints the bill.
3. **Idempotent operations.** State on S3 is canonical; local `.fabrica/state.json` is a cache. Re-running detects already-provisioned resources and exits cleanly.
4. **Day-2 is first-class.** `doctor`, `status`, drift detection, and cost reporting are not afterthoughts.
5. **Clear resource ownership.** Strict one-way dependency flow: `cmd/* → internal/<domain> → internal/cloud`.
6. **Reconciliation mindset.** Operations are idempotent. Partial failures leave recoverable state.

## Current Status

**Current stable: v0.9.1** (2026-12-12). Maintainers can refresh coverage on demand from `main`, including the macOS report.

v0.9.0 (2026-12-11) introduced platform-specific binary packages for npm.
Horde agents support configurable root volumes and Perforce-backed Unreal jobs.
Workstation creation can resume after an EC2 capacity rejection.

v0.8.0 (2026-11-23) added pre-created instance profiles, a resource name prefix, a VPC Block Public Access preflight, and a generated Horde agent AMI, and fixed Horde 5.8 job submission. v0.7.2 (2026-11-16) updated the AWS SDK group. v0.7.1 (2026-11-15) fixed `npm install -g fabrica-cli` on Windows under PowerShell 7. v0.7.0 (2026-11-15) added TLS-secured Horde operations, configurable deployment ownership (`cloud.aws.identity.managedBy`), safer state backend setup and persistence, and a `--version` flag. Phase 0, Phase 1, Lore (v0.3: AMI-first, S3 store backend provisioned, AMI build command, TLS on create, SSM on local store), DDC
(V1 + multi-region edge nodes with live edge probes), and Horde Agents V1 (including queue-based autoscaling) are all complete. Export V2 covers all 8
modules (state backend, Horde, Perforce, Lore, DDC, Workstation, CI, Deploy).
Ops logging (`--verbose` / `FABRICA_LOG_LEVEL`) is available. Dedicated AMI build guides are available in `docs/horde-agent-ami.md` and `docs/lore-ami.md`.

Not every "Complete" ships AWS: `ci pipeline` prints a CodePipeline plan (no CodePipeline resource is created), `* schedule` commands print windows and start/stop hints (no EventBridge or cron is installed), `spot: true` only discounts cost estimates (no Spot capacity is requested), and `cost` is offline against a static us-east-1 price table (no live Pricing or Cost Explorer).

| Module | Commands | Status |
|--------|----------|--------|
| Foundation | `doctor`, `config show`, `version` | ✅ Complete |
| `setup` | `setup` (`--dry-run`, `--yes`) | ✅ Complete — creates S3 bucket + DynamoDB table (idempotent, confirmed) |
| `perforce` | `create`, `status`, `destroy`, `backup`, `backup list`, `backup delete`, `restore` | ✅ Complete — EBS backup/restore via SSM; optional S3 export |
| `horde` | `create`, `status`, `submit`, `destroy`, `ami build` | ✅ Complete |
| `horde agents` | `create`, `status`, `destroy` | ✅ Complete (V1) — managed agent pool (ASG + Launch Template) in the configured subnet; SSM-only access, coordinator enrollment via private IP; dedicated agent AMI build guide in `docs/horde-agent-ami.md`; manual min/desired/max capacity; queue-based autoscaling (`--scaling-enabled`) with external-metric caveat |
| `lore` | `create`, `status`, `destroy`, `ami build` | ✅ Complete (v0.3) — AMI-first loreserver; S3 store backend (opt-in, provisioned — not re-verified on a known-good AMI); TLS wired on create when certs are already on the AMI (no ACM/JWT/HTTPS-health provisioning); slim SSM profile on local store; local-store private path proven; `ami build` generates Image Builder artifacts; parallel to Perforce |
| `ddc` | `setup`, `status`, `destroy`, `region add` | ✅ Complete — home-region Unreal Cloud DDC + additional edge regions; `scylla` backend provisions one Scylla host (extra nodes operator-built); no replication-peer automation (operator-managed) |
| `workstation` | `create`, `list`, `stop`, `start`, `terminate` | ✅ Complete |
| `status` (aggregate) | `status` (`--probe`, `--json`) | ✅ Complete — read-only health overview across all modules |
| `drift` | `drift` (`--json`, `--fix`) | ✅ Complete — drift detection + auto-remediation: state backend, EC2 instances (state, type, AMI), SGs, IAM roles, CodeBuild projects, Extra resource detection. `--fix` recreates Missing resources from recorded state; Mismatch/Extra report-only |
| `ci` | `setup`, `trigger`, `status`, `logs`, `pipeline`, `destroy` | ✅ Complete — CodeBuild orchestration over Horde; `pipeline` prints the documented CodePipeline path (no CodePipeline resource is created); `destroy` removes CodeBuild project + IAM role |
| `deploy` | `setup`, `promote`, `rollback`, `status`, `destroy` | ✅ Complete — GameLift blue/green deploy orchestration |
| `cost` | `report`, `forecast`, `alerts` | ✅ Complete — offline config-derived report/forecast (static us-east-1 Linux on-demand table, not live Pricing/Cost Explorer) + local budget alerts (no AWS Budgets resources) |
| `ops` | `export` | ✅ Complete (V1) — optional local dashboard/log/alarm hooks; cost lines when `ops.enabled` |
| `destroy --all` | clean teardown | ✅ Complete — tears down all modules (deploy→ci→workstation→ddc→horde→lore→perforce) then the state backend; backend deleted only on full success |
| `export` | `--format cloudformation\|terraform` | ✅ Complete (V2) — CloudFormation YAML and Terraform HCL from local state; all modules (state backend, Horde, Perforce, Lore, DDC, Workstation, CI, Deploy); secrets redacted |
| `mcp` | `mcp` | ✅ Complete — stdio MCP server (8 read-only tools) |
| Ops logging | `--verbose`, `FABRICA_LOG_LEVEL` | ✅ Complete (V1) — stdlib `log/slog` via `internal/oplog`; stderr diagnostics for state I/O, Cloud Control errors, drift --fix, destroy milestones, bootstrap failures; secrets never logged |

## Possible Future Work

- Deeper day-2 operations (shipped V1): scheduled Perforce backup runbook + verify; later: install cron/EventBridge and live SSM verify
- Lore follow-ups (shipped): S3-backed store, `lore ami build`, AMI-path TLS on create
- Lore later: JWT/CA certificate provisioning, ACM integration, HTTPS health probe
- DDC: OIDC (shipped V1 config + cloud-init env), production Scylla, replication-peer automation
- MCP server V2: destructive tools, streaming, resource management
- Optional observability (shipped V1): local `ops export` hooks + cost lines; later: provision CloudWatch dashboards/alarms
- Multi-cloud / provider extensibility (GCP/Azure against the existing `cloud.Provider` interface)
- Multi-region state, state encryption key rotation

## Architecture Decisions (Locked)

- **IaC:** AWS Cloud Control API — no Terraform, Pulumi, or external binaries
- **Module path:** `github.com/jpvelasco/fabrica`
- **Go version:** 1.26.12
- **Config:** Viper + YAML, scoped inside `internal/config` only
- **Output:** dual streams — human output via `fmt.Print*` to stdout; operational diagnostics via `internal/oplog` (stdlib `log/slog`) to stderr
- **State:** S3 bucket (`fabrica-state-<account-id>`) + DynamoDB lock table (`fabrica-state-lock`); local cache under `.fabrica/` (one file per config file, account/home-region validated on read)
- **Cost:** estimators registered by resource `TypeName`, provider-agnostic

See [`CLAUDE.md`](CLAUDE.md) for the contributor-facing architecture detail and
module-authoring guide.