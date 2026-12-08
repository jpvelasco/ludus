package stack

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
)

const stackResourceType = "AWS::CloudFormation::Stack"

// isFailedTerminal reports whether a stack status is a resting state that
// means the operation did not succeed. CloudFormation will not move such a
// stack on its own, so polling past one only burns the timeout (#862).
func isFailedTerminal(status string) bool {
	return strings.HasSuffix(status, "_FAILED") || strings.HasSuffix(status, "ROLLBACK_COMPLETE")
}

// cannotUpdate reports whether UpdateStack is rejected for a stack in this
// status: the stack has to be deleted (or, for UPDATE_ROLLBACK_FAILED, have
// its rollback continued) before ludus can deploy again.
func cannotUpdate(status string) bool {
	switch status {
	case "CREATE_FAILED", "ROLLBACK_COMPLETE", "ROLLBACK_FAILED", "DELETE_FAILED", "UPDATE_ROLLBACK_FAILED":
		return true
	}
	return false
}

// stuckStackError explains how to get a stack that cannot be updated out of
// its current status.
func stuckStackError(name, status string) error {
	msg := fmt.Sprintf("stack %q is in %s and cannot be updated; delete it first with 'ludus deploy destroy --target stack' "+
		"(if the delete fails, delete it in the CloudFormation console and retain the resources that block it), then run 'ludus deploy stack' again", name, status)
	if status == "UPDATE_ROLLBACK_FAILED" {
		msg += "; alternatively, continue the update rollback in the CloudFormation console"
	}
	return errors.New(msg)
}

// firstFailure describes the earliest failed resource of the stack's most
// recent create or update, given events newest first as DescribeStackEvents
// returns them. It returns "" when no resource event carries a failure reason.
// The earliest failure is the root cause; later ones are usually the rollback
// failing to clean up after it.
func firstFailure(events []cftypes.StackEvent) string {
	var first *cftypes.StackEvent
	for i := range events {
		e := &events[i]
		if isOperationStart(e) {
			break
		}
		if isFailedResourceEvent(e) {
			first = e
		}
	}
	if first == nil {
		return ""
	}
	return fmt.Sprintf("%s (%s) %s: %s", aws.ToString(first.LogicalResourceId), aws.ToString(first.ResourceType), first.ResourceStatus, aws.ToString(first.ResourceStatusReason))
}

func isOperationStart(e *cftypes.StackEvent) bool {
	return aws.ToString(e.ResourceType) == stackResourceType &&
		(e.ResourceStatus == cftypes.ResourceStatusCreateInProgress || e.ResourceStatus == cftypes.ResourceStatusUpdateInProgress)
}

func isFailedResourceEvent(e *cftypes.StackEvent) bool {
	return aws.ToString(e.ResourceType) != stackResourceType &&
		strings.HasSuffix(string(e.ResourceStatus), "_FAILED") &&
		aws.ToString(e.ResourceStatusReason) != ""
}
