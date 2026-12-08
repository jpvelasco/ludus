package deploy

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/jpvelasco/ludus/cmd/globals"
	"github.com/jpvelasco/ludus/internal/anywhere"
	"github.com/jpvelasco/ludus/internal/runner"
	"github.com/jpvelasco/ludus/internal/stack"
)

func TestPrintAnywherePlan(t *testing.T) {
	tests := []struct {
		name string
		plan anywhere.Plan
		want []string
	}{
		{
			name: "explicit ip and wrapper profile",
			plan: anywhere.Plan{Region: "us-east-1", FleetName: "f", LocationName: "custom-dev", ComputeName: "ludus-box",
				IPAddress: "10.0.0.5", ServerPort: 7777, AWSProfile: "wrapper", Tags: map[string]string{"Project": "demo"}},
			want: []string{"Dry run — would deploy to Anywhere", "us-east-1", "custom-dev", "ludus-box", "10.0.0.5", "7777", "wrapper", "Project:demo"},
		},
		{
			name: "auto-detected ip and default credentials",
			plan: anywhere.Plan{FleetName: "f", LocationName: "custom-dev", ComputeName: "ludus-box"},
			want: []string{"auto-detected at deploy time", "default credential chain"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureStdout(func() { printAnywherePlan(tt.plan) })
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in:\n%s", want, out)
				}
			}
		})
	}
}

func TestPrintStackPlan(t *testing.T) {
	out := captureStdout(func() {
		printStackPlan(stack.StackPlan{
			StackName: "ludus-stack", Region: "eu-west-1", ImageURI: "img:1", FleetName: "fleet", ContainerGroupName: "grp",
			InstanceType: "c6i.large", ServerPort: 7778, ContainersPerInstance: 2,
			Parameters: []stack.PlanParameter{{Key: "ImageURI", Value: "img:1"}, {Key: "ServerPort", Value: "7778"}},
			Tags:       map[string]string{"Project": "demo"},
		})
	})
	for _, want := range []string{"Dry run — would deploy CloudFormation stack", "ludus-stack", "eu-west-1", "fleet", "grp", "c6i.large", "ImageURI=img:1", "ServerPort=7778", "Project:demo"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestRunStackDryRunPrintsPlan(t *testing.T) {
	cfg := testGameliftCfg()
	globals.SetGlobals(t, cfg, globals.WithDryRun(true))
	saveDeployFlags(t)
	stackName = "custom-stack"

	var runErr error
	out := captureStdout(func() { runErr = runStack(newCommand(), nil) })
	if runErr != nil {
		t.Fatalf("runStack() error = %v", runErr)
	}
	if !strings.Contains(out, "custom-stack") || !strings.Contains(out, "ImageURI=") {
		t.Errorf("dry run does not show the resolved stack: %s", out)
	}
}

func TestPreviewAnywhereFallsBackForOtherTargets(t *testing.T) {
	out := captureStdout(func() { previewAnywhere(&fakeTarget{}) })
	if !strings.Contains(out, "Dry run — would deploy to Anywhere") {
		t.Errorf("fallback summary missing: %s", out)
	}
}

func TestPreviewAnywherePrintsAdapterPlan(t *testing.T) {
	d := anywhere.NewDeployer(anywhere.DeployOptions{FleetName: "adapter-fleet", LocationName: "dev"}, aws.Config{}, runner.NewRunner(false, true))
	out := captureStdout(func() { previewAnywhere(anywhere.NewTargetAdapter(d)) })
	for _, want := range []string{"adapter-fleet", "custom-dev"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
