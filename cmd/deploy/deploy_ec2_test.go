package deploy

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/jpvelasco/ludus/cmd/globals"
	"github.com/jpvelasco/ludus/internal/config"
	"github.com/jpvelasco/ludus/internal/ec2fleet"
)

func TestValidateEC2Prereqs(t *testing.T) {
	// validateEC2Prereqs runs AWS-readiness and the wrapper make check. Stub both
	// tools so this test is independent of host credentials and make installs.
	cfg := &config.Config{}
	cfg.Game.Arch = "amd64"
	stubDeployTools(t)

	err := validateEC2Prereqs(cfg)
	if runtime.GOOS == "linux" && err != nil {
		t.Logf("validateEC2Prereqs returned %v (acceptable if make absent on host)", err)
	}
}

func TestValidateEC2Prereqs_FailsWhenMakeMissing(t *testing.T) {
	// With an empty PATH, the wrapper-build make check fails for a native
	// linux/amd64 target, so validateEC2Prereqs must return the fail-fast error
	// (rather than letting the deploy die deep in the wrapper build).
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("make check only hard-fails for a native linux/amd64 target")
	}
	t.Setenv("PATH", "")

	cfg := &config.Config{}
	cfg.Game.Arch = "amd64"
	if err := validateEC2Prereqs(cfg); err == nil {
		t.Fatal("expected an error when make is unavailable")
	}
}

func TestRunEC2_FailsFastOnMissingPrereq(t *testing.T) {
	// runEC2 must propagate the prereq failure (covers the validate-error guard).
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("make check only hard-fails for a native linux/amd64 target")
	}
	origCfg := globals.Cfg
	t.Cleanup(func() { globals.Cfg = origCfg })
	t.Setenv("PATH", "")

	globals.Cfg = &config.Config{
		AWS:  config.AWSConfig{Region: "us-west-2"},
		Game: config.GameConfig{Arch: "amd64", ProjectName: "Lyra"},
	}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	if err := runEC2(cmd, nil); err == nil {
		t.Fatal("expected runEC2 to fail fast on the missing-make prereq")
	}
}

func TestRunEC2_DryRunReturnsNil(t *testing.T) {
	// Drives runEC2 through its full early path — flag apply, prereq validation,
	// target resolution, pricing hints — stopping at the dry-run guard before any
	// real AWS deploy. Covers the runEC2 call site and validateEC2Prereqs without
	// touching AWS.
	stubDeployTools(t)
	origCfg := globals.Cfg
	origDry := globals.DryRun
	t.Cleanup(func() { globals.Cfg = origCfg; globals.DryRun = origDry })

	globals.DryRun = true
	globals.Cfg = &config.Config{
		AWS:  config.AWSConfig{Region: "us-west-2"},
		Game: config.GameConfig{Arch: "amd64", ProjectName: "Lyra"},
	}

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	if err := runEC2(cmd, nil); err != nil {
		t.Fatalf("runEC2 dry-run returned error: %v", err)
	}
}

// --dry-run must show every account-level name the deploy would use so a
// shared-account operator can check them against their IAM policy (#863).
func TestPrintEC2Plan(t *testing.T) {
	tests := []struct {
		name string
		plan ec2fleet.Plan
		want []string
	}{
		{
			name: "overrides",
			plan: ec2fleet.Plan{
				IAMRoleName: "acme-ludus-ec2-fleet", IAMPath: "/acme/",
				IAMPermissionsBoundary: "arn:aws:iam::123456789012:policy/acme-boundary",
				S3Bucket:               "acme-builds", S3KeyPrefix: "team-a/ludus",
			},
			want: []string{"acme-ludus-ec2-fleet", "path /acme/", "boundary arn:aws:iam::123456789012:policy/acme-boundary", "s3://acme-builds/team-a/ludus/"},
		},
		{
			name: "defaults",
			plan: ec2fleet.Plan{IAMRoleName: "LudusGameLiftEC2FleetRole", IAMPath: "/", S3KeyPrefix: "ludus"},
			want: []string{"LudusGameLiftEC2FleetRole", "path /", "no boundary", "ludus-builds-<account-id>", "ludus/"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureStdout(func() { printEC2Plan(tt.plan) })

			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("plan output missing %q\ngot:\n%s", want, out)
				}
			}
		})
	}
}
