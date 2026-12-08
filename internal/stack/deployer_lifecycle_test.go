package stack

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
)

// fakeCFN scripts the CloudFormation calls the deployer makes. describe is
// given the 1-based call number; the first call is Deploy's existence check.
type fakeCFN struct {
	describe  func(call int) (*cloudformation.DescribeStacksOutput, error)
	events    []cftypes.StackEvent
	eventsErr error
	updateErr error

	describeCalls, createCalls, updateCalls int
}

func (f *fakeCFN) DescribeStacks(context.Context, *cloudformation.DescribeStacksInput, ...func(*cloudformation.Options)) (*cloudformation.DescribeStacksOutput, error) {
	f.describeCalls++
	return f.describe(f.describeCalls)
}

func (f *fakeCFN) DescribeStackEvents(context.Context, *cloudformation.DescribeStackEventsInput, ...func(*cloudformation.Options)) (*cloudformation.DescribeStackEventsOutput, error) {
	return &cloudformation.DescribeStackEventsOutput{StackEvents: f.events}, f.eventsErr
}

func (f *fakeCFN) CreateStack(context.Context, *cloudformation.CreateStackInput, ...func(*cloudformation.Options)) (*cloudformation.CreateStackOutput, error) {
	f.createCalls++
	return &cloudformation.CreateStackOutput{StackId: aws.String("stack-id")}, nil
}

func (f *fakeCFN) UpdateStack(context.Context, *cloudformation.UpdateStackInput, ...func(*cloudformation.Options)) (*cloudformation.UpdateStackOutput, error) {
	f.updateCalls++
	return &cloudformation.UpdateStackOutput{}, f.updateErr
}

func (f *fakeCFN) DeleteStack(context.Context, *cloudformation.DeleteStackInput, ...func(*cloudformation.Options)) (*cloudformation.DeleteStackOutput, error) {
	return &cloudformation.DeleteStackOutput{}, nil
}

// testCtx bounds a test so a regression back to polling a terminal stack
// fails in seconds instead of waiting out the 30-minute poll timeout.
func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	return ctx
}

var errNoStack = errors.New("operation error CloudFormation: DescribeStacks, https response error StatusCode: 400, api error ValidationError: Stack with id ludus-fleet does not exist")

func stackWithStatus(status cftypes.StackStatus) (*cloudformation.DescribeStacksOutput, error) {
	return &cloudformation.DescribeStacksOutput{Stacks: []cftypes.Stack{{
		StackStatus: status,
		Outputs:     []cftypes.Output{{OutputKey: aws.String("FleetId"), OutputValue: aws.String("fleet-1")}},
	}}}, nil
}

func newTestDeployer(f *fakeCFN) (*StackDeployer, *bytes.Buffer) {
	var out bytes.Buffer
	return &StackDeployer{
		opts:         StackOptions{StackName: "ludus-fleet", FleetName: "fleet", ServerPort: 7777},
		cfnClient:    f,
		outputWriter: &out,
	}, &out
}

// A create whose rollback also fails must stop at once with the root cause
// from the stack events, not poll for CREATE_COMPLETE until the 30-minute
// timeout and blame large builds (#862).
func TestDeploy_CreateRollbackFailedStopsWithRootCause(t *testing.T) {
	f := &fakeCFN{
		describe: func(call int) (*cloudformation.DescribeStacksOutput, error) {
			if call == 1 {
				return nil, errNoStack
			}
			return stackWithStatus(cftypes.StackStatusRollbackFailed)
		},
		events: []cftypes.StackEvent{
			stackEvent("AWS::GameLift::ContainerGroupDefinition", "Group", cftypes.ResourceStatusDeleteFailed, "AccessDenied deleting the definition"),
			stackEvent("AWS::GameLift::ContainerFleet", "Fleet", cftypes.ResourceStatusCreateFailed, "not authorized to describe fleet location capacity"),
			stackEvent(stackResourceType, "ludus-fleet", cftypes.ResourceStatusCreateInProgress, "User Initiated"),
		},
	}
	d, _ := newTestDeployer(f)

	got, err := d.Deploy(testCtx(t))

	assertErrContains(t, err, "ROLLBACK_FAILED", "not authorized to describe fleet location capacity")
	if err != nil && strings.Contains(err.Error(), "timed out") {
		t.Errorf("error %q reports a timeout for a stack already in a terminal state", err)
	}
	if got == nil || got.Status != "ROLLBACK_FAILED" {
		t.Errorf("result = %+v, want status ROLLBACK_FAILED", got)
	}
	if f.describeCalls > 3 {
		t.Errorf("DescribeStacks called %d times; polling should stop at the first terminal status", f.describeCalls)
	}
}

func assertErrContains(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want one containing %q", wants)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestDeploy_UpdateRollbackFailedStops(t *testing.T) {
	f := &fakeCFN{describe: func(call int) (*cloudformation.DescribeStacksOutput, error) {
		if call == 1 {
			return stackWithStatus(cftypes.StackStatusUpdateComplete)
		}
		return stackWithStatus(cftypes.StackStatusUpdateRollbackFailed)
	}}
	d, _ := newTestDeployer(f)

	got, err := d.Deploy(testCtx(t))

	if err == nil || !strings.Contains(err.Error(), "UPDATE_ROLLBACK_FAILED") || strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Deploy() error = %v, want an immediate UPDATE_ROLLBACK_FAILED failure", err)
	}
	if got == nil || got.Status != "UPDATE_ROLLBACK_FAILED" {
		t.Errorf("result = %+v, want status UPDATE_ROLLBACK_FAILED", got)
	}
}

func TestDeploy_EventLookupFailureKeepsStackError(t *testing.T) {
	f := &fakeCFN{
		describe: func(call int) (*cloudformation.DescribeStacksOutput, error) {
			if call == 1 {
				return nil, errNoStack
			}
			return stackWithStatus(cftypes.StackStatusCreateFailed)
		},
		eventsErr: errors.New("AccessDenied: cloudformation:DescribeStackEvents"),
	}
	d, _ := newTestDeployer(f)

	_, err := d.Deploy(testCtx(t))

	if err == nil || !strings.Contains(err.Error(), "CREATE_FAILED") || strings.Contains(err.Error(), "first failed resource") {
		t.Fatalf("Deploy() error = %v, want the stack failure without event detail", err)
	}
}

// A stack CloudFormation refuses to update must be explained, not sent to
// UpdateStack to fail with a ValidationError (#862).
func TestDeploy_StuckStackIsNotUpdated(t *testing.T) {
	for _, status := range []cftypes.StackStatus{
		cftypes.StackStatusDeleteFailed,
		cftypes.StackStatusRollbackFailed,
		cftypes.StackStatusRollbackComplete,
		cftypes.StackStatusCreateFailed,
		cftypes.StackStatusUpdateRollbackFailed,
	} {
		t.Run(string(status), func(t *testing.T) {
			f := &fakeCFN{describe: func(int) (*cloudformation.DescribeStacksOutput, error) { return stackWithStatus(status) }}
			d, _ := newTestDeployer(f)

			_, err := d.Deploy(testCtx(t))

			if err == nil || !strings.Contains(err.Error(), string(status)) || !strings.Contains(err.Error(), "ludus deploy destroy --target stack") {
				t.Fatalf("Deploy() error = %v, want a delete-first explanation naming %s", err, status)
			}
			if f.updateCalls != 0 || f.createCalls != 0 {
				t.Errorf("UpdateStack/CreateStack called %d/%d times, want none", f.updateCalls, f.createCalls)
			}
		})
	}
}

func TestDeploy_UpdatesHealthyStack(t *testing.T) {
	f := &fakeCFN{describe: func(int) (*cloudformation.DescribeStacksOutput, error) {
		return stackWithStatus(cftypes.StackStatusUpdateComplete)
	}}
	d, _ := newTestDeployer(f)

	got, err := d.Deploy(testCtx(t))

	if err != nil || f.updateCalls != 1 {
		t.Fatalf("Deploy() = %v, update calls %d; want a successful update", err, f.updateCalls)
	}
	if got.Status != "UPDATE_COMPLETE" || got.FleetID != "fleet-1" {
		t.Errorf("result = %+v, want UPDATE_COMPLETE with fleet-1", got)
	}
}

func TestDeploy_CreatesMissingStack(t *testing.T) {
	f := &fakeCFN{describe: func(call int) (*cloudformation.DescribeStacksOutput, error) {
		if call == 1 {
			return nil, errNoStack
		}
		return stackWithStatus(cftypes.StackStatusCreateComplete)
	}}
	d, _ := newTestDeployer(f)

	got, err := d.Deploy(testCtx(t))

	if err != nil || f.createCalls != 1 || f.updateCalls != 0 {
		t.Fatalf("Deploy() = %v, create/update calls %d/%d; want one create", err, f.createCalls, f.updateCalls)
	}
	if got.Status != "CREATE_COMPLETE" || got.FleetID != "fleet-1" || got.StackID != "stack-id" {
		t.Errorf("result = %+v, want CREATE_COMPLETE with fleet-1", got)
	}
}

// Only a missing stack means "create": any other describe failure (denied,
// throttled, network) must surface instead of falling through to CreateStack.
func TestDeploy_DescribeFailureIsNotTreatedAsMissing(t *testing.T) {
	denied := errors.New("AccessDenied: cloudformation:DescribeStacks")
	f := &fakeCFN{describe: func(int) (*cloudformation.DescribeStacksOutput, error) { return nil, denied }}
	d, _ := newTestDeployer(f)

	_, err := d.Deploy(testCtx(t))

	if !errors.Is(err, denied) {
		t.Fatalf("Deploy() error = %v, want it to wrap %v", err, denied)
	}
	if f.createCalls != 0 || f.updateCalls != 0 {
		t.Errorf("create/update calls %d/%d, want none", f.createCalls, f.updateCalls)
	}
}

func TestDeploy_EmptyDescribeResultMeansMissing(t *testing.T) {
	f := &fakeCFN{describe: func(call int) (*cloudformation.DescribeStacksOutput, error) {
		if call == 1 {
			return &cloudformation.DescribeStacksOutput{}, nil
		}
		return stackWithStatus(cftypes.StackStatusCreateComplete)
	}}
	d, _ := newTestDeployer(f)

	if _, err := d.Deploy(testCtx(t)); err != nil || f.createCalls != 1 {
		t.Fatalf("Deploy() = %v, create calls %d; want one create", err, f.createCalls)
	}
}

func TestDeploy_NoUpdatesNeeded(t *testing.T) {
	f := &fakeCFN{
		describe: func(int) (*cloudformation.DescribeStacksOutput, error) {
			return stackWithStatus(cftypes.StackStatusCreateComplete)
		},
		updateErr: errors.New("ValidationError: No updates are to be performed."),
	}
	d, out := newTestDeployer(f)

	got, err := d.Deploy(testCtx(t))

	if err != nil || !strings.Contains(out.String(), "already up to date") || got.Status != "CREATE_COMPLETE" {
		t.Fatalf("Deploy() = %+v, %v, output %q; want the up-to-date short circuit", got, err, out)
	}
}
