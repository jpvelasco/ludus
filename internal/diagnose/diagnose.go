// Package diagnose provides contextual error guidance for common failure modes.
// Each function inspects an error and returns an enhanced error with actionable
// fix suggestions, or the original error unchanged if no guidance is available.
package diagnose

import (
	"fmt"
	"slices"
	"strings"
)

// errorHint maps an error substring to user-facing guidance.
type errorHint struct {
	pattern string
	hint    string
}

// AWSError inspects an AWS API error and returns guidance.
func AWSError(err error, operation string) error {
	if err == nil {
		return nil
	}

	msg := err.Error()
	hints := matchAWSHints(msg)

	if len(hints) == 0 {
		return fmt.Errorf("%s: %w", operation, err)
	}

	return wrapWithHints(err, operation, hints)
}

// DeployError inspects a deployment error and returns guidance.
func DeployError(err error, target string) error {
	if err == nil {
		return nil
	}

	msg := err.Error()
	hints := specificDeployHints(msg)
	if hints == nil {
		hints = matchHints(msg, deployHints)
	}
	hints = append(hints, matchAWSHints(msg)...)

	if len(hints) == 0 {
		return fmt.Errorf("deploy %s failed: %w", target, err)
	}

	return wrapWithHints(err, fmt.Sprintf("deploy %s failed", target), hints)
}

const (
	fleetRoleHint       = "GameLift container fleets require a root-path IAM role; set gamelift.iam.path to empty or / and use a role whose ARN has no path"
	definitionInUseHint = "a fleet that ludus cannot attribute to this deployment still uses the existing container group definition, and ludus will not change it underneath that fleet; " +
		"set a distinct gamelift.containerGroupName for this deployment, or destroy that fleet first (run 'ludus deploy destroy' if it is this deployment's) and redeploy"

	// staleDefinitionNotRemoved is the text gamelift.Deployer emits when it
	// cannot delete a mismatched container group definition. The gamelift tests
	// pin this contract against the real error.
	staleDefinitionNotRemoved = "does not match desired config and could not be removed"
)

// specificDeployHints returns the single hint for a failure with a known
// precise cause, or nil. It replaces the generic deployHints matches, which
// would otherwise bury the real cause under unrelated advice.
func specificDeployHints(msg string) []string {
	switch {
	case strings.Contains(msg, "fleetRoleArn") && strings.Contains(msg, "failed to satisfy constraint"):
		return []string{fleetRoleHint}
	case strings.Contains(msg, staleDefinitionNotRemoved) && strings.Contains(msg, "InvalidRequestException"):
		return []string{definitionInUseHint}
	}
	return nil
}

// ContainerError inspects a Docker/container error and returns guidance.
func ContainerError(err error, operation string) error {
	if err == nil {
		return nil
	}

	msg := err.Error()
	hints := matchHints(msg, containerHints)

	if len(hints) == 0 {
		return fmt.Errorf("%s: %w", operation, err)
	}

	return wrapWithHints(err, operation, hints)
}

const (
	sessionExpiredHint   = "AWS session expired; run 'aws sso login' or refresh credentials"
	noAuthConfiguredHint = "no AWS credentials found; run 'aws configure' or 'aws sso login', or set AWS_PROFILE"
	ssoExpiredHint       = "AWS SSO session expired; run 'aws sso login'"
	accessDeniedHint     = "insufficient IAM permissions; ensure your IAM policy allows GameLift, IAM, S3, and ECR access"

	// deniedActionMarker is the phrase AWS puts before the exact denied
	// action ("... is not authorized to perform: gamelift:CreateFleet ...").
	deniedActionMarker = "is not authorized to perform"
)

var awsHints = []errorHint{
	{"ExpiredTokenException", sessionExpiredHint},
	{"ExpiredToken", sessionExpiredHint},
	{"InvalidClientTokenId", "AWS access key is invalid; run 'aws configure' to set new credentials"},
	{"SignatureDoesNotMatch", "AWS secret key mismatch; run 'aws configure' to update credentials"},
	{"AccessDenied", accessDeniedHint}, // also matches AccessDeniedException
	{"UnauthorizedAccess", "AWS authorization failed; verify your IAM role and permissions"},
	{"LimitExceededException", "AWS service limit reached; request a quota increase via AWS Service Quotas console"},
	{"ServiceQuotaExceededException", "AWS quota exceeded; request an increase via AWS Service Quotas console"},
	{"ResourceNotFoundException", "AWS resource not found; it may have been deleted or the region is wrong"},
	{"no EC2 IMDS role found", noAuthConfiguredHint},         // AWS SDK v2: credential chain exhausted
	{"Unable to locate credentials", noAuthConfiguredHint},   // AWS CLI
	{"SSO session has expired", ssoExpiredHint},              // AWS SDK v2
	{"Token has expired and refresh failed", ssoExpiredHint}, // AWS CLI
	{"RequestExpired", "AWS request expired; check system clock or refresh credentials"},
}

var deployHints = []errorHint{
	{"FleetCapacityExceededException", "no free game server process; wait for a session to end, increase gamelift.maxConcurrentSessions and redeploy a container fleet, or scale the fleet"},
	{"fleet is in ERROR", "fleet creation failed; check AWS GameLift console for details, then destroy and redeploy"},
	{"timed out waiting for", "deployment timed out; this can happen with large builds — check the AWS console for fleet status"},
	{"InternalServiceError", "AWS internal error; wait a few minutes and retry"},
	{"ConflictException", "resource already exists; run 'ludus deploy destroy' first, then redeploy"},
	{"InvalidRequestException", "invalid fleet configuration; verify instance type and region support GameLift"},
	{"no non-loopback IPv4", "could not detect local IP; use --ip flag to specify your machine's IP address"},
}

var containerHints = []errorHint{
	{"no space left on device", "disk full; free space with 'docker system prune' or remove unused images"},
	{"Cannot connect to the Docker daemon", "Docker not running; start Docker Desktop or 'sudo systemctl start docker'"},
	{"denied: Your authorization token has expired", "ECR login expired; Ludus re-authenticates automatically — retry the command"},
	{"toomanyrequests", "Docker Hub rate limit; wait 15 minutes or use an authenticated pull"},
	{"error getting credentials", "Docker credential helper failed; check ~/.docker/config.json"},
	{"COPY failed", "Docker COPY failed; verify the server build directory exists and contains the expected files"},
}

// matchAWSHints matches awsHints, dropping the generic IAM advice when the
// error already names the denied action: that line is the useful one.
func matchAWSHints(msg string) []string {
	hints := matchHints(msg, awsHints)
	if !strings.Contains(msg, deniedActionMarker) {
		return hints
	}
	return slices.DeleteFunc(hints, func(h string) bool { return h == accessDeniedHint })
}

// matchHints returns all matching hints for the given error message. A hint
// already present in msg (from an inner diagnose wrap) is not repeated.
func matchHints(msg string, hints []errorHint) []string {
	var matched []string
	seen := make(map[string]bool)
	for _, h := range hints {
		if strings.Contains(msg, h.pattern) && !seen[h.hint] && !strings.Contains(msg, h.hint) {
			matched = append(matched, h.hint)
			seen[h.hint] = true
		}
	}
	return matched
}

// wrapWithHints formats an error with actionable suggestions.
func wrapWithHints(err error, operation string, hints []string) error {
	var sb strings.Builder
	sb.WriteString(operation)
	sb.WriteString("\n\nSuggestions:")
	for _, h := range hints {
		sb.WriteString("\n  - ")
		sb.WriteString(h)
	}
	return fmt.Errorf("%s: %w", sb.String(), err)
}
