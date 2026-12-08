package stack

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
)

func TestIsFailedTerminal(t *testing.T) {
	tests := []struct {
		status string
		want   bool
	}{
		{"CREATE_FAILED", true},
		{"ROLLBACK_FAILED", true},
		{"ROLLBACK_COMPLETE", true},
		{"DELETE_FAILED", true},
		{"UPDATE_FAILED", true},
		{"UPDATE_ROLLBACK_FAILED", true},
		{"UPDATE_ROLLBACK_COMPLETE", true},
		{"CREATE_COMPLETE", false},
		{"UPDATE_COMPLETE", false},
		{"CREATE_IN_PROGRESS", false},
		{"ROLLBACK_IN_PROGRESS", false},
		{"UPDATE_ROLLBACK_IN_PROGRESS", false},
		{"UPDATE_ROLLBACK_COMPLETE_CLEANUP_IN_PROGRESS", false},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			if got := isFailedTerminal(tt.status); got != tt.want {
				t.Errorf("isFailedTerminal(%q) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}

func TestCannotUpdate(t *testing.T) {
	tests := []struct {
		status string
		want   bool
	}{
		{"CREATE_FAILED", true},
		{"ROLLBACK_COMPLETE", true},
		{"ROLLBACK_FAILED", true},
		{"DELETE_FAILED", true},
		{"UPDATE_ROLLBACK_FAILED", true},
		{"CREATE_COMPLETE", false},
		{"UPDATE_COMPLETE", false},
		{"UPDATE_ROLLBACK_COMPLETE", false},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			if got := cannotUpdate(tt.status); got != tt.want {
				t.Errorf("cannotUpdate(%q) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}

func TestStuckStackError(t *testing.T) {
	tests := []struct {
		status string
		want   []string
		absent string
	}{
		{"DELETE_FAILED", []string{`"ludus-fleet"`, "DELETE_FAILED", "ludus deploy destroy --target stack", "retain"}, "continue the update rollback"},
		{"UPDATE_ROLLBACK_FAILED", []string{"UPDATE_ROLLBACK_FAILED", "ludus deploy destroy --target stack", "continue the update rollback"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			msg := stuckStackError("ludus-fleet", tt.status).Error()
			for _, w := range tt.want {
				if !strings.Contains(msg, w) {
					t.Errorf("message %q missing %q", msg, w)
				}
			}
			if tt.absent != "" && strings.Contains(msg, tt.absent) {
				t.Errorf("message %q should not contain %q", msg, tt.absent)
			}
		})
	}
}

func stackEvent(resourceType, id string, status cftypes.ResourceStatus, reason string) cftypes.StackEvent {
	e := cftypes.StackEvent{ResourceType: aws.String(resourceType), LogicalResourceId: aws.String(id), ResourceStatus: status}
	if reason != "" {
		e.ResourceStatusReason = aws.String(reason)
	}
	return e
}

func TestFirstFailure(t *testing.T) {
	const fleet = "AWS::GameLift::ContainerFleet"
	const group = "AWS::GameLift::ContainerGroupDefinition"
	tests := []struct {
		name   string
		events []cftypes.StackEvent // newest first, as DescribeStackEvents returns them
		want   string
	}{
		{"no events", nil, ""},
		{
			"root cause is the earliest failure, not the rollback's",
			[]cftypes.StackEvent{
				stackEvent(stackResourceType, "ludus", cftypes.ResourceStatusRollbackFailed, "The following resource(s) failed to delete: [Group]"),
				stackEvent(group, "Group", cftypes.ResourceStatusDeleteFailed, "AccessDenied deleting the definition"),
				stackEvent(fleet, "Fleet", cftypes.ResourceStatusCreateFailed, "not authorized to describe fleet location capacity"),
				stackEvent(fleet, "Fleet", cftypes.ResourceStatusCreateInProgress, ""),
				stackEvent(stackResourceType, "ludus", cftypes.ResourceStatusCreateInProgress, "User Initiated"),
			},
			"Fleet (AWS::GameLift::ContainerFleet) CREATE_FAILED: not authorized to describe fleet location capacity",
		},
		{
			"failures from an earlier operation are ignored",
			[]cftypes.StackEvent{
				stackEvent(fleet, "Fleet", cftypes.ResourceStatusUpdateFailed, "current failure"),
				stackEvent(stackResourceType, "ludus", cftypes.ResourceStatusUpdateInProgress, "User Initiated"),
				stackEvent(fleet, "Fleet", cftypes.ResourceStatusCreateFailed, "old failure"),
			},
			"Fleet (AWS::GameLift::ContainerFleet) UPDATE_FAILED: current failure",
		},
		{
			"failed event without a reason is skipped",
			[]cftypes.StackEvent{stackEvent(fleet, "Fleet", cftypes.ResourceStatusCreateFailed, "")},
			"",
		},
		{
			"stack-level failure alone is not a resource failure",
			[]cftypes.StackEvent{stackEvent(stackResourceType, "ludus", cftypes.ResourceStatusCreateFailed, "stack reason")},
			"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := firstFailure(tt.events); got != tt.want {
				t.Errorf("firstFailure() = %q, want %q", got, tt.want)
			}
		})
	}
}
