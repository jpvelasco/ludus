package stack

import (
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"

	"github.com/jpvelasco/ludus/internal/config"
)

// PlanParameter is one CloudFormation template parameter as it would be sent.
type PlanParameter struct {
	Key, Value string
}

// StackPlan is the resolved deployment a dry run previews. It is built from
// the same values Deploy sends, with no AWS calls.
type StackPlan struct {
	StackName             string
	Region                string
	ImageURI              string
	FleetName             string
	ContainerGroupName    string
	InstanceType          string
	ServerPort            int
	ContainersPerInstance int
	Parameters            []PlanParameter
	Tags                  map[string]string
}

// Plan returns the resolved stack deployment without calling AWS.
func (d *StackDeployer) Plan() StackPlan {
	var params []PlanParameter
	for _, p := range d.templateParameters() {
		params = append(params, PlanParameter{aws.ToString(p.ParameterKey), aws.ToString(p.ParameterValue)})
	}
	return StackPlan{
		StackName:             d.opts.StackName,
		Region:                d.opts.Region,
		ImageURI:              d.opts.ImageURI,
		FleetName:             d.opts.FleetName,
		ContainerGroupName:    d.opts.ContainerGroupName,
		InstanceType:          d.opts.InstanceType,
		ServerPort:            d.opts.ServerPort,
		ContainersPerInstance: config.ResolvedMaxConcurrentSessions(d.opts.MaxConcurrentSessions),
		Parameters:            params,
		Tags:                  d.stackResourceTags(),
	}
}

// templateParameters returns the CloudFormation parameters for Deploy.
func (d *StackDeployer) templateParameters() []cftypes.Parameter {
	return []cftypes.Parameter{
		{ParameterKey: aws.String("ImageURI"), ParameterValue: aws.String(d.opts.ImageURI)},
		{ParameterKey: aws.String("ServerPort"), ParameterValue: aws.String(fmt.Sprintf("%d", d.opts.ServerPort))},
		{ParameterKey: aws.String("InstanceType"), ParameterValue: aws.String(d.opts.InstanceType)},
	}
}
