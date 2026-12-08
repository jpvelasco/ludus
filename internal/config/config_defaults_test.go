package config

import "testing"

func TestDefaults(t *testing.T) {
	cfg := Defaults()

	stringChecks := []struct {
		name string
		got  string
		want string
	}{
		{"engine.backend", cfg.Engine.Backend, "native"},
		{"engine.dockerImageName", cfg.Engine.DockerImageName, "ludus-engine"},
		{"engine.dockerBaseImage", cfg.Engine.DockerBaseImage, "ubuntu:22.04"},
		{"game.projectName", cfg.Game.ProjectName, "Lyra"},
		{"game.platform", cfg.Game.Platform, "linux"},
		{"game.arch", cfg.Game.Arch, "amd64"},
		{"game.serverMap", cfg.Game.ServerMap, "L_Expanse"},
		{"container.imageName", cfg.Container.ImageName, "ludus-server"},
		{"container.tag", cfg.Container.Tag, "latest"},
		{"deploy.target", cfg.Deploy.Target, "gamelift"},
		{"gamelift.fleetName", cfg.GameLift.FleetName, "ludus-fleet"},
		{"gamelift.instanceType", cfg.GameLift.InstanceType, "c6i.large"},
		{"gamelift.containerGroupName", cfg.GameLift.ContainerGroupName, "ludus-container-group"},
		{"aws.region", cfg.AWS.Region, "us-east-1"},
		{"aws.ecrRepository", cfg.AWS.ECRRepository, "ludus-server"},
		{"anywhere.locationName", cfg.Anywhere.LocationName, "custom-ludus-dev"},
		{"anywhere.awsProfile", cfg.Anywhere.AWSProfile, "default"},
		{"ec2fleet.serverSdkVersion", cfg.EC2Fleet.ServerSDKVersion, "5.4.0"},
		{"ci.workflowPath", cfg.CI.WorkflowPath, ".github/workflows/ludus-pipeline.yml"},
		{"ci.runnerDir", cfg.CI.RunnerDir, "~/actions-runner"},
		{"ddc.mode", cfg.DDC.Mode, "zen"},
		{"ddc.localPath", cfg.DDC.LocalPath, ""},
	}
	for _, tt := range stringChecks {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %q, want %q", tt.got, tt.want)
			}
		})
	}

	t.Run("engine.maxJobs", func(t *testing.T) {
		if cfg.Engine.MaxJobs != 0 {
			t.Errorf("got %d, want 0", cfg.Engine.MaxJobs)
		}
	})
	t.Run("container.serverPort", func(t *testing.T) {
		if cfg.Container.ServerPort != 7777 {
			t.Errorf("got %d, want 7777", cfg.Container.ServerPort)
		}
	})
	t.Run("gamelift.maxConcurrentSessions", func(t *testing.T) {
		if cfg.GameLift.MaxConcurrentSessions != 1 {
			t.Errorf("got %d, want 1", cfg.GameLift.MaxConcurrentSessions)
		}
	})
	t.Run("ec2fleet.allowedCidr", func(t *testing.T) {
		if got := ResolvedAllowedCIDR(cfg.EC2Fleet.AllowedCIDR); got != "0.0.0.0/0" {
			t.Errorf("got %q, want default 0.0.0.0/0", got)
		}
		if got := ResolvedAllowedCIDR("10.0.0.0/8"); got != "10.0.0.0/8" {
			t.Errorf("got %q, want 10.0.0.0/8", got)
		}
	})
	t.Run("aws.tags ManagedBy", func(t *testing.T) {
		if cfg.AWS.Tags["ManagedBy"] != "ludus" {
			t.Errorf("got %q, want %q", cfg.AWS.Tags["ManagedBy"], "ludus")
		}
	})
	t.Run("ci.runnerLabels count", func(t *testing.T) {
		if len(cfg.CI.RunnerLabels) != 3 {
			t.Errorf("got %d labels, want 3", len(cfg.CI.RunnerLabels))
		}
	})
}

func TestResolvedRoleName(t *testing.T) {
	tests := []struct {
		name string
		in   GameLiftIAMConfig
		want string
	}{
		{"empty falls back to fixed default", GameLiftIAMConfig{}, DefaultGameLiftIAMRoleName},
		{"override wins", GameLiftIAMConfig{RoleName: "custom-role"}, "custom-role"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.ResolvedRoleName(); got != tt.want {
				t.Errorf("ResolvedRoleName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEC2FleetIAMResolvedRoleName(t *testing.T) {
	tests := []struct {
		name string
		in   EC2FleetIAMConfig
		want string
	}{
		{"empty falls back to the fixed default", EC2FleetIAMConfig{}, DefaultEC2FleetIAMRoleName},
		{"override wins", EC2FleetIAMConfig{RoleName: "acme-ec2-fleet"}, "acme-ec2-fleet"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.ResolvedRoleName(); got != tt.want {
				t.Errorf("ResolvedRoleName() = %q, want %q", got, tt.want)
			}
		})
	}
	if DefaultEC2FleetIAMRoleName != "LudusGameLiftEC2FleetRole" {
		t.Errorf("default EC2 role name changed to %q; existing deployments depend on it", DefaultEC2FleetIAMRoleName)
	}
}

func TestResolvedMaxConcurrentSessions(t *testing.T) {
	tests := []struct {
		in, want int
	}{
		{0, 1},
		{-3, 1},
		{1, 1},
		{4, 4},
	}
	for _, tt := range tests {
		if got := ResolvedMaxConcurrentSessions(tt.in); got != tt.want {
			t.Errorf("ResolvedMaxConcurrentSessions(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}
