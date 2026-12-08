package anywhere

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// checkWrapperProfile verifies that the AWS shared config files define the
// profile the Game Server Wrapper will be told to use. The wrapper's
// aws-profile provider reads credentials only from a named profile section; a
// host whose credentials come from an instance role or environment variables
// has no such section, and the wrapper exits at start with "failed to get
// shared config profile". Failing here, before any location or fleet exists,
// leaves nothing to roll back (#859).
//
// An empty profile is not checked: the config layer defaults it to "default",
// so an empty value only reaches here from programmatic callers.
func checkWrapperProfile(profile, region string) error {
	if profile == "" {
		return nil
	}
	configFile, credentialsFile := sharedConfigFiles()
	if fileHasProfile(configFile, profile, true) || fileHasProfile(credentialsFile, profile, false) {
		return nil
	}
	return fmt.Errorf("AWS profile %q is not defined in %s or %s, and the Game Server Wrapper reads credentials only from a named profile "+
		"(this is the case on hosts that use an EC2 instance role or environment credentials).\n"+
		"Either set anywhere.awsProfile to an existing profile, or add a profile with no credentials so the SDK falls through to the instance role:\n\n%s",
		profile, configFile, credentialsFile, profileExample(profile, region))
}

// profileExample renders the minimal ~/.aws/config entry that satisfies the
// wrapper without storing credentials.
func profileExample(profile, region string) string {
	header := "[profile " + profile + "]"
	if profile == "default" {
		header = "[default]"
	}
	example := "  " + header + "\n"
	if region != "" {
		example += "  region = " + region + "\n"
	}
	return example
}

// sharedConfigFiles returns the AWS shared config and credentials file paths,
// honoring the same environment overrides the SDK does.
func sharedConfigFiles() (configFile, credentialsFile string) {
	home, _ := os.UserHomeDir()
	configFile = envOr("AWS_CONFIG_FILE", filepath.Join(home, ".aws", "config"))
	credentialsFile = envOr("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, ".aws", "credentials"))
	return configFile, credentialsFile
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// fileHasProfile reports whether the file at path has a section for profile.
// The config file names sections "profile <name>" (plain "default" for the
// default profile); the credentials file uses the bare profile name. An
// unreadable or missing file has no profiles.
func fileHasProfile(path, profile string, isConfigFile bool) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		name, ok := sectionName(scanner.Text())
		if !ok {
			continue
		}
		if isConfigFile {
			name = configProfileName(name)
		}
		if name == profile {
			return true
		}
	}
	return false
}

// configProfileName maps a config-file section name to the profile it
// defines: "profile <name>", or the bare "default". Any other section (for
// example "sso-session x", or a bare "dev") defines no profile.
func configProfileName(section string) string {
	if rest, ok := strings.CutPrefix(section, "profile"); ok && strings.HasPrefix(rest, " ") {
		return strings.TrimSpace(rest)
	}
	if section == "default" {
		return section
	}
	return ""
}

// sectionName extracts the trimmed name from an ini section header line such
// as "[profile dev]". Comments, keys, and blank lines are not headers.
func sectionName(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "[") || !strings.HasSuffix(line, "]") {
		return "", false
	}
	return strings.TrimSpace(line[1 : len(line)-1]), true
}
