package stack

import (
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestStackPlanReflectsResolvedOptions(t *testing.T) {
	d := NewStackDeployer(StackOptions{
		StackName: "ludus-stack", Region: "eu-west-1", ImageURI: "img:1", FleetName: "fleet",
		InstanceType: "c6i.large", ContainerGroupName: "grp", ServerPort: 7778,
		MaxConcurrentSessions: 0, Tags: map[string]string{"Project": "demo"},
	}, aws.Config{})
	plan := d.Plan()

	if plan.StackName != "ludus-stack" || plan.Region != "eu-west-1" || plan.FleetName != "fleet" ||
		plan.ImageURI != "img:1" || plan.ContainerGroupName != "grp" || plan.InstanceType != "c6i.large" || plan.ServerPort != 7778 {
		t.Errorf("plan lost option values: %+v", plan)
	}
	if plan.ContainersPerInstance < 1 {
		t.Errorf("ContainersPerInstance = %d; the default must resolve", plan.ContainersPerInstance)
	}
	wantParams := []PlanParameter{{"ImageURI", "img:1"}, {"ServerPort", "7778"}, {"InstanceType", "c6i.large"}}
	if !reflect.DeepEqual(plan.Parameters, wantParams) {
		t.Errorf("Parameters = %v, want %v", plan.Parameters, wantParams)
	}
	if plan.Tags["Project"] != "demo" || plan.Tags["ludus:fleet-name"] != "fleet" {
		t.Errorf("Tags = %v, want Project and ludus:fleet-name", plan.Tags)
	}
}

// The plan and the deploy call must send the same CloudFormation parameters.
func TestStackPlanParametersMatchDeployParameters(t *testing.T) {
	d := NewStackDeployer(StackOptions{ImageURI: "img:1", InstanceType: "c6i.large", ServerPort: 7777}, aws.Config{})
	var fromDeploy []PlanParameter
	for _, p := range d.templateParameters() {
		fromDeploy = append(fromDeploy, PlanParameter{aws.ToString(p.ParameterKey), aws.ToString(p.ParameterValue)})
	}
	if got := d.Plan().Parameters; !reflect.DeepEqual(got, fromDeploy) {
		t.Errorf("plan parameters %v differ from deploy parameters %v", got, fromDeploy)
	}
}
