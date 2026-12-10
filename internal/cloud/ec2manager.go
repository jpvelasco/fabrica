package cloud

import (
	"context"
	"errors"
)

// ErrInsufficientInstanceCapacity marks a definitive EC2 launch rejection with no instance.
var ErrInsufficientInstanceCapacity = errors.New("InsufficientInstanceCapacity")

// EC2InstanceManager performs lifecycle operations on EC2 instances that are not
// available through the Cloud Control API (stop, start).
type EC2InstanceManager interface {
	StopInstance(ctx context.Context, instanceID string) error
	StartInstance(ctx context.Context, instanceID string) error
}
