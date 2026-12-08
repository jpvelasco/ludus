package anywhere

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useSharedFiles points the AWS shared config and credentials files at temp
// files holding the given contents; an empty content leaves that file absent.
func useSharedFiles(t *testing.T, config, credentials string) {
	t.Helper()
	dir := t.TempDir()
	for env, content := range map[string]string{"AWS_CONFIG_FILE": config, "AWS_SHARED_CREDENTIALS_FILE": credentials} {
		path := filepath.Join(dir, strings.ToLower(env))
		if content != "" {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv(env, path)
	}
}

func TestCheckWrapperProfile(t *testing.T) {
	tests := []struct {
		name        string
		config      string
		credentials string
		profile     string
		wantErr     bool
	}{
		{"default in config", "[default]\nregion = us-west-2\n", "", "default", false},
		{"default spelled as a profile section", "[profile default]\nregion = us-west-2\n", "", "default", false},
		{"named profile in config", "[profile dev]\nregion = us-west-2\n", "", "dev", false},
		{"named profile in credentials", "", "[dev]\naws_access_key_id = A\n", "dev", false},
		{"default in credentials", "", "[default]\naws_access_key_id = A\n", "default", false},
		{"whitespace inside the header", "[ profile   dev ]\n", "", "dev", false},
		{"indented header", "  [profile dev]\n", "", "dev", false},
		{"no files at all", "", "", "default", true},
		{"other profile only", "[profile dev]\n", "", "prod", true},
		{"config section needs the profile prefix", "[dev]\n", "", "dev", true},
		{"commented-out section", "# [default]\n; [profile dev]\n", "", "default", true},
		{"key that looks like a header is not a section", "[default]\nnote = [profile dev]\n", "", "dev", true},
		{"profile name must match exactly", "[profile development]\n", "", "dev", true},
		{"no profile configured", "", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useSharedFiles(t, tt.config, tt.credentials)

			err := checkWrapperProfile(tt.profile, "us-west-2")

			if (err != nil) != tt.wantErr {
				t.Errorf("checkWrapperProfile(%q) error = %v, wantErr %v", tt.profile, err, tt.wantErr)
			}
		})
	}
}

// The failure has to carry the whole fix: which profile, which files were
// searched, and the minimal profile that lets an instance-role host work.
func TestCheckWrapperProfile_ErrorExplainsTheFix(t *testing.T) {
	useSharedFiles(t, "", "")

	err := checkWrapperProfile("default", "us-west-2")

	if err == nil {
		t.Fatal("checkWrapperProfile() = nil, want an error")
	}
	for _, want := range []string{`"default"`, "aws_config_file", "aws_shared_credentials_file", "[default]", "region = us-west-2", "anywhere.awsProfile"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestCheckWrapperProfile_NamedProfileExample(t *testing.T) {
	useSharedFiles(t, "", "")

	err := checkWrapperProfile("ludus", "")

	if err == nil || !strings.Contains(err.Error(), "[profile ludus]") {
		t.Errorf("error = %v, want an example using the [profile ludus] header", err)
	}
	if err != nil && strings.Contains(err.Error(), "region =") {
		t.Errorf("error %q should omit the region line when no region is known", err)
	}
}

func TestCheckWrapperProfile_DefaultFileLocations(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	t.Setenv("AWS_CONFIG_FILE", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "")
	if err := os.MkdirAll(filepath.Join(home, ".aws"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".aws", "config"), []byte("[profile dev]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := checkWrapperProfile("dev", ""); err != nil {
		t.Errorf("checkWrapperProfile(dev) = %v, want the profile found under ~/.aws", err)
	}
	if err := checkWrapperProfile("prod", ""); err == nil {
		t.Error("checkWrapperProfile(prod) = nil, want an error")
	}
}

// A missing profile must stop the deploy before the location, fleet, or
// compute exist, so there is nothing to roll back (#859).
func TestCreateResourcesFailsBeforeCreatingAnythingWhenProfileMissing(t *testing.T) {
	stubWrapperBinary(t)
	useSharedFiles(t, "", "")
	fake := &fakeGameLift{}
	a := newRegressionDeployer(t, fake, DeployOptions{
		LocationName:   "ludus-dev",
		IPAddress:      "127.0.0.1",
		ServerBuildDir: stubServerBuild(t, hostExecutableName("LyraServer")),
		ProjectName:    "Lyra",
		ServerTarget:   "LyraServer",
		AWSProfile:     "default",
	})

	_, err := a.createResources(context.Background())

	if err == nil || !strings.Contains(err.Error(), `AWS profile "default"`) {
		t.Fatalf("createResources() error = %v, want the missing-profile explanation", err)
	}
	if fake.createdLocation || fake.deletedLocation || fake.deletedFleet {
		t.Errorf("no GameLift resource may be created or rolled back (created=%v deletedLocation=%v deletedFleet=%v)",
			fake.createdLocation, fake.deletedLocation, fake.deletedFleet)
	}
}
