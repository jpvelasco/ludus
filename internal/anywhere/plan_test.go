package anywhere

import (
	"os"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/jpvelasco/ludus/internal/runner"
)

func TestDeployerPlan(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		host = "ludus-dev"
	}
	tests := []struct {
		name string
		opts DeployOptions
		want Plan
	}{
		{
			name: "location is normalized and compute named after the host",
			opts: DeployOptions{Region: "us-east-1", FleetName: "f", LocationName: "dev", IPAddress: "10.0.0.5", ServerPort: 7777, AWSProfile: "wrapper"},
			want: Plan{Region: "us-east-1", FleetName: "f", LocationName: "custom-dev", ComputeName: "ludus-" + host, IPAddress: "10.0.0.5", ServerPort: 7777, AWSProfile: "wrapper"},
		},
		{
			name: "already-prefixed location and unset IP",
			opts: DeployOptions{FleetName: "f", LocationName: "custom-lab"},
			want: Plan{FleetName: "f", LocationName: "custom-lab", ComputeName: "ludus-" + host},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NewDeployer(tt.opts, aws.Config{}, runner.NewRunner(false, true)).Plan()
			if got.Tags["ludus:target"] != "anywhere" || got.Tags["ludus:fleet-name"] != tt.opts.FleetName {
				t.Errorf("Tags = %v, want ludus:target and ludus:fleet-name", got.Tags)
			}
			got.Tags = nil
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Plan() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
