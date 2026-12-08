package stack

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"

	"github.com/jpvelasco/ludus/internal/awsutil"
)

func (d *StackDeployer) createStack(ctx context.Context, templateBody string, params []cftypes.Parameter, stackTags []cftypes.Tag) (*StackResult, error) {
	fmt.Fprintf(d.output(), "Creating CloudFormation stack %q...\n", d.opts.StackName)

	out, err := d.cfnClient.CreateStack(ctx, &cloudformation.CreateStackInput{
		StackName:    aws.String(d.opts.StackName),
		TemplateBody: aws.String(templateBody),
		Parameters:   params,
		Tags:         stackTags,
		Capabilities: []cftypes.Capability{cftypes.CapabilityCapabilityNamedIam},
	})
	if err != nil {
		return nil, fmt.Errorf("creating stack: %w", err)
	}

	result := &StackResult{
		StackName: d.opts.StackName,
		StackID:   aws.ToString(out.StackId),
	}

	status, err := d.pollStack(ctx, "CREATE_COMPLETE")
	if err != nil {
		result.Status = status
		return result, err
	}

	result.Status = status
	result.FleetID = d.readFleetIDFromOutputs(ctx)
	return result, nil
}

func (d *StackDeployer) updateStack(ctx context.Context, templateBody string, params []cftypes.Parameter, stackTags []cftypes.Tag) (*StackResult, error) {
	fmt.Fprintf(d.output(), "Updating CloudFormation stack %q...\n", d.opts.StackName)

	_, err := d.cfnClient.UpdateStack(ctx, &cloudformation.UpdateStackInput{
		StackName:    aws.String(d.opts.StackName),
		TemplateBody: aws.String(templateBody),
		Parameters:   params,
		Tags:         stackTags,
		Capabilities: []cftypes.Capability{cftypes.CapabilityCapabilityNamedIam},
	})
	if err != nil {
		if strings.Contains(err.Error(), "No updates are to be performed") {
			fmt.Fprintln(d.output(), "Stack is already up to date.")
			status := d.readStackStatus(ctx)
			return &StackResult{
				StackName: d.opts.StackName,
				Status:    status,
				FleetID:   d.readFleetIDFromOutputs(ctx),
			}, nil
		}
		return nil, fmt.Errorf("updating stack: %w", err)
	}

	result := &StackResult{
		StackName: d.opts.StackName,
	}

	status, err := d.pollStack(ctx, "UPDATE_COMPLETE")
	if err != nil {
		result.Status = status
		return result, err
	}

	result.Status = status
	result.FleetID = d.readFleetIDFromOutputs(ctx)
	return result, nil
}

func (d *StackDeployer) deleteStack(ctx context.Context) error {
	_, err := d.cfnClient.DeleteStack(ctx, &cloudformation.DeleteStackInput{
		StackName: aws.String(d.opts.StackName),
	})
	if err == nil {
		return nil
	}
	if isStackNotFound(err) {
		fmt.Fprintln(d.output(), "Stack not found, skipping.")
		return nil
	}
	return fmt.Errorf("deleting stack: %w", err)
}

func (d *StackDeployer) waitForStackDeletion(ctx context.Context) error {
	err := awsutil.Poll(ctx, pollInterval, maxPollWait, func() (bool, error) {
		return d.pollStackDeletion(ctx)
	})
	return awsutil.WrapTimeout(err, "stack deletion")
}

func (d *StackDeployer) pollStackDeletion(ctx context.Context) (bool, error) {
	stack, err := d.describeStack(ctx)
	if err != nil {
		if isStackNotFound(err) {
			fmt.Fprintln(d.output(), "Stack deleted.")
			return true, nil
		}
		return false, fmt.Errorf("polling stack deletion: %w", err)
	}

	status := string(stack.StackStatus)
	fmt.Fprintf(d.output(), "  Stack status: %s\n", status)
	return d.stackDeletionPollResult(status, aws.ToString(stack.StackStatusReason))
}

func (d *StackDeployer) pollStack(ctx context.Context, successStatus string) (string, error) {
	var lastStatus string
	err := awsutil.Poll(ctx, pollInterval, maxPollWait, func() (bool, error) {
		status, err := d.pollStackStatus(ctx, successStatus)
		lastStatus = status
		if err != nil {
			return false, err
		}
		return status == successStatus, nil
	})
	return lastStatus, awsutil.WrapTimeout(err, "stack to reach "+successStatus)
}

// pollStackStatus reports the stack's current status and fails on any failed
// terminal one, naming the first failed resource when the events show it.
func (d *StackDeployer) pollStackStatus(ctx context.Context, successStatus string) (string, error) {
	stack, err := d.describeStack(ctx)
	if err != nil {
		return "", fmt.Errorf("polling stack status: %w", err)
	}

	status := string(stack.StackStatus)
	fmt.Fprintf(d.output(), "  Stack status: %s\n", status)
	if status != successStatus && isFailedTerminal(status) {
		msg := fmt.Sprintf("stack operation failed (%s): %s", status, aws.ToString(stack.StackStatusReason))
		if detail := d.failureDetail(ctx); detail != "" {
			msg += "; first failed resource: " + detail
		}
		return status, errors.New(msg)
	}
	return status, nil
}

// failureDetail returns the root-cause resource failure from the stack events.
// It is best effort: a denied or failed lookup yields "" so the stack status
// error still surfaces.
func (d *StackDeployer) failureDetail(ctx context.Context) string {
	out, err := d.cfnClient.DescribeStackEvents(ctx, &cloudformation.DescribeStackEventsInput{
		StackName: aws.String(d.opts.StackName),
	})
	if err != nil {
		return ""
	}
	return firstFailure(out.StackEvents)
}
