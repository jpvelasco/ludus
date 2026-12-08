package config

import (
	"fmt"
	"strings"
)

// ValidateContainerIAMPath rejects paths that GameLift's FleetRoleArn
// constraint cannot accept, before a container group or role is created.
func ValidateContainerIAMPath(path string) error {
	if path != "" && path != "/" {
		return fmt.Errorf("gamelift.iam.path %q is unsupported: GameLift container fleets require a root-path role; use an empty path or /", path)
	}
	return nil
}

// ValidateIAMPath rejects a role path IAM would refuse, so the operator sees
// the offending key at load time instead of after other resources exist. An
// empty path means the root path. IAM paths begin and end with a slash and
// hold printable characters only.
func ValidateIAMPath(key, path string) error {
	if path == "" {
		return nil
	}
	if !strings.HasPrefix(path, "/") || !strings.HasSuffix(path, "/") || strings.ContainsFunc(path, invalidIAMPathRune) {
		return fmt.Errorf("%s %q is invalid: an IAM path must begin and end with / and contain no spaces (for example /team/project/)", key, path)
	}
	return nil
}

func invalidIAMPathRune(r rune) bool { return r < '!' || r > '~' }
