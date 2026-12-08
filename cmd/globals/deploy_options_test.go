package globals

import (
	"testing"

	"github.com/jpvelasco/ludus/internal/config"
)

// The EC2 target's account-level names flow from ludus.yaml into the deployer
// options, so a shared-account operator's overrides reach AWS (#863).
func TestBuildEC2OptionsMapsOverrides(t *testing.T) {
	cfg := &config.Config{EC2Fleet: config.EC2FleetConfig{
		S3Bucket: "acme-builds",
		S3Prefix: "team-a/ludus",
		IAM: config.EC2FleetIAMConfig{
			RoleName:            "acme-ludus-ec2-fleet",
			Path:                "/acme/",
			PermissionsBoundary: "arn:aws:iam::123456789012:policy/acme-boundary",
		},
	}}

	got := BuildEC2Options(cfg, "us-west-2")

	if got.S3Bucket != "acme-builds" || got.S3Prefix != "team-a/ludus" {
		t.Errorf("S3 = %q / %q, want the configured bucket and prefix", got.S3Bucket, got.S3Prefix)
	}
	if got.IAMRoleName != "acme-ludus-ec2-fleet" || got.IAMPath != "/acme/" ||
		got.IAMPermissionsBoundary != "arn:aws:iam::123456789012:policy/acme-boundary" {
		t.Errorf("IAM = %q %q %q, want the configured role, path, and boundary", got.IAMRoleName, got.IAMPath, got.IAMPermissionsBoundary)
	}
	if got.Region != "us-west-2" {
		t.Errorf("Region = %q, want us-west-2", got.Region)
	}
}

func TestBuildEC2OptionsDefaultsStayEmpty(t *testing.T) {
	got := BuildEC2Options(&config.Config{}, "us-east-1")

	if got.S3Prefix != "" || got.IAMRoleName != "" || got.IAMPath != "" || got.IAMPermissionsBoundary != "" {
		t.Errorf("options = %+v, want unset overrides so the deployer applies today's names", got)
	}
}
