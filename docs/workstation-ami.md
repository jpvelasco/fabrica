# Workstation DCV AMI runbook

`fabrica workstation create` is **AMI-first**. A stock Ubuntu image is not a
NICE DCV AMI. Create **fails closed** if the AMI name looks like Canonical
Ubuntu 22.04 server (the Phase A E2E failure mode). Fabrica only configures a
DCV virtual session and password via cloud-init; it does not install DCV.

Generate bake artifacts (local, no AWS calls):

```
fabrica workstation ami build --output-dir workstation-ami
```

`--region` defaults to `cloud.aws.region` (else `us-east-1`). `--base-image`
defaults to the Canonical Ubuntu 22.04 SSM parameter
(`ssm:/aws/service/canonical/ubuntu/server/22.04/stable/current/amd64/hvm/ebs-gp2/ami-id`),
which Image Builder resolves at bake time. To pin a specific Ubuntu 22.04
server AMI from your target region, pass `--base-image ami-…` (find one with
`aws ec2 describe-images` and a `ubuntu/images/hvm-ssd/ubuntu-jammy-22.04-amd64-*`
filter, `State` `available`).

In guardrailed accounts (IAM writes gated on a path + boundary,
`ec2:RunInstances` gated on request tags), set `cloud.aws.iam` and
`cloud.aws.volumeRequestTags` in `fabrica.yaml` before running
`workstation create`; otherwise the role and instance steps fail. See
[guardrailed-accounts.md](guardrailed-accounts.md).

## Contract

| Requirement | Detail |
|-------------|--------|
| OS | Ubuntu 22.04 LTS (Jammy), x86_64 |
| Desktop user | `ubuntu` user present — cloud-init creates the DCV session owned by it and sets its login password. Bake with the standard Ubuntu user present; do not remove it. |
| NICE DCV | `dcv` on PATH (2023.0+ CLI surface: `create-session`, `list-sessions`, `set-config`); `dcvserver.service` enabled |
| X session | `xsetroot` (`x11-xserver-utils`), `dbus-launch` (`dbus-x11`), `xdg-user-dirs`, and a terminal emulator (`xterm`). `/etc/X11/Xsession` aborts unless it finds a session manager, a window manager, a terminal emulator, or a user `~/.xsession` / `~/.Xsession`. The bake ships `xterm` so the boot-created session has something to start. A window manager (for example `openbox`) is optional and is not installed. |
| SSM Agent | deb or snap unit enabled (fail closed, same as Lore/Horde) |
| Port | 8443 (HTTPS) opened by Fabrica at create from `workstation.allowedCidr` |

Virtual sessions do not require a GPU. Artist (`g6`) templates still want a
GPU-capable instance type; bake GPU drivers separately if you need them.

## EBS encryption

`workstation create` reads the AMI's root device (`RootDeviceName`, for
example `/dev/sda1` on Ubuntu or `/dev/xvda` on Amazon Linux) during its
AMI inspection and requests exactly that device with `Encrypted=true` on
both launch paths (Cloud Control and the direct `RunInstances` path). The
root volume is encrypted even when the AMI snapshot is not and account-level
EBS default encryption is off. Create fails closed, before any resource or
parameter is written, when the AMI reports no root device name, a name that
is not an EC2 device name, or a root that is not EBS, and when the provider
cannot inspect the AMI at all. It never falls back to a default device: an
encrypted mapping on a device that is not the root would attach an extra
volume and boot the real root unencrypted.

Fabrica sets no `KmsKeyId`, so EBS uses the account's default EBS
encryption key: the AWS managed key `aws/ebs`, unless the account default
has been changed to a customer managed key (CMK). There is no `KmsKeyId`
option today; the key in use is whatever the account default names.

**When the account default is a CMK**, the identity that launches —
directly through `RunInstances` or through Cloud Control, which makes the
EC2 calls with the caller's credentials — and the Image Builder or bake
principal need these actions on that key:

- `kms:CreateGrant`
- `kms:Decrypt`
- `kms:GenerateDataKey*`
- `kms:ReEncrypt*`

They typically also need `kms:DescribeKey`, and the grants are usually
scoped with the `kms:GrantIsForAWSResource` condition. Both sides must
allow the actions — the key policy and the principal's IAM policy (or the
permissions boundary the launch identity sits under). The symptom when a
grant is missing: the instance goes to `terminated` shortly after launch
with a client error about the KMS key state. See
[guardrailed-accounts.md](guardrailed-accounts.md#kms-permissions-for-a-cmk-default-ebs-key)
for the same list in the guardrailed-account context.

**Cross-account sharing.** An AMI whose snapshots are encrypted with the
AWS managed `aws/ebs` key cannot be shared with another account. To share
a baked AMI, either use a CMK whose key policy grants the target account,
or copy the AMI into a CMK first (`copy-image --encrypted --kms-key-id`).

The bake encrypts the AMI itself: the generated `image-builder-recipe.json`
maps the base image's root device (`--root-device`, default `/dev/sda1`,
Canonical Ubuntu's) with `"encrypted": true` (`workstation ami build`
refuses to write a recipe without it, or with a malformed device), so Image
Builder snapshots an encrypted volume. The build guide shows how to read the
base image's `RootDeviceName` first. It also covers a direct EC2 bake:
launch the bake instance with `Encrypted=true` on the root mapping, then
`create-image` with `--tag-specifications` for both `image` and `snapshot`.
We bake on an encrypted volume rather than `copy-image --encrypted` after
the bake: one AMI, one snapshot, and no unencrypted AMI left behind that
could be recorded by mistake.

Before recording a baked AMI in `workstation.amiId`, run the generated
`verify-ami.sh <image-id>`. It only reads (`ec2:DescribeImages`,
`ec2:DescribeSnapshots`) and exits 0 only when the AMI reports its root
device, that device is an encrypted EBS mapping, and every EBS snapshot is
encrypted and tagged `ManagedBy=fabrica`. So a recipe whose
`--root-device` missed the real root fails the gate. Image Builder tags the
output AMI (`amiTags`) but not its snapshots; the build guide shows the
`create-tags` loop that tags them.

Fabrica's `permissionsBoundary` setting does **not** enforce encryption.
It bounds the roles Fabrica creates, not the identity that launches the
instance. See [guardrailed-accounts.md](guardrailed-accounts.md#ebs-encryption-is-not-enforced-by-the-permissions-boundary).

## Bake with Image Builder

Guardrailed accounts: the bake needs the request-tag-gated Image Builder grant in [guardrailed-accounts.md](guardrailed-accounts.md#operator-policy-minimal-example); pass `--tags`/`--resource-tags` with `ManagedBy=fabrica` on each create.

The generated `component.yaml` is larger than the 16,000-character limit of
`create-component`'s `--data` parameter, so the component must be
registered from an S3 URI (`--uri`) instead of inlined (`--data`). The
generated `build-guide.md` shows the component registration and the
snapshot-tagging loop; the full sequence:

```bash
REGION=us-west-2
BUCKET=<your-bucket>
DIR=workstation-ami                          # workstation ami build --output-dir
INSTANCE_PROFILE=studio-imagebuilder-profile
SUBNET_ID=<private-subnet>
SG_ID=<sg-id>

# 1. Upload the component and register it from the S3 URI.
aws s3 cp "$DIR/component.yaml" "s3://$BUCKET/workstation-ami/component.yaml" --region "$REGION"
COMPONENT_ARN=$(aws imagebuilder create-component --region "$REGION" \
  --name fabrica-workstation-dcv --semantic-version 1.0.0 --platform Linux \
  --uri "s3://$BUCKET/workstation-ami/component.yaml" \
  --query componentBuildVersionArn --output text)

# 2. Point the recipe at the component.
sed -i.bak "s|REPLACE_WITH_CUSTOM_COMPONENT_ARN|$COMPONENT_ARN|" "$DIR/image-builder-recipe.json"

# 3. Create the recipe. The recipe JSON is small, so --cli-input-json with
# a local file is fine here (the 16,000-character limit applies to
# create-component's --data, not to --cli-input-json).
RECIPE_ARN=$(aws imagebuilder create-image-recipe --region "$REGION" \
  --cli-input-json "file://$DIR/image-builder-recipe.json" \
  --query imageRecipeArn --output text)

# 4. Infrastructure configuration.
INFRA_ARN=$(aws imagebuilder create-infrastructure-configuration --region "$REGION" \
  --name fabrica-workstation-imagebuilder \
  --instance-profile-name "$INSTANCE_PROFILE" \
  --instance-types m5.xlarge \
  --subnet-id "$SUBNET_ID" \
  --security-group-ids "$SG_ID" \
  --terminate-instance-on-failure \
  --resource-tags '{"ManagedBy":"fabrica","Purpose":"workstation-ami-bake"}' \
  --query infrastructureConfigurationArn --output text)

# 5. Pipeline, created DISABLED so a push cannot start a bake.
PIPELINE_ARN=$(aws imagebuilder create-image-pipeline --region "$REGION" \
  --name fabrica-workstation-imagebuilder \
  --image-recipe-arn "$RECIPE_ARN" \
  --infrastructure-configuration-arn "$INFRA_ARN" \
  --status DISABLED \
  --query imagePipelineArn --output text)

# 6. Run one execution, then poll the build version until CANCELLED/FAILED
# is ruled out (SUCCEEDED ends the poll).
BUILD_ARN=$(aws imagebuilder start-image-pipeline-execution --region "$REGION" \
  --image-pipeline-arn "$PIPELINE_ARN" \
  --query imageBuildVersionArn --output text)
aws imagebuilder get-image --region "$REGION" --image-build-version-arn "$BUILD_ARN"
```

The bake runs on `m5.xlarge` (GPU drivers are not baked; see the Contract).
After the build succeeds, run the generated `verify-ami.sh` against the new
AMI and tag its snapshots as the build guide shows. The Image Builder
resources are not Fabrica resources; delete the pipeline, infrastructure
configuration, recipe, and component afterwards.

## Private-subnet deployment

Deploy the workstation in a **private subnet with no public IP**
(`MapPublicIpOnLaunch=false`) and reach it through SSM or VPN/in-VPC.
`workstation.subnetId` in `fabrica.yaml` pins the subnet; when it is unset,
create resolves the account's default VPC, which in many accounts is public.
A private subnet with SSM VPC interface endpoints gives the instance no
internet route at all.

> **Never open port 8443 to `0.0.0.0/0`.** NICE DCV's `dcvserver` binds
> `0.0.0.0:8443` — every interface on the instance — so the security group
> is the only control in front of the desktop session. On a public subnet
> the SG is the only exposure control, and one widened rule (or an overly
> wide `workstation.allowedCidr`) puts the desktop session on the internet.
> The default `allowedCidr` is the private range `10.0.0.0/8`; set it to
> your VPN CIDR in production.

SSM registration on a private subnet needs VPC interface endpoints for the
three SSM services (no NAT in front of them):

| Endpoint service | Name |
|------------------|------|
| `com.amazonaws.<region>.ssm` | AmazonSSM |
| `com.amazonaws.<region>.ssmmessages` | AmazonSSMMessages |
| `com.amazonaws.<region>.ec2messages` | AmazonEC2Messages |

One interface endpoint per service, with a network interface in every
Availability Zone that hosts the workstation subnet, and endpoint SG
inbound TCP 443 from the VPC CIDR. `scripts/ensure-ssm-endpoints.ps1`
creates the three endpoints idempotently; full setup and verification:
[ssm-private.md](ssm-private.md). Verify through SSM (or VPN/in-VPC), not
laptop `workstation list` against a private IP.

Reach the DCV session from a laptop without a public IP through SSM port
forwarding (the operator identity needs the SSM session actions, e.g.
`ssm:StartPortForwardingSession`):

```bash
aws ssm start-port-forwarding-session \
  --target i-<instance-id> \
  --local-port 8443 --remote-port 8443
```

then connect the DCV client to `https://localhost:8443`.

## Known-good AMIs

| Date (UTC) | Region | AMI ID | Notes |
| --- | --- | --- | --- |
| 2026-09-20 | us-west-2 | TBD (deregistered) | Image Builder 1.0.1; private subnet, no public IP, SSM Online; `dcv` on PATH; `dcvserver` enabled; instance terminated. **Deregistered** — this row is the last known-good record; a live account may hold no DCV AMI. Bake a fresh one (`workstation ami build`, then Image Builder) before the next `workstation create`. |

Do not mark an AMI known-good from Image Builder success alone.

## Stale `amiId` / `subnetId` in `fabrica.yaml`

`workstation create` reads `workstation.amiId` and `workstation.subnetId`
from `fabrica.yaml`. Both can silently go stale: an AMI deregistered after a
bake, or a VPC rebuilt after a `fabrica destroy` pass. A stale `amiId` fails
fast at AMI inspection, before any resource is written; a stale `subnetId`
fails at the instance step and leaves the SG, IAM role, and instance profile
for `fabrica workstation destroy` (or `fabrica drift`) to clear.

- `workstation.amiId` points at a missing (or stock Ubuntu) image:

  ```
  inspecting workstation.amiId ami-0…: describing AMI ami-0…: … InvalidAMIID.NotFound.
  Confirm the AMI exists and is a NICE DCV image (see docs/workstation-ami.md)
  ```

  Bake a fresh AMI with `workstation ami build` (see below) and point
  `workstation.amiId` at the new ID. A stock Canonical Ubuntu AMI is
  rejected by name — it is not a DCV AMI.

- `workstation.subnetId` points at a missing subnet: the EC2 instance step
  fails at apply with `InvalidSubnetID.NotFound`. The subnet is referenced
  only by the instance create, which runs after the security group, IAM
  role, and instance profile, so a stale subnet leaves those three
  recorded in state — `fabrica workstation destroy` (or `fabrica drift`)
  clears them, then fix the subnet and re-run create. Pick a live subnet in
  the account:

  ```
  aws ec2 describe-subnets --filters Name=state,Values=available \
    --query 'Subnets[].SubnetId' --output text
  ```

  Omitting both `vpcId` and `subnetId` lets create resolve the account's
  default VPC instead of pinning one.

The local `fabrica.yaml` is not checked in; keep it in sync with the VPC
after every rebuild.

## Boot verification (session, not just HTTPS 200)

Fabrica's cloud-init targets the current DCV CLI (2023.0+ / 2025.0.x):
`dcv set-config` for the idle timeout, `dcv create-session --type virtual`
for the persistent `workstation` session, and `chpasswd` for the login
password written to `.fabrica/workstation-credentials.yaml` (user `ubuntu`).
The script **fails closed** if the `ubuntu` user is missing or the session
does not appear within 3 minutes. It also starts `dcvserver` **before**
`dcv create-session`: with the daemon stopped, `create-session` exits 0 but
the session is never persisted (verified live on DCV 2025.0.x).

The first Xdcv launch on a cold boot can exceed the session starter's
display-number read window (30s). `list-sessions` may show the session for
a few seconds before the starter tears it down. After the session first
appears, cloud-init waits 45s and checks again. If the session is gone, it
closes any leftover, removes a stale `/tmp/.X11-unix/X0` socket, and runs
`dcv create-session` again, backing off 15s then 30s, for up to three
attempts. A later launch on the same host succeeds once GLX init has warmed.
The script exits 1 if the session never appears, or if it is still gone
after the last attempt (`session was torn down after creation` is not a
successful boot).

## Session password (SSM Parameter Store)

The DCV session password is the OS password for `ubuntu`. DCV authenticates
the session against that OS password, so the instance must learn it at boot.
`workstation create` mints a unique parameter name per create —
`/fabrica/workstation/<create-nonce>/dcv-password`, a 32-hex nonce — and
writes the password to it as a Parameter Store SecureString, tagged
`ManagedBy=fabrica`. There is no shared name and no overwrite: a create
that finds an existing name fails and names the orphan. The password is
also recorded in `.fabrica/workstation-credentials.yaml` (mode `0600`) —
the operator source of truth. The file's lifecycle is tied to the instance:
`workstation create` writes it, and `workstation terminate` removes it after
a fully successful teardown (both standalone and via `destroy --all`); a file
it cannot remove is reported as a warning so the operator can delete it by
hand. The value is not placed in UserData, Cloud
Control desired state, or module state. State records the parameter name
only (`sessionPasswordParameter` on the security group before launch and on the instance after launch).

Cloud-init runs `aws ssm get-parameter --with-decryption` (installing
`awscli` when the AMI does not already have it) and feeds the value to
`chpasswd` via an unquoted heredoc, so the password never appears on a
command line. The instance role may `ssm:GetParameter` on that one
parameter ARN only. A failed or empty read exits 1 before the session is
created.

After the DCV session is created and verified, the script still truncates
the local copies (`user-data.txt`, `user-data.txt.i`, and `user-data`),
re-verifies they are empty, and then wipes `scripts/part-001` — the file
cloud-init is executing — as the very last step. The launch script that
remains readable via IMDS `/latest/user-data` and
`ec2:DescribeInstanceAttribute` contains the parameter name and region, not
the password. The script never enables `set -x`.
`Scrubbed EC2 userdata (local).` marks the point before the part-001 wipe
in `/var/log/cloud-init-output.log`.

`workstation terminate` deletes exactly the name recorded in state and
skips the deletion when nothing is recorded. Terminate deletes the password parameter first so a retry can still find its name after an interruption. A missing parameter counts as a successful deletion. Successful termination also removes the local credentials file.

On a fresh create, Fabrica deletes the SecureString if prerequisite setup fails or EC2 rejects the launch for a reason other than insufficient capacity. After a capacity rejection, Fabrica retains the original SecureString and local credentials. Run `fabrica workstation create` to retry the launch, or `fabrica workstation terminate` to clean up.

HTTPS 200 on 8443 is **not** proof the session setup ran — `dcvserver` starts
and serves even when cloud-init aborts. Verify the session over SSM (or
VPN/in-VPC) after `workstation create`:

```bash
# Session exists and is owned by the session user
aws ssm send-command --target "i-<instance-id>" --document-name AWS-RunShellScript \
  --comment verify-dcv-session \
  --parameters commands='dcv list-sessions -j'
# expect a session with session-id "workstation" and owner "ubuntu"

# Cloud-init completed
aws ssm send-command ... --parameters commands='tail -n 30 /var/log/cloud-init-output.log'
```

If the session is missing, read `/var/log/cloud-init-output.log` over SSM —
the script prints the failed step with an `ERROR:` line.
