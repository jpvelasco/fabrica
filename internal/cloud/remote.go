package cloud

import (
	"context"
	"errors"
)

// ErrRemoteCommandDenied is wrapped by RemoteRunner errors caused by IAM
// denying the operator ssm:SendCommand or ssm:GetCommandInvocation, so callers
// can say "fix the permission" instead of "check the instance".
var ErrRemoteCommandDenied = errors.New("remote command denied by IAM")

// RemoteRunner runs shell commands on an EC2 instance (SSM Run Command on AWS).
// Same auxiliary-interface pattern as EC2InstanceManager and CodeBuildRunner —
// Cloud Control cannot execute remote commands.
type RemoteRunner interface {
	RunCommand(ctx context.Context, instanceID string, commands []string) (RemoteResult, error)
}

// RemoteResult is the outcome of a remote shell invocation.
type RemoteResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}
