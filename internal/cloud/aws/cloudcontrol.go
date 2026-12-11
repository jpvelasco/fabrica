package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudcontrol"
	"github.com/aws/aws-sdk-go-v2/service/cloudcontrol/types"
	fabricac "github.com/jpvelasco/fabrica/internal/cloud"
	"github.com/jpvelasco/fabrica/internal/oplog"
)

var _ fabricac.ResourceClient = (*resourceClients)(nil)

var capacityErrorCode = regexp.MustCompile(`\b` + fabricac.ErrInsufficientInstanceCapacity.Error() + `\b`)

// Create provisions a new cloud resource and blocks until the operation reaches
// a terminal state. Blocking keeps callers simple and consistent with existing
// perforce/horde create commands that immediately use r.Identifier after this call.
func (c *resourceClients) Create(ctx context.Context, r *fabricac.Resource) error {
	// Volume request tags cannot ride a Cloud Control AWS::EC2::Instance
	// create. Skip straight to RunInstances so the root volume is tagged
	// on the same request.
	if r.TypeName == fabricac.TypeAWSEC2Instance && len(c.volumeRequestTags) > 0 {
		r.DesiredState = injectFabricaTags(c.awsCfg.identity, r.TypeName, r.DesiredState, "fabrica", c.version, c.operatorTags)
		return c.createInstanceWithVolumeTags(ctx, r)
	}
	if err := c.ensureClient(ctx); err != nil {
		return err
	}

	r.DesiredState = injectFabricaTags(c.awsCfg.identity, r.TypeName, r.DesiredState, "fabrica", c.version, c.operatorTags)

	out, err := c.cc.CreateResource(ctx, &cloudcontrol.CreateResourceInput{
		TypeName:     aws.String(r.TypeName),
		DesiredState: aws.String(string(r.DesiredState)),
	})
	if err != nil {
		oplog.WithResourceAndRegion(r.TypeName, "", c.awsCfg.region).Error("cloud control create failed", "error", err)
		return c.fallbackVolumeTags(ctx, r, fmt.Errorf("creating %s: %w", r.TypeName, err))
	}

	token := aws.ToString(out.ProgressEvent.RequestToken)
	result, err := c.waiter.WaitForOutput(ctx, &cloudcontrol.GetResourceRequestStatusInput{
		RequestToken: aws.String(token),
	}, c.timeout())
	if err != nil {
		// The waiter returns an error on failure. Try to get a better message
		// from the result or by polling directly — including AlreadyExists recovery.
		ev := getProgressEvent(result)
		if ev == nil && c.cc != nil {
			statusOut, statusErr := c.cc.GetResourceRequestStatus(ctx, &cloudcontrol.GetResourceRequestStatusInput{
				RequestToken: aws.String(token),
			})
			if statusErr == nil {
				ev = statusOut.ProgressEvent
			}
		}
		if ev != nil && ev.OperationStatus == types.OperationStatusFailed {
			return c.failedInstanceCreate(ctx, r, ev)
		}
		// A waiter or polling error is a transport or watchdog failure, not a
		// Cloud Control verdict: the request may have created the instance.
		// Returning it to the operator (who re-runs; the re-run's adoption or
		// leftover check surfaces any surviving instance before a launch) is
		// safer than a retry that could launch a second one.
		return fmt.Errorf("waiting for %s creation: %w", r.TypeName, err)
	}

	if result.ProgressEvent.OperationStatus == types.OperationStatusFailed {
		return c.failedInstanceCreate(ctx, r, result.ProgressEvent)
	}

	r.Identifier = aws.ToString(result.ProgressEvent.Identifier)
	if r.Identifier != "" {
		if err := c.tagPostCreateResources(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// tagPostCreateResources tags resources whose Cloud Control create schema
// cannot carry tags: IAM instance profiles (no Tags property) and security
// group ingress rules (inline on the group, or standalone). The tag set is
// taken from the final desired state — the exact set stamped at create — so
// rules and profiles carry the same identity and operator tags as their
// parent resources. Re-runs are safe: the AlreadyExists recovery path
// re-enters this hook, and both tag APIs are additive.
func (c *resourceClients) tagPostCreateResources(ctx context.Context, r *fabricac.Resource) error {
	switch r.TypeName {
	case fabricac.TypeAWSIAMInstanceProfile:
		if c.iam == nil {
			return nil
		}
		return c.iam.TagInstanceProfile(ctx, r.Identifier, postCreateTags(c.awsCfg.identity, r.DesiredState, c.version, c.operatorTags))
	case fabricac.TypeAWSEC2SecurityGroup, fabricac.TypeAWSEC2SecurityGroupIngress:
		if c.instances == nil {
			return nil
		}
		var doc map[string]any
		if err := json.Unmarshal(r.DesiredState, &doc); err != nil {
			return nil
		}
		var specs []sgRuleSpec
		var groupID string
		if r.TypeName == fabricac.TypeAWSEC2SecurityGroup {
			specs = sgIngressSpecs(doc)
			groupID = r.Identifier
		} else {
			specs = []sgRuleSpec{sgRuleSpecFromDoc(doc)}
			groupID = docString(doc, "GroupId")
			if groupID == "" {
				oplog.WithResourceAndRegion(r.TypeName, r.Identifier, c.awsCfg.region).Warn(
					"security group ingress carries no GroupId; skipping rule tagging",
				)
				return nil
			}
		}
		if len(specs) == 0 {
			return nil
		}
		n, err := c.instances.TagSecurityGroupRules(ctx, groupID, specs, postCreateTags(c.awsCfg.identity, r.DesiredState, c.version, c.operatorTags))
		if err != nil {
			return err
		}
		if n == 0 {
			oplog.WithResourceAndRegion(r.TypeName, r.Identifier, c.awsCfg.region).Warn(
				"no live security group rule matched the desired state; skipping rule tagging",
				"group", groupID,
			)
		}
	}
	return nil
}

// createAsync fires CreateResource and returns once the resource Identifier is
// known, WITHOUT waiting for the resource to stabilize. Used for GameLift fleets,
// whose activation (20–40 min) the blocking Create() waiter cannot surface.
func (c *resourceClients) createAsync(ctx context.Context, r *fabricac.Resource) error {
	if err := c.ensureClient(ctx); err != nil {
		return err
	}
	r.DesiredState = injectFabricaTags(c.awsCfg.identity, r.TypeName, r.DesiredState, "fabrica", c.version, c.operatorTags)

	out, err := c.cc.CreateResource(ctx, &cloudcontrol.CreateResourceInput{
		TypeName:     aws.String(r.TypeName),
		DesiredState: aws.String(string(r.DesiredState)),
	})
	if err != nil {
		return fmt.Errorf("creating %s: %w", r.TypeName, err)
	}
	if id := aws.ToString(out.ProgressEvent.Identifier); id != "" {
		r.Identifier = id
		return nil
	}
	return c.pollForIdentifier(ctx, r, aws.ToString(out.ProgressEvent.RequestToken))
}

// pollForIdentifier polls GetResourceRequestStatus until an identifier appears
// or the operation fails. Returns after 60 seconds if no identifier is found.
func (c *resourceClients) pollForIdentifier(ctx context.Context, r *fabricac.Resource, token string) error {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		id, done, err := c.pollOnce(ctx, token, r.TypeName)
		if err != nil {
			return err
		}
		if done {
			if id != "" {
				r.Identifier = id
				return nil
			}
			return fmt.Errorf("resource %s already exists but no identifier returned — check the AWS console", r.TypeName)
		}
		if id != "" {
			r.Identifier = id
			return nil
		}
		if err := sleepCtx(ctx, 2*time.Second); err != nil {
			return fmt.Errorf("waiting for %s identifier: %w", r.TypeName, err)
		}
	}
	return fmt.Errorf("timed out waiting for %s identifier (60s) — check the AWS console and retry", r.TypeName)
}

// pollOnce makes a single GetResourceRequestStatus call and classifies the result.
// Returns (identifier, done, error). Done is true when the operation has reached
// a terminal state. A non-empty identifier with done=true means success (including
// AlreadyExists recovery). An empty identifier with done=true means failure.
func (c *resourceClients) pollOnce(ctx context.Context, token, typeName string) (string, bool, error) {
	st, err := c.cc.GetResourceRequestStatus(ctx, &cloudcontrol.GetResourceRequestStatusInput{
		RequestToken: aws.String(token),
	})
	if err != nil {
		return "", false, fmt.Errorf("polling %s create request: %w", typeName, err)
	}
	ev := st.ProgressEvent
	if ev.OperationStatus == types.OperationStatusFailed {
		if ev.ErrorCode == types.HandlerErrorCodeAlreadyExists {
			return aws.ToString(ev.Identifier), true, nil
		}
		return "", true, progressEventError(typeName, ev)
	}
	return aws.ToString(ev.Identifier), false, nil
}

// Get retrieves the current state of a resource and populates r.ActualState.
func (c *resourceClients) Get(ctx context.Context, r *fabricac.Resource) error {
	if err := c.ensureClient(ctx); err != nil {
		return err
	}

	out, err := c.cc.GetResource(ctx, &cloudcontrol.GetResourceInput{
		TypeName:   aws.String(r.TypeName),
		Identifier: aws.String(r.Identifier),
	})
	if err != nil {
		if isNotFound(err) {
			oplog.WithResourceAndRegion(r.TypeName, r.Identifier, c.awsCfg.region).Debug("resource not found")
			return fabricac.ErrResourceNotFound
		}
		oplog.WithResourceAndRegion(r.TypeName, r.Identifier, c.awsCfg.region).Error("cloud control get failed", "error", err)
		return fmt.Errorf("getting %s %s: %w", r.TypeName, r.Identifier, err)
	}

	if out.ResourceDescription != nil && out.ResourceDescription.Properties != nil {
		r.ActualState = json.RawMessage(*out.ResourceDescription.Properties)
	}
	return nil
}

// Update applies a JSON patch document (r.DesiredState) to the resource and blocks
// until the operation completes. r.DesiredState must be a valid RFC 6902 patch document,
// e.g. [{"op":"replace","path":"/Foo","value":"bar"}].
func (c *resourceClients) Update(ctx context.Context, r *fabricac.Resource) error {
	if err := c.ensureClient(ctx); err != nil {
		return err
	}

	out, err := c.cc.UpdateResource(ctx, &cloudcontrol.UpdateResourceInput{
		TypeName:      aws.String(r.TypeName),
		Identifier:    aws.String(r.Identifier),
		PatchDocument: aws.String(string(r.DesiredState)),
	})
	if err != nil {
		oplog.WithResourceAndRegion(r.TypeName, r.Identifier, c.awsCfg.region).Error("cloud control update failed", "error", err)
		return fmt.Errorf("updating %s %s: %w", r.TypeName, r.Identifier, err)
	}

	token := aws.ToString(out.ProgressEvent.RequestToken)
	result, err := c.waiter.WaitForOutput(ctx, &cloudcontrol.GetResourceRequestStatusInput{
		RequestToken: aws.String(token),
	}, c.timeout())
	if err != nil {
		ev := getProgressEvent(result)
		if ev == nil && c.cc != nil {
			statusOut, statusErr := c.cc.GetResourceRequestStatus(ctx, &cloudcontrol.GetResourceRequestStatusInput{
				RequestToken: aws.String(token),
			})
			if statusErr == nil {
				ev = statusOut.ProgressEvent
			}
		}
		if ev != nil && ev.OperationStatus == types.OperationStatusFailed {
			return progressEventError(r.TypeName, ev)
		}
		return fmt.Errorf("waiting for %s update: %w", r.TypeName, err)
	}

	if result.ProgressEvent.OperationStatus == types.OperationStatusFailed {
		return progressEventError(r.TypeName, result.ProgressEvent)
	}
	return nil
}

// Delete removes a resource and blocks until the operation completes.
// Returns cloud.ErrResourceNotFound if the resource does not exist (idempotent).
func (c *resourceClients) Delete(ctx context.Context, r *fabricac.Resource) error {
	if err := c.ensureClient(ctx); err != nil {
		return err
	}

	out, err := c.cc.DeleteResource(ctx, &cloudcontrol.DeleteResourceInput{
		TypeName:   aws.String(r.TypeName),
		Identifier: aws.String(r.Identifier),
	})
	if err != nil {
		if isNotFound(err) {
			oplog.WithResourceAndRegion(r.TypeName, r.Identifier, c.awsCfg.region).Debug("resource already deleted")
			return fabricac.ErrResourceNotFound
		}
		oplog.WithResourceAndRegion(r.TypeName, r.Identifier, c.awsCfg.region).Error("cloud control delete failed", "error", err)
		return fmt.Errorf("deleting %s %s: %w", r.TypeName, r.Identifier, err)
	}

	token := aws.ToString(out.ProgressEvent.RequestToken)
	result, err := c.waiter.WaitForOutput(ctx, &cloudcontrol.GetResourceRequestStatusInput{
		RequestToken: aws.String(token),
	}, c.timeout())
	if err != nil {
		ev := getProgressEvent(result)
		if ev == nil && c.cc != nil {
			statusOut, statusErr := c.cc.GetResourceRequestStatus(ctx, &cloudcontrol.GetResourceRequestStatusInput{
				RequestToken: aws.String(token),
			})
			if statusErr == nil {
				ev = statusOut.ProgressEvent
			}
		}
		if ev != nil && ev.OperationStatus == types.OperationStatusFailed {
			if ev.ErrorCode == types.HandlerErrorCodeNotFound ||
				ev.ErrorCode == types.HandlerErrorCodeAlreadyExists {
				return fabricac.ErrResourceNotFound
			}
			return progressEventError(r.TypeName, ev)
		}
		return fmt.Errorf("waiting for %s deletion: %w", r.TypeName, err)
	}

	if result.ProgressEvent.OperationStatus == types.OperationStatusFailed {
		if result.ProgressEvent.ErrorCode == types.HandlerErrorCodeNotFound ||
			result.ProgressEvent.ErrorCode == types.HandlerErrorCodeAlreadyExists {
			return fabricac.ErrResourceNotFound
		}
		return progressEventError(r.TypeName, result.ProgressEvent)
	}
	return nil
}

// List returns all resources of the given type, paginating automatically.
func (c *resourceClients) List(ctx context.Context, typeName string) ([]fabricac.Resource, error) {
	if err := c.ensureClient(ctx); err != nil {
		return nil, err
	}

	var resources []fabricac.Resource
	var nextToken *string

	for {
		out, err := c.cc.ListResources(ctx, &cloudcontrol.ListResourcesInput{
			TypeName:  aws.String(typeName),
			NextToken: nextToken,
		})
		if err != nil {
			return nil, fmt.Errorf("listing %s: %w", typeName, err)
		}

		for _, desc := range out.ResourceDescriptions {
			r := fabricac.Resource{
				TypeName:   typeName,
				Identifier: aws.ToString(desc.Identifier),
			}
			if desc.Properties != nil {
				r.ActualState = json.RawMessage(*desc.Properties)
			}
			resources = append(resources, r)
		}

		if out.NextToken == nil {
			break
		}
		nextToken = out.NextToken
	}

	return resources, nil
}

// ensureClient lazily initialises the SDK client and waiter on first use.
// Serialized by initMu: concurrent MCP tool calls share this client and must
// not race construction. The mutex is not held during API calls.
func (c *resourceClients) ensureClient(ctx context.Context) error {
	c.initMu.Lock()
	defer c.initMu.Unlock()

	if c.cc != nil {
		return nil
	}

	loadCfg := c.loadCfg
	if loadCfg == nil {
		loadCfg = loadAWSConfig
	}
	cfg, err := loadCfg(ctx, c.awsCfg.region, c.awsCfg.profile)
	if err != nil {
		return fmt.Errorf("loading AWS config for Cloud Control: %w", err)
	}

	newClient := c.newClient
	if newClient == nil {
		newClient = func(cfg aws.Config) ccAPIClient {
			return cloudcontrol.NewFromConfig(cfg)
		}
	}
	c.cc = newClient(cfg)

	newWaiter := c.newWaiter
	if newWaiter == nil {
		newWaiter = func(cl ccAPIClient) ccWaiter {
			return cloudcontrol.NewResourceRequestSuccessWaiter(cl.(cloudcontrol.GetResourceRequestStatusAPIClient))
		}
	}
	c.waiter = newWaiter(c.cc)

	return nil
}

// getProgressEvent extracts the ProgressEvent from a waiter result, or nil.
func getProgressEvent(result *cloudcontrol.GetResourceRequestStatusOutput) *types.ProgressEvent {
	if result == nil || result.ProgressEvent == nil {
		return nil
	}
	return result.ProgressEvent
}

func (c *resourceClients) timeout() time.Duration {
	if c.waitTimeout > 0 {
		return c.waitTimeout
	}
	return defaultWaitTimeout
}

// failedInstanceCreate handles a FAILED Cloud Control progress event.
// AlreadyExists with an identifier is recovered so a previous run that created
// the resource but failed to write state can continue. Any other event that
// already names an identifier is returned unchanged: RunInstances would launch
// a second instance. AlreadyExists with an empty identifier cannot be recovered
// and does not fall back. Remaining failures fall back once, and only when the
// event is a volume-tag deny — every other deny is returned to the operator.
func (c *resourceClients) failedInstanceCreate(ctx context.Context, r *fabricac.Resource, ev *types.ProgressEvent) error {
	if ev.ErrorCode == types.HandlerErrorCodeAlreadyExists {
		id := aws.ToString(ev.Identifier)
		if id != "" {
			oplog.WithResourceAndRegion(r.TypeName, id, c.awsCfg.region).Debug("resource already exists, recovering from partial failure")
			r.Identifier = id
			return nil
		}
		return progressEventError(r.TypeName, ev)
	}
	if aws.ToString(ev.Identifier) != "" {
		return progressEventError(r.TypeName, ev)
	}
	// Only a terminal rejection without a physical identifier permits another launch.
	if r.TypeName == fabricac.TypeAWSEC2Instance && capacityErrorCode.MatchString(aws.ToString(ev.StatusMessage)) {
		return fmt.Errorf("%w: %w", fabricac.ErrInsufficientInstanceCapacity, progressEventError(r.TypeName, ev))
	}
	return c.fallbackVolumeTags(ctx, r, progressEventError(r.TypeName, ev))
}

// progressEventError builds an error from a FAILED ProgressEvent, including the
// StatusMessage when available so operators can see the provider's failure reason.
func progressEventError(typeName string, ev *types.ProgressEvent) error {
	msg := ""
	if ev.StatusMessage != nil && *ev.StatusMessage != "" {
		msg = ": " + *ev.StatusMessage
	}
	return fmt.Errorf("resource operation on %s failed (code: %s)%s", typeName, ev.ErrorCode, msg)
}

// isNotFound reports whether an SDK error represents a resource-not-found condition.
func isNotFound(err error) bool {
	var apiErr interface{ ErrorCode() string }
	if errors.As(err, &apiErr) {
		code := apiErr.ErrorCode()
		return code == string(types.HandlerErrorCodeNotFound) ||
			code == "NotFound" ||
			code == "ResourceNotFoundException"
	}
	return false
}
