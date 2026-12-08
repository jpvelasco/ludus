package ec2fleet

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/smithy-go"
	"github.com/jpvelasco/ludus/internal/deploy"
	"github.com/jpvelasco/ludus/internal/state"
	"github.com/jpvelasco/ludus/internal/tags"
)

const testBoundary = "arn:aws:iam::123456789012:policy/acme-boundary"

// overrideOptions is a shared-account configuration: a project-prefixed role
// on a path with a permissions boundary, and a shared bucket under a prefix (#863).
func overrideOptions() DeployOptions {
	o := testRoleOptions()
	o.IAMRoleName = "acme-ludus-ec2-fleet"
	o.IAMPath = "/acme/"
	o.IAMPermissionsBoundary = testBoundary
	o.S3Prefix = "team-a/ludus"
	return o
}

func noPropagationWait(t *testing.T) {
	t.Helper()
	orig := iamPropagationWait
	iamPropagationWait = 0
	t.Cleanup(func() { iamPropagationWait = orig })
}

func TestResolvedRoleName(t *testing.T) {
	if got := (DeployOptions{}).resolvedRoleName(); got != "LudusGameLiftEC2FleetRole" {
		t.Errorf("default role name = %q, want the historical fixed name", got)
	}
	if got := (DeployOptions{IAMRoleName: "acme-fleet"}).resolvedRoleName(); got != "acme-fleet" {
		t.Errorf("override role name = %q, want acme-fleet", got)
	}
}

func TestCreateIAMRoleAppliesOverrides(t *testing.T) {
	noPropagationWait(t)
	fake := &fakeIAMClient{getRoleErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}}
	d := &Deployer{iamClient: fake, opts: overrideOptions()}

	if _, err := d.ensureIAMRole(context.Background()); err != nil {
		t.Fatalf("ensureIAMRole() error = %v", err)
	}

	in := fake.createRoleInput
	if aws.ToString(in.RoleName) != "acme-ludus-ec2-fleet" || aws.ToString(in.Path) != "/acme/" ||
		aws.ToString(in.PermissionsBoundary) != testBoundary {
		t.Errorf("CreateRole = name %q path %q boundary %q, want the configured overrides",
			aws.ToString(in.RoleName), aws.ToString(in.Path), aws.ToString(in.PermissionsBoundary))
	}
	if fake.getRoleName != "acme-ludus-ec2-fleet" || aws.ToString(fake.putRolePolicyIn.RoleName) != "acme-ludus-ec2-fleet" {
		t.Errorf("inspect/policy used roles %q/%q, want the override", fake.getRoleName, aws.ToString(fake.putRolePolicyIn.RoleName))
	}
	if doc := aws.ToString(fake.putRolePolicyIn.PolicyDocument); !strings.Contains(doc, "arn:aws:s3:::example-custom-build-storage/team-a/ludus/*") {
		t.Errorf("S3 policy %s should be scoped to the bucket and prefix", doc)
	}
}

// Without overrides the role is created exactly as before: the fixed name at
// the root path and no boundary, so existing deployments are untouched.
func TestCreateIAMRoleDefaultsUnchanged(t *testing.T) {
	noPropagationWait(t)
	fake := &fakeIAMClient{getRoleErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}}
	d := &Deployer{iamClient: fake, opts: testRoleOptions()}

	if _, err := d.ensureIAMRole(context.Background()); err != nil {
		t.Fatalf("ensureIAMRole() error = %v", err)
	}

	in := fake.createRoleInput
	if aws.ToString(in.RoleName) != "LudusGameLiftEC2FleetRole" || in.Path != nil || in.PermissionsBoundary != nil {
		t.Errorf("CreateRole = %q path %v boundary %v, want the fixed name with no path or boundary",
			aws.ToString(in.RoleName), in.Path, in.PermissionsBoundary)
	}
}

func TestEnsureIAMRoleWarnsWhenExistingRoleDiffersFromOverrides(t *testing.T) {
	opts := overrideOptions()
	existing := &iam.GetRoleOutput{Role: &iamtypes.Role{
		Arn:  aws.String("arn:aws:iam::123456789012:role/acme-ludus-ec2-fleet"),
		Path: aws.String("/"),
		Tags: tags.ToIAMTags((&Deployer{opts: opts}).resourceTags()),
	}}
	var out bytes.Buffer
	d := &Deployer{
		iamClient:    &fakeIAMClient{getRoleOut: existing, listAttachedOut: attachedPolicy(iamPolicyARN), getRolePolicyErr: notFoundPolicyErr()},
		opts:         opts,
		outputWriter: &out,
	}

	if _, err := d.ensureIAMRole(context.Background()); err != nil {
		t.Fatalf("ensureIAMRole() error = %v", err)
	}

	for _, want := range []string{"ec2fleet.iam.path", "ec2fleet.iam.permissionsBoundary"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q should warn about %s", out.String(), want)
		}
	}
}

func attachedPolicy(arn string) *iam.ListAttachedRolePoliciesOutput {
	return &iam.ListAttachedRolePoliciesOutput{AttachedPolicies: []iamtypes.AttachedPolicy{{PolicyArn: aws.String(arn)}}}
}

// A role this deployment does not own is refused with a pointer to the config
// key that selects a different one.
func TestEnsureIAMRoleRefusalNamesTheConfigKey(t *testing.T) {
	foreign := &iam.GetRoleOutput{Role: &iamtypes.Role{Arn: aws.String("arn:aws:iam::123456789012:role/other")}}
	d := &Deployer{iamClient: &fakeIAMClient{getRoleOut: foreign}, opts: testRoleOptions()}

	_, err := d.ensureIAMRole(context.Background())

	if err == nil || !strings.Contains(err.Error(), "ec2fleet.iam.roleName") {
		t.Errorf("ensureIAMRole() error = %v, want guidance to set ec2fleet.iam.roleName", err)
	}
}

func TestDeleteIAMRoleUsesOverrideName(t *testing.T) {
	opts := overrideOptions()
	fake := &fakeIAMClient{getRoleOut: &iam.GetRoleOutput{Role: &iamtypes.Role{
		Arn:  aws.String("arn:aws:iam::123456789012:role/acme-ludus-ec2-fleet"),
		Tags: tags.ToIAMTags((&Deployer{opts: opts}).resourceTags()),
	}}}
	d := &Deployer{iamClient: fake, opts: opts, outputWriter: &bytes.Buffer{}}

	if err := d.deleteIAMRole(context.Background()); err != nil {
		t.Fatalf("deleteIAMRole() error = %v", err)
	}
	if fake.getRoleName != "acme-ludus-ec2-fleet" || fake.deleteRoleName != "acme-ludus-ec2-fleet" {
		t.Errorf("inspected %q and deleted %q, want the override role", fake.getRoleName, fake.deleteRoleName)
	}
}

func TestS3BuildAccessPolicyScopesToPrefix(t *testing.T) {
	tests := []struct {
		name, bucket, prefix, want string
	}{
		{"no overrides keeps today's resource", "", "", "arn:aws:s3:::ludus-builds-*/*"},
		{"prefix on the auto bucket", "", "team-a", "arn:aws:s3:::ludus-builds-*/team-a/*"},
		{"custom bucket only", "acme-builds", "", "arn:aws:s3:::acme-builds/*"},
		{"custom bucket and prefix", "acme-builds", "team-a/ludus", "arn:aws:s3:::acme-builds/team-a/ludus/*"},
		{"stray slashes are trimmed", "acme-builds", "/team-a/", "arn:aws:s3:::acme-builds/team-a/*"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if doc := s3BuildAccessPolicy(tt.bucket, tt.prefix); !strings.Contains(doc, `"`+tt.want+`"`) {
				t.Errorf("s3BuildAccessPolicy(%q, %q) = %s, want resource %q", tt.bucket, tt.prefix, doc, tt.want)
			}
		})
	}
}

func TestBuildKey(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC)
	tests := []struct {
		name, prefix, want string
	}{
		{"default prefix is ludus", "", "ludus/fleet-1/20261208-103000.zip"},
		{"configured prefix", "team-a/ludus", "team-a/ludus/fleet-1/20261208-103000.zip"},
		{"stray slashes are trimmed", "/team-a/", "team-a/fleet-1/20261208-103000.zip"},
		{"only slashes falls back to ludus", "//", "ludus/fleet-1/20261208-103000.zip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := DeployOptions{FleetName: "fleet-1", S3Prefix: tt.prefix}
			if got := o.buildKey(at); got != tt.want {
				t.Errorf("buildKey() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPlanShowsResolvedNames(t *testing.T) {
	got := overrideOptions().Plan()

	if got.IAMRoleName != "acme-ludus-ec2-fleet" || got.IAMPath != "/acme/" || got.IAMPermissionsBoundary != testBoundary {
		t.Errorf("plan IAM = %+v, want the configured role, path, and boundary", got)
	}
	if got.S3Bucket != "example-custom-build-storage" || got.S3KeyPrefix != "team-a/ludus" {
		t.Errorf("plan S3 = %q / %q, want the configured bucket and prefix", got.S3Bucket, got.S3KeyPrefix)
	}
}

func TestPlanDefaults(t *testing.T) {
	got := (DeployOptions{FleetName: "f"}).Plan()

	if got.IAMRoleName != "LudusGameLiftEC2FleetRole" || got.IAMPath != "/" || got.IAMPermissionsBoundary != "" {
		t.Errorf("default plan IAM = %+v, want the fixed role at the root path with no boundary", got)
	}
	if got.S3Bucket != "" || got.S3KeyPrefix != "ludus" {
		t.Errorf("default plan S3 = %q / %q, want an auto-created bucket and the ludus prefix", got.S3Bucket, got.S3KeyPrefix)
	}
}

func TestDestroyPlanNamesTheConfiguredRole(t *testing.T) {
	tests := []struct {
		name       string
		opts       DeployOptions
		wantName   string
		wantSource string
	}{
		{"override comes from config", overrideOptions(), "acme-ludus-ec2-fleet", deploy.SourceConfig},
		{"default is the fixed name", testRoleOptions(), "LudusGameLiftEC2FleetRole", deploy.SourceDefault},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := PlanDestroy(tt.opts, &state.State{})
			if err != nil {
				t.Fatal(err)
			}
			role := plan.Items[3]
			if role.Kind != "iam-role" || role.Identifier != tt.wantName || role.Source != tt.wantSource {
				t.Errorf("role item = %+v, want %s from %s", role, tt.wantName, tt.wantSource)
			}
		})
	}
}
