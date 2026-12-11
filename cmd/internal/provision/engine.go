package provision

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/jpvelasco/fabrica/internal/cloud"
	"github.com/jpvelasco/fabrica/internal/instanceprofile"
	fabricastate "github.com/jpvelasco/fabrica/internal/state"
)

// capacityCode is the EC2 error code for a launch the zone cannot place.
var capacityCode = cloud.ErrInsufficientInstanceCapacity.Error()

// capacityHint is the remedy line for an instance launch that failed for lack
// of capacity, or "" for any other failure. Capacity errors are transient and
// common for GPU types, so retrying or changing the type or zone usually
// works; the plain error names none of that.
func (step CreateStep) capacityHint(err error) string {
	if step.TypeName != cloud.TypeAWSEC2Instance || !strings.Contains(err.Error(), capacityCode) {
		return ""
	}
	hint := "\n" + capacityCode + " is usually transient: retry later, choose a different instance type, or use a subnet in another availability zone."
	if step.ResumesAfterCapacityFailure && errors.Is(err, cloud.ErrInsufficientInstanceCapacity) {
		return hint
	}
	return hint + " The resources created before this step stay recorded; remove them with the module's destroy or terminate command before you create again."
}

// CreateStep describes one step in a create flow: build a desired state,
// create the resource, and persist state.
type CreateStep struct {
	// Label is the human-readable label for this step (e.g. "Security group").
	Label string
	// TypeName is the Cloud Control resource type (e.g. "AWS::EC2::SecurityGroup").
	TypeName string
	// BuildDesiredState builds the Cloud Control desired-state JSON blob.
	BuildDesiredState func() ([]byte, error)
	// ResourceIdentifier extracts the resource identifier from the created resource.
	// If nil, uses the Identifier field set by the provider.
	ResourceIdentifier func(created *cloud.Resource) string
	// Properties are optional properties to store in the module resource state.
	Properties map[string]string
	// ResumesAfterCapacityFailure means the caller handles a definite capacity
	// rejection and supplies its own recovery instructions.
	ResumesAfterCapacityFailure bool
	// ReuseExisting, when true, reuses a resource of the same type already
	// recorded for the module instead of creating it again.
	ReuseExisting bool
	// PostCreate, when non-nil, runs after a fresh resource is created (never
	// on reuse). Use for provider-side follow-ups Cloud Control cannot express,
	// e.g. tagging BlockDeviceMapping data volumes via the EC2 SDK
	// (cloud.VolumeTagger). A PostCreate failure fails the step.
	PostCreate func(ctx context.Context, identifier string) error
	// IgnoreWriteError, when true, causes writeState failures to be silently
	// ignored after this step. Defaults to false (fail on writeState error).
	IgnoreWriteError bool
	// ExternalID, when set, records a referenced (pre-created) resource without a create call.
	ExternalID string
}

// recordReferenced records a referenced (pre-created) resource and persists state.
func recordReferenced(step CreateStep, moduleName, version, status string, resources []fabricastate.ModuleResource, st *fabricastate.State, out io.Writer, writeState func(*fabricastate.State) error) ([]fabricastate.ModuleResource, error) {
	fmt.Fprintf(out, "  %s referenced (pre-created, not managed): %s\n", step.Label, step.ExternalID)
	props := map[string]string{instanceprofile.PropertyExternal: "true"}
	maps.Copy(props, step.Properties)
	resources = append(resources, fabricastate.ModuleResource{TypeName: step.TypeName, Identifier: step.ExternalID, Properties: props})
	st.UpsertModule(moduleName, version, status, resources)
	if err := writeState(st); err != nil {
		return nil, fmt.Errorf("writing state after %s: %w", step.Label, err)
	}
	return resources, nil
}

// ExecuteStep runs one create step: build desired state → create → print →
// append resource → upsert module → write state.
//
// This is the core micro-pattern repeated across all module create commands.
func ExecuteStep(
	ctx context.Context,
	step CreateStep,
	moduleName, version, status string,
	resources []fabricastate.ModuleResource,
	st *fabricastate.State,
	out io.Writer,
	createResource func(ctx context.Context, r *cloud.Resource) error,
	writeState func(*fabricastate.State) error,
) ([]fabricastate.ModuleResource, error) {
	if step.ExternalID != "" {
		return recordReferenced(step, moduleName, version, status, resources, st, out, writeState)
	}
	if step.ReuseExisting {
		if existing, ok := ExistingResource(st, moduleName, step.TypeName); ok {
			fmt.Fprintf(out, "  %s already exists — skipping: %s\n", step.Label, existing.Identifier)
			return AppendUnique(resources, existing), nil
		}
	}

	desiredState, err := step.BuildDesiredState()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", step.Label, err)
	}

	res := &cloud.Resource{
		TypeName:     step.TypeName,
		DesiredState: desiredState,
	}
	if err := createResource(ctx, res); err != nil {
		return nil, fmt.Errorf("%s: %w%s", step.Label, err, step.capacityHint(err))
	}

	identifier := res.Identifier
	if step.ResourceIdentifier != nil {
		identifier = step.ResourceIdentifier(res)
	}
	if step.PostCreate != nil {
		if err := step.PostCreate(ctx, identifier); err != nil {
			return nil, fmt.Errorf("%s: post-create: %w", step.Label, err)
		}
	}
	fmt.Fprintf(out, "  %s created: %s\n", step.Label, identifier)

	moduleRes := fabricastate.ModuleResource{
		TypeName:   step.TypeName,
		Identifier: identifier,
	}
	if step.Properties != nil {
		moduleRes.Properties = step.Properties
	}
	resources = append(resources, moduleRes)
	st.UpsertModule(moduleName, version, status, resources)
	if err := writeState(st); err != nil {
		if !step.IgnoreWriteError {
			return nil, fmt.Errorf("writing state after %s: %w", step.Label, err)
		}
	}
	return resources, nil
}
