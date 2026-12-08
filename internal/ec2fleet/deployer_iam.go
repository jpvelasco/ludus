package ec2fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/jpvelasco/ludus/internal/awsutil"
	"github.com/jpvelasco/ludus/internal/tags"
)

// s3BuildPolicyName is the inline role policy granting GameLift read access to
// the build archive.
const s3BuildPolicyName = "LudusS3BuildAccess"

// iamPropagationWait is how long ensureIAMRole waits for a freshly created
// role to propagate. It is a variable so tests can shorten it.
var iamPropagationWait = 10 * time.Second

// ensureIAMRole creates the GameLift EC2 fleet IAM role if it doesn't exist.
// A pre-existing role is verified and its managed-policy attachment and inline
// S3 build-access policy repaired idempotently (see the gamelift twin for
// rationale).
func (d *Deployer) ensureIAMRole(ctx context.Context) (string, error) {
	roleName := d.opts.resolvedRoleName()
	role, reason, err := awsutil.InspectOwnedRole(ctx, d.iamClient, roleName, d.resourceTags(), "ec2", "")
	if err != nil {
		return "", err
	}
	if reason != "" {
		return "", fmt.Errorf("refusing to reuse IAM role %s: %s; choose a unique ec2fleet.iam.roleName", roleName, reason)
	}
	if role != nil {
		for _, w := range awsutil.RoleOverrideWarnings(roleName, role, d.opts.IAMPath, d.opts.IAMPermissionsBoundary, "ec2fleet.iam") {
			fmt.Fprintln(d.output(), w)
		}
		if err := d.ensureRolePolicyAttached(ctx); err != nil {
			return "", fmt.Errorf("verifying policy attachment on existing %s: %w", roleName, err)
		}
		if err := d.ensureS3BuildAccessPolicy(ctx); err != nil {
			return "", fmt.Errorf("verifying S3 build access policy on existing %s: %w", roleName, err)
		}
		return aws.ToString(role.Arn), nil
	}
	return d.createIAMRole(ctx)
}

// createRoleInput builds the CreateRole request: the fixed defaults, plus the
// configured path and permissions boundary when set (#863).
func (d *Deployer) createRoleInput(roleName, assumeRolePolicy string) *iam.CreateRoleInput {
	in := &iam.CreateRoleInput{
		RoleName:                 aws.String(roleName),
		AssumeRolePolicyDocument: aws.String(assumeRolePolicy),
		Description:              aws.String("IAM role for Ludus GameLift EC2 fleet"),
		Tags:                     tags.ToIAMTags(d.resourceTags()),
	}
	if d.opts.IAMPath != "" {
		in.Path = aws.String(d.opts.IAMPath)
	}
	if d.opts.IAMPermissionsBoundary != "" {
		in.PermissionsBoundary = aws.String(d.opts.IAMPermissionsBoundary)
	}
	return in
}

func (d *Deployer) createIAMRole(ctx context.Context) (string, error) {
	roleName := d.opts.resolvedRoleName()
	assumeRolePolicy := `{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {"Service": "gamelift.amazonaws.com"},
    "Action": "sts:AssumeRole"
  }]
}`

	createIn := d.createRoleInput(roleName, assumeRolePolicy)
	createOut, err := d.iamClient.CreateRole(ctx, createIn)
	if err != nil {
		return "", fmt.Errorf("creating IAM role: %w", err)
	}
	if createOut == nil || createOut.Role == nil || aws.ToString(createOut.Role.Arn) == "" {
		return "", fmt.Errorf("creating IAM role: missing role ARN in response")
	}

	_, err = d.iamClient.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{
		RoleName:  aws.String(d.opts.resolvedRoleName()),
		PolicyArn: aws.String(iamPolicyARN),
	})
	if err != nil {
		return "", fmt.Errorf("attaching policy to role: %w", err)
	}

	// EC2 managed builds require S3 read access for GameLift to download
	// the build archive; the policy is scoped to the resolved bucket.
	if err := d.ensureS3BuildAccessPolicy(ctx); err != nil {
		return "", err
	}

	// Wait for IAM propagation
	time.Sleep(iamPropagationWait)

	return aws.ToString(createOut.Role.Arn), nil
}

// s3BuildAccessPolicy returns the inline policy document granting GameLift
// read access to the deployment's build archive. A custom bucket gets a
// least-privilege resource for exactly that bucket, and a configured prefix
// narrows it to that key prefix; the empty (auto-created) case keeps the
// ludus-builds-* wildcard, which covers every account-derived bucket name.
func s3BuildAccessPolicy(bucket, prefix string) string {
	if bucket == "" {
		bucket = "ludus-builds-*"
	}
	resource := fmt.Sprintf("arn:aws:s3:::%s/%s*", bucket, policyKeyPrefix(prefix))
	return fmt.Sprintf(`{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Action": ["s3:GetObject", "s3:GetObjectVersion"],
    "Resource": %q
  }]
}`, resource)
}

// policyKeyPrefix renders a configured key prefix as the "prefix/" resource
// segment, or "" when none is set so the policy keeps covering the whole bucket.
func policyKeyPrefix(prefix string) string {
	if prefix = strings.Trim(prefix, "/"); prefix == "" {
		return ""
	}
	return prefix + "/"
}

// ensureS3BuildAccessPolicy idempotently maintains the inline S3 policy that
// lets GameLift download the build archive. Roles deployed before a custom
// bucket was configured (or before the policy existed) are repaired in place.
func (d *Deployer) ensureS3BuildAccessPolicy(ctx context.Context) error {
	want := s3BuildAccessPolicy(d.opts.S3Bucket, d.opts.S3Prefix)
	out, err := d.iamClient.GetRolePolicy(ctx, &iam.GetRolePolicyInput{
		RoleName:   aws.String(d.opts.resolvedRoleName()),
		PolicyName: aws.String(s3BuildPolicyName),
	})
	if err == nil && !policyNeedsUpdate(aws.ToString(out.PolicyDocument), want) {
		return nil
	}
	if err != nil && !awsutil.IsNotFound(err) {
		return fmt.Errorf("reading inline S3 policy: %w", err)
	}

	_, err = d.iamClient.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName:       aws.String(d.opts.resolvedRoleName()),
		PolicyName:     aws.String(s3BuildPolicyName),
		PolicyDocument: aws.String(want),
	})
	if err != nil {
		return fmt.Errorf("adding S3 access policy: %w", err)
	}
	return nil
}

// policyNeedsUpdate reports whether the role's stored inline policy document
// differs from want. AWS returns the document URL-encoded and re-serialized,
// so both sides are normalized through a JSON round-trip before comparing;
// a missing or malformed document always needs an update.
func policyNeedsUpdate(current, want string) bool {
	if current == "" {
		return true
	}
	return normalizePolicyJSON(current) != normalizePolicyJSON(want)
}

// normalizePolicyJSON canonicalizes a policy document for comparison.
// Undecodable input normalizes to "" so it always compares unequal.
func normalizePolicyJSON(doc string) string {
	if decoded, err := url.QueryUnescape(doc); err == nil {
		doc = decoded
	}
	var parsed any
	if err := json.Unmarshal([]byte(doc), &parsed); err != nil {
		return ""
	}
	canonical, err := json.Marshal(parsed)
	if err != nil {
		return ""
	}
	return string(canonical)
}

// ensureRolePolicyAttached verifies that the ludus managed policy is attached
// to the fixed-name role and attaches it when missing. The inline S3 policy is
// only added at create time; ListAttachedRolePolicies covers the managed one.
func (d *Deployer) ensureRolePolicyAttached(ctx context.Context) error {
	out, err := d.iamClient.ListAttachedRolePolicies(ctx, &iam.ListAttachedRolePoliciesInput{
		RoleName: aws.String(d.opts.resolvedRoleName()),
	})
	if err != nil {
		return err
	}
	for _, p := range out.AttachedPolicies {
		if aws.ToString(p.PolicyArn) == iamPolicyARN {
			return nil
		}
	}

	fmt.Fprintf(d.output(), "  Policy %s missing on existing role, attaching...\n", iamPolicyARN)
	_, err = d.iamClient.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{
		RoleName:  aws.String(d.opts.resolvedRoleName()),
		PolicyArn: aws.String(iamPolicyARN),
	})
	return err
}

func (d *Deployer) deleteIAMRole(ctx context.Context) error {
	fmt.Fprintln(d.output(), "Deleting IAM role...")

	role, reason, err := awsutil.InspectOwnedRole(ctx, d.iamClient, d.opts.resolvedRoleName(), d.resourceTags(), "ec2", "")
	if err != nil {
		return err
	}
	if role == nil {
		fmt.Fprintln(d.output(), "IAM role not found, skipping.")
		return nil
	}
	if reason != "" {
		fmt.Fprintf(d.output(), "Skipping IAM role %s: %s.\n", d.opts.resolvedRoleName(), reason)
		return nil
	}

	_, err = d.iamClient.DetachRolePolicy(ctx, &iam.DetachRolePolicyInput{
		RoleName:  aws.String(d.opts.resolvedRoleName()),
		PolicyArn: aws.String(iamPolicyARN),
	})
	if err != nil && !awsutil.IsNotFound(err) {
		return fmt.Errorf("detaching policy from role: %w", err)
	}

	// Remove S3 access inline policy
	_, _ = d.iamClient.DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{
		RoleName:   aws.String(d.opts.resolvedRoleName()),
		PolicyName: aws.String(s3BuildPolicyName),
	})

	_, err = d.iamClient.DeleteRole(ctx, &iam.DeleteRoleInput{
		RoleName: aws.String(d.opts.resolvedRoleName()),
	})
	if err != nil {
		if awsutil.IsNotFound(err) {
			fmt.Fprintln(d.output(), "IAM role not found, skipping.")
			return nil
		}
		return fmt.Errorf("deleting IAM role: %w", err)
	}

	fmt.Fprintln(d.output(), "IAM role deleted.")
	return nil
}
