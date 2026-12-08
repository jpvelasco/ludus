package ec2fleet

import (
	"fmt"
	"strings"
	"time"
)

// defaultKeyPrefix is the S3 key prefix archives upload under when none is
// configured.
const defaultKeyPrefix = "ludus"

// keyPrefix returns the configured S3 key prefix without stray slashes,
// falling back to the default.
func (o DeployOptions) keyPrefix() string {
	if prefix := strings.Trim(o.S3Prefix, "/"); prefix != "" {
		return prefix
	}
	return defaultKeyPrefix
}

// buildKey returns the S3 key for a build archive uploaded at now.
func (o DeployOptions) buildKey(now time.Time) string {
	return fmt.Sprintf("%s/%s/%s.zip", o.keyPrefix(), o.FleetName, now.UTC().Format("20060102-150405"))
}

// Plan is the set of resolved account-level names a deploy would use, shown
// under --dry-run so a shared-account operator can check them against their
// IAM policy before anything is created (#863).
type Plan struct {
	IAMRoleName            string
	IAMPath                string
	IAMPermissionsBoundary string
	// S3Bucket is the configured bucket; empty means the account-derived
	// default bucket is created at deploy time.
	S3Bucket    string
	S3KeyPrefix string
}

// Plan resolves the role, bucket, and key prefix without any AWS calls.
func (o DeployOptions) Plan() Plan {
	path := o.IAMPath
	if path == "" {
		path = "/"
	}
	return Plan{
		IAMRoleName:            o.resolvedRoleName(),
		IAMPath:                path,
		IAMPermissionsBoundary: o.IAMPermissionsBoundary,
		S3Bucket:               o.S3Bucket,
		S3KeyPrefix:            o.keyPrefix(),
	}
}
