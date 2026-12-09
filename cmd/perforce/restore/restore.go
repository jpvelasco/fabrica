// Package restore implements fabrica perforce restore.
package restore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jpvelasco/fabrica/cmd/globals"
	"github.com/jpvelasco/fabrica/cmd/internal/modstatus"
	"github.com/jpvelasco/fabrica/cmd/internal/provision"
	perforceprovisioning "github.com/jpvelasco/fabrica/cmd/perforce/internal/provisioning"
	"github.com/jpvelasco/fabrica/cmd/perforce/internal/remoteexec"
	"github.com/jpvelasco/fabrica/internal/cloud"
	"github.com/jpvelasco/fabrica/internal/credentials"
	"github.com/jpvelasco/fabrica/internal/perforce"
	"github.com/jpvelasco/fabrica/internal/prompt"
	fabricastate "github.com/jpvelasco/fabrica/internal/state"
	"github.com/spf13/cobra"
)

const (
	moduleName = "perforce"
	credFile   = ".fabrica/perforce-credentials.yaml"
	lineWidth  = 58
	p4Port     = 1666
)

// New returns the "perforce restore" subcommand.
func New(runtimeSource globals.RuntimeSource, optionsSource globals.OptionsSource, out io.Writer) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "restore <backup-id>",
		Short: "Restore Perforce from a backup",
		Long: `Restore Helix Core from a backup on the instance EBS volume.

Stops helix-p4d, restores checkpoint/journal artifacts, and restarts the service.
When the server is ready (serving clients), --force is required.

Confirmation phrase: restore perforce <account-id>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rt, err := runtimeSource()
			if err != nil {
				return err
			}
			opts := optionsSource()
			c := command{
				runtime:   rt,
				dryRun:    opts.DryRun,
				assumeYes: opts.AssumeYes,
				force:     force,
				backupID:  args[0],
				out:       out,
				confirm:   prompt.ConfirmExact,
				probeTCP:  modstatus.DefaultProbeTCP,
				waitCtx:   provision.WaitInterval,
			}
			c.readState = func() (*fabricastate.State, error) { return provision.ReadState(cmd.Context(), rt) }
			c.readCreds = func() (string, error) {
				return credentials.ReadPerforceAdminPassword(credFile)
			}
			if rt.Provider != nil {
				if rr, ok := rt.Provider.(cloud.RemoteRunner); ok {
					c.runRemote = rr.RunCommand
				}
				c.getResource = rt.Provider.Resources().Get
			}
			return c.run(cmd.Context())
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Allow restore while the server is ready (disconnects clients)")
	return cmd
}

type command struct {
	runtime   globals.Runtime
	dryRun    bool
	assumeYes bool
	force     bool
	backupID  string
	out       io.Writer
	confirm   func(string, string) bool
	probeTCP  func(string) bool
	waitCtx   func(context.Context, time.Duration) error

	readState   func() (*fabricastate.State, error)
	writeState  func(*fabricastate.State) error
	runRemote   func(ctx context.Context, instanceID string, commands []string) (cloud.RemoteResult, error)
	readCreds   func() (string, error)
	getResource func(ctx context.Context, r *cloud.Resource) error
}

func (c command) run(ctx context.Context) error {
	if err := perforce.ValidateBackupID(c.backupID); err != nil {
		return err
	}
	// A restore replaces server data from a backup, so take the shared
	// account lock before the state read; the lock is held across the
	// interactive confirm and the SSM script. Dry runs never contend.
	ctx, release, err := provision.AcquireStateLockUnlessDryRun(ctx, c.runtime, "perforce restore", c.dryRun)
	if err != nil {
		return err
	}
	defer release()
	c.writeState = provision.BindStateWriter(ctx, c.runtime, c.writeState)

	target, err := perforceprovisioning.Resolve(c.readState)
	if err != nil {
		return err
	}
	if target.Module.Status == "ready" && !c.force {
		return fmt.Errorf("Perforce is ready and may have connected clients. Re-run with --force to stop Helix Core, restore from the backup, and restart (clients will disconnect). Example: fabrica perforce restore %s --force", c.backupID)
	}

	backupRoot := c.resolveBackupRoot()
	if c.dryRun {
		return c.printDryRun(backupRoot)
	}

	if err := c.checkRemoteSupport(); err != nil {
		return err
	}

	meta, err := c.readBackupMetadata(ctx, target.Instance.Identifier, backupRoot)
	if err != nil {
		return err
	}

	c.printRestorePlan(meta)
	if cancelled := c.confirmRestore(target.State); cancelled != nil {
		return nil // user cancelled; not an error
	}

	script, err := c.buildRestoreScript(backupRoot, meta)
	if err != nil {
		return err
	}

	if err := remoteexec.RunScript(ctx, c.out, c.runRemote, target.Instance.Identifier, "restore", script); err != nil {
		return err
	}

	status, reachable := c.probeAndDetermineStatus(ctx, target.Instance.Identifier, target.Module.Status)
	if !reachable {
		fmt.Fprintln(c.out, "Warning: could not confirm Helix Core is reachable from this machine (check VPN/network).")
	}
	c.updateState(target.State, target.Module, status)

	fmt.Fprintln(c.out)
	fmt.Fprintf(c.out, "Restore complete from %s\n", c.backupID)
	fmt.Fprintln(c.out, "Next: fabrica perforce status")
	return nil
}

func (c command) resolveBackupRoot() string {
	cfg := c.runtime.Config.Perforce.Backup
	return perforce.ResolveBackupPath(cfg.Path)
}

func (c command) printDryRun(backupRoot string) error {
	fmt.Fprintln(c.out, "Perforce restore (dry run)")
	fmt.Fprintln(c.out, strings.Repeat("-", lineWidth))
	fmt.Fprintf(c.out, "  Backup ID: %s\n", c.backupID)
	src, err := perforce.BackupDir(backupRoot, c.backupID)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "  Source:    %s\n", src)
	fmt.Fprintln(c.out, "  Steps:     stop helix-p4d → restore checkpoint → start helix-p4d")
	fmt.Fprintln(c.out, "Run without --dry-run to proceed.")
	return nil
}

func (c command) checkRemoteSupport() error {
	if c.runRemote == nil {
		return fmt.Errorf("provider does not support remote commands (SSM)")
	}
	return nil
}

func (c command) readBackupMetadata(ctx context.Context, instanceID string, backupRoot string) (perforce.BackupMeta, error) {
	metaScript, err := perforce.GenerateReadMetaScript(backupRoot, c.backupID)
	if err != nil {
		return perforce.BackupMeta{}, err
	}
	metaRes, err := c.runRemote(ctx, instanceID, []string{metaScript})
	if err != nil {
		return perforce.BackupMeta{}, fmt.Errorf("reading backup metadata: %w — verify backup id with 'fabrica perforce backup list'", err)
	}
	meta, err := perforce.ParseBackupMeta([]byte(strings.TrimSpace(metaRes.Stdout)))
	if err != nil {
		return perforce.BackupMeta{}, err
	}
	if meta.ID != c.backupID {
		return perforce.BackupMeta{}, fmt.Errorf("metadata id %q does not match backup id %q — the metadata file is corrupt or was modified; run 'fabrica perforce backup list' to inspect", meta.ID, c.backupID)
	}
	if meta.Status != perforce.BackupStatusComplete {
		return perforce.BackupMeta{}, fmt.Errorf("backup %s status is %q; only complete backups can be restored", c.backupID, meta.Status)
	}
	return meta, nil
}

func (c command) printRestorePlan(meta perforce.BackupMeta) {
	fmt.Fprintln(c.out, "Perforce restore")
	fmt.Fprintln(c.out, strings.Repeat("-", lineWidth))
	fmt.Fprintf(c.out, "  Backup ID:   %s\n", meta.ID)
	fmt.Fprintf(c.out, "  Created:     %s\n", meta.CreatedAt)
	fmt.Fprintf(c.out, "  Helix:       %s\n", meta.HelixVersion)
	fmt.Fprintf(c.out, "  Size bytes:  %d\n", meta.SizeBytes)
	fmt.Fprintln(c.out)
	fmt.Fprintln(c.out, "IRREVERSIBLE: This stops Helix Core and replaces server data from the backup.")
}

func (c command) confirmRestore(st *fabricastate.State) error {
	if c.assumeYes {
		return nil
	}
	account := ""
	if c.runtime.Config != nil {
		account = c.runtime.Config.Cloud.AWS.AccountID
	}
	if account == "" {
		account = st.Account
	}
	phrase := fmt.Sprintf("restore perforce %s", account)
	fmt.Fprintln(c.out)
	fmt.Fprintln(c.out, "Type this exact phrase to continue:")
	fmt.Fprintf(c.out, "  %s\n", phrase)
	if !c.confirm("Enter confirmation phrase", phrase) {
		fmt.Fprintln(c.out, "Cancelled. No remote commands were run.")
		return fmt.Errorf("cancelled by user")
	}
	return nil
}

func (c command) buildRestoreScript(backupRoot string, meta perforce.BackupMeta) (string, error) {
	adminPass, err := c.readCreds()
	if err != nil {
		return "", err
	}
	return perforce.GenerateRestoreScript(perforce.RestoreScriptConfig{
		BackupID:      c.backupID,
		BackupRoot:    backupRoot,
		ServerRoot:    meta.ServerRoot,
		AdminPassword: adminPass,
	})
}

func (c command) probeAndDetermineStatus(ctx context.Context, instanceID string, currentStatus string) (string, bool) {
	if c.getResource == nil || c.probeTCP == nil {
		return currentStatus, false
	}
	r := &cloud.Resource{TypeName: "AWS::EC2::Instance", Identifier: instanceID}
	if err := c.getResource(ctx, r); err != nil || len(r.ActualState) == 0 {
		return currentStatus, false
	}
	var actual struct {
		PrivateIPAddress string `json:"PrivateIpAddress"`
	}
	if err := json.Unmarshal(r.ActualState, &actual); err != nil || actual.PrivateIPAddress == "" {
		return currentStatus, false
	}

	// Give the freshly restarted server a moment before the first probe. A
	// cancelled wait reports unreachable rather than probing on a dead context.
	if err := c.waitCtx(ctx, 2*time.Second); err != nil {
		return currentStatus, false
	}
	if c.probeTCP(fmt.Sprintf("%s:%d", actual.PrivateIPAddress, p4Port)) {
		return "ready", true
	}
	return currentStatus, false
}

func (c command) updateState(st *fabricastate.State, m *fabricastate.ModuleState, status string) {
	st.UpsertModule(moduleName, m.Version, status, m.Resources)
	st.AddOp(moduleName, "restore", 1)
	if err := c.writeState(st); err != nil {
		fmt.Fprintf(c.out, "Warning: could not update local state: %v\n", err)
	}
}
