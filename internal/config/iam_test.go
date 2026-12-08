package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadContainerIAMPath(t *testing.T) {
	for _, tt := range []struct {
		name, target, path string
		wantError          bool
	}{
		{"default path", "gamelift", "", false},
		{"root path", "gamelift", "/", false},
		{"unsupported path", "gamelift", "/project/", true},
		{"default target", "", "/project/", true},
		{"other target ignores container role", "ec2", "/project/", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ludus.yaml")
			data := "deploy:\n  target: '" + tt.target + "'\ngamelift:\n  iam:\n    path: '" + tt.path + "'\n"
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if (err != nil) != tt.wantError {
				t.Fatalf("Load error = %v, want error %v", err, tt.wantError)
			}
			if err != nil && !strings.Contains(err.Error(), "root-path role") {
				t.Fatalf("missing actionable error: %v", err)
			}
		})
	}
}

func TestLoadEC2FleetIAMPath(t *testing.T) {
	for _, tt := range []struct {
		name, path string
		wantError  bool
	}{
		{"default path", "", false},
		{"root path", "/", false},
		{"project path", "/project/", false},
		{"nested path", "/team/project/", false},
		{"missing leading slash", "project/", true},
		{"missing trailing slash", "/project", true},
		{"bare word", "project", true},
		{"whitespace", "/my project/", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ludus.yaml")
			data := "ec2fleet:\n  iam:\n    path: '" + tt.path + "'\n"
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if (err != nil) != tt.wantError {
				t.Fatalf("Load error = %v, want error %v", err, tt.wantError)
			}
			if err != nil && !strings.Contains(err.Error(), "ec2fleet.iam.path") {
				t.Fatalf("error should name the offending key: %v", err)
			}
		})
	}
}

// The EC2 target's overrides load from the ec2fleet section: the fleet role
// and build location a shared account scopes by naming convention (#863).
func TestLoadEC2FleetOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ludus.yaml")
	data := `ec2fleet:
  s3Bucket: acme-game-builds
  s3Prefix: team-a/ludus
  iam:
    roleName: acme-ludus-ec2-fleet
    path: /acme/
    permissionsBoundary: arn:aws:iam::123456789012:policy/acme-boundary
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}

	f := cfg.EC2Fleet
	if f.S3Bucket != "acme-game-builds" || f.S3Prefix != "team-a/ludus" {
		t.Errorf("bucket/prefix = %q/%q, want acme-game-builds/team-a/ludus", f.S3Bucket, f.S3Prefix)
	}
	if f.IAM.RoleName != "acme-ludus-ec2-fleet" || f.IAM.Path != "/acme/" ||
		f.IAM.PermissionsBoundary != "arn:aws:iam::123456789012:policy/acme-boundary" {
		t.Errorf("iam = %+v, want the configured role name, path, and boundary", f.IAM)
	}
}
