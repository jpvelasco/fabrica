package provision

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/jpvelasco/fabrica/cmd/globals"
	"github.com/jpvelasco/fabrica/internal/cloud"
	fabricastate "github.com/jpvelasco/fabrica/internal/state"
)

// CreateSpec describes the common lifecycle around a module-specific create
// plan. Plan construction, rendering, and resource creation remain owned by the
// calling command.
type CreateSpec[P any] struct {
	ModuleName      string
	Account         string
	Plan            P
	DryRun          bool
	AssumeYes       bool
	Out             io.Writer
	ExistingMessage string
	// ReadyStatuses are the recorded module statuses that count as fully
	// provisioned. A module recorded in any other status is accepted only
	// when its resource inventory covers RequiredResources.
	ReadyStatuses     []string
	RequiredResources []string
	// CleanupCommand is the module's removal command, shown in the
	// partial-module error so the operator knows how to recover.
	CleanupCommand string
	Confirm        func(string, string) bool
	ReadState      func() (*fabricastate.State, error)
	// Preflight inspects the target network before any state access. Its
	// warnings are printed by the dry-run or create path; its error blocks.
	Preflight      func(context.Context) ([]string, error)
	PrintDryRun    func(P, []string)
	PrintApplyPlan func(P)
	// PrepareResume verifies a partial inventory under the lock before confirmation.
	// A false result leaves the ordinary partial-module recovery in force.
	PrepareResume func(context.Context, *fabricastate.ModuleState, []string, P) (bool, error)
	Apply         func(context.Context, *fabricastate.State, P) error
	Runtime       globals.Runtime
	Operation     string
}

// RunCreate enforces the shared create lifecycle: the network preflight runs
// first for dry runs and creates alike, dry runs stop before state access,
// existing modules stop before confirmation, and resource creation only begins
// after confirmation succeeds. Non-dry-run paths take the account-level state
// lock so concurrent creates cannot interleave the local/remote RMW.
func RunCreate[P any](ctx context.Context, spec CreateSpec[P]) error {
	warnings, err := runPreflight(ctx, spec.Preflight)
	if err != nil {
		return err
	}
	if spec.DryRun {
		spec.PrintDryRun(spec.Plan, warnings)
		return nil
	}

	operation := spec.Operation
	if operation == "" {
		operation = spec.ModuleName + " create"
	}
	ctx, releaseLock, err := AcquireStateLock(ctx, spec.Runtime, operation)
	if err != nil {
		return err
	}
	defer releaseLock()

	st, err := spec.ReadState()
	if err != nil {
		return fmt.Errorf("reading state: %w", err)
	}
	if mod := st.GetModule(spec.ModuleName); mod != nil {
		missing := incompleteResources(spec.ReadyStatuses, spec.RequiredResources, mod)
		if len(missing) == 0 {
			fmt.Fprint(spec.Out, spec.ExistingMessage)
			return nil
		}
		resume := false
		if spec.PrepareResume != nil {
			resume, err = spec.PrepareResume(ctx, mod, missing, spec.Plan)
			if err != nil {
				return err
			}
		}
		if !resume {
			return partialModuleError(mod, missing, spec.CleanupCommand)
		}
	}

	WriteWarnings(spec.Out, warnings)
	spec.PrintApplyPlan(spec.Plan)
	if !ConfirmCreate(spec.Out, spec.ModuleName, spec.Account, spec.AssumeYes, spec.Confirm) {
		return nil
	}

	return spec.Apply(ctx, st, spec.Plan)
}

// runPreflight runs the optional network check; a nil hook checks nothing.
func runPreflight(ctx context.Context, check func(context.Context) ([]string, error)) ([]string, error) {
	if check == nil {
		return nil, nil
	}
	return check(ctx)
}

// incompleteResources reports the required resource types a recorded module
// still lacks. A module whose status is in readyStatuses counts as fully
// provisioned as-is; every other status is judged by its recorded inventory,
// because create flows keep the module in "provisioning" until the status
// command's probe flips it to ready.
func incompleteResources(readyStatuses, required []string, mod *fabricastate.ModuleState) []string {
	for _, s := range readyStatuses {
		if s == mod.Status {
			return nil
		}
	}
	return missingResourceTypes(required, recordedTypeNames(mod))
}

// recordedTypeNames returns the TypeName of each resource recorded in a
// module, in recorded order.
func recordedTypeNames(mod *fabricastate.ModuleState) []string {
	types := make([]string, len(mod.Resources))
	for i, r := range mod.Resources {
		types[i] = r.TypeName
	}
	return types
}

// missingResourceTypes reports the required types whose required count
// exceeds their recorded count. The result is sorted so error output is
// deterministic.
func missingResourceTypes(required, recorded []string) []string {
	need := make(map[string]int, len(required))
	for _, t := range required {
		need[t]++
	}
	have := make(map[string]int, len(recorded))
	for _, t := range recorded {
		have[t]++
	}
	var missing []string
	for t, n := range need {
		if have[t] < n {
			missing = append(missing, t)
		}
	}
	sort.Strings(missing)
	return missing
}

// partialModuleError builds the failure for a recorded module whose inventory
// is incomplete. It states what is recorded, what a complete module needs,
// and the command that clears the way for a clean re-create.
func partialModuleError(mod *fabricastate.ModuleState, missing []string, cleanupCommand string) error {
	recorded := make([]string, 0, len(mod.Resources))
	seen := make(map[string]bool, len(mod.Resources))
	for _, t := range recordedTypeNames(mod) {
		if !seen[t] {
			seen[t] = true
			recorded = append(recorded, t)
		}
	}
	sort.Strings(recorded)
	recordedText := "no recorded resources"
	if len(recorded) > 0 {
		recordedText = strings.Join(recorded, ", ")
	}
	return fmt.Errorf(
		"%s state is recorded with status %q and %s, but a complete %s module needs %s.\n"+
			"This is a partially provisioned module from an interrupted create; fabrica will not create on top of it.\n"+
			"Run '%s' to remove the recorded resources, then run create again.%s",
		mod.Name,
		mod.Status,
		recordedText,
		mod.Name,
		strings.Join(missing, ", "),
		cleanupCommand,
		instanceOnlyHint(missing),
	)
}

// instanceOnlyHint adds the likely cause when the instance is the only
// resource a partial module lacks: the launch failed after everything else was
// created, most often for lack of capacity, which is transient.
func instanceOnlyHint(missing []string) string {
	if len(missing) != 1 || missing[0] != cloud.TypeAWSEC2Instance {
		return ""
	}
	return "\nOnly the instance is missing. If its launch failed with " + capacityCode + ", retry after the cleanup, or choose a different instance type or a subnet in another availability zone."
}
