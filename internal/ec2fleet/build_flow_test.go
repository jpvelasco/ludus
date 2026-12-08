package ec2fleet

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/gamelift"
	gltypes "github.com/aws/aws-sdk-go-v2/service/gamelift/types"
	"github.com/aws/smithy-go"
	"github.com/jpvelasco/ludus/internal/runner"
	"github.com/jpvelasco/ludus/internal/wrapper"
)

// buildGLClient scripts GameLift's CreateBuild/DescribeBuild on top of the
// shared fleet fake.
type buildGLClient struct {
	fakeGLClient
	createBuildErrs []error // consumed one per CreateBuild call
	createInputs    []*gamelift.CreateBuildInput
	describeStatus  gltypes.BuildStatus
	describeErr     error
}

func (b *buildGLClient) CreateBuild(_ context.Context, in *gamelift.CreateBuildInput, _ ...func(*gamelift.Options)) (*gamelift.CreateBuildOutput, error) {
	b.createInputs = append(b.createInputs, in)
	if len(b.createBuildErrs) > 0 {
		err := b.createBuildErrs[0]
		b.createBuildErrs = b.createBuildErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	return &gamelift.CreateBuildOutput{Build: &gltypes.Build{BuildId: aws.String("build-1")}}, nil
}

func (b *buildGLClient) DescribeBuild(context.Context, *gamelift.DescribeBuildInput, ...func(*gamelift.Options)) (*gamelift.DescribeBuildOutput, error) {
	return &gamelift.DescribeBuildOutput{Build: &gltypes.Build{Status: b.describeStatus}}, b.describeErr
}

func newBuildDeployer(gl *buildGLClient, iamFake *fakeIAMClient) (*Deployer, *bytes.Buffer) {
	var out bytes.Buffer
	return &Deployer{opts: testRoleOptions(), glClient: gl, iamClient: iamFake, outputWriter: &out}, &out
}

func TestCreateBuild(t *testing.T) {
	tests := []struct {
		name    string
		status  gltypes.BuildStatus
		descErr error
		wantErr string
	}{
		{"ready build", gltypes.BuildStatusReady, nil, ""},
		{"failed build", gltypes.BuildStatusFailed, nil, "build failed"},
		{"status lookup fails", "", errors.New("throttled"), "polling build status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gl := &buildGLClient{describeStatus: tt.status, describeErr: tt.descErr}
			d, _ := newBuildDeployer(gl, &fakeIAMClient{})

			id, err := d.CreateBuild(context.Background(), "bucket", "key.zip")

			if tt.wantErr == "" && (err != nil || id != "build-1") {
				t.Fatalf("CreateBuild() = %q, %v; want build-1", id, err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("CreateBuild() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// When GameLift refuses the role-less CreateBuild, the fleet role is ensured
// (under its configured name) and the build retried with its ARN.
func TestCreateBuildRetriesWithTheFleetRole(t *testing.T) {
	noPropagationWait(t)
	gl := &buildGLClient{
		createBuildErrs: []error{errors.New("role required")},
		describeStatus:  gltypes.BuildStatusReady,
	}
	iamFake := &fakeIAMClient{getRoleErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}}
	d, _ := newBuildDeployer(gl, iamFake)
	d.opts = overrideOptions()

	if _, err := d.CreateBuild(context.Background(), "bucket", "key.zip"); err != nil {
		t.Fatalf("CreateBuild() error = %v", err)
	}

	if len(gl.createInputs) != 2 {
		t.Fatalf("CreateBuild calls = %d, want 2", len(gl.createInputs))
	}
	if got := aws.ToString(gl.createInputs[1].StorageLocation.RoleArn); got != "arn:created" {
		t.Errorf("retry role ARN = %q, want the created role", got)
	}
	if aws.ToString(iamFake.createRoleInput.RoleName) != "acme-ludus-ec2-fleet" {
		t.Errorf("created role %q, want the configured override", aws.ToString(iamFake.createRoleInput.RoleName))
	}
}

func TestCreateBuildReportsRoleFailure(t *testing.T) {
	gl := &buildGLClient{createBuildErrs: []error{errors.New("role required")}}
	foreign := &fakeIAMClient{getRoleErr: errors.New("AccessDenied")}
	d, _ := newBuildDeployer(gl, foreign)

	_, err := d.CreateBuild(context.Background(), "bucket", "key.zip")

	if err == nil || !strings.Contains(err.Error(), "role creation failed") {
		t.Errorf("CreateBuild() error = %v, want the role failure reported", err)
	}
}

func TestCreateBuildReportsRetryFailure(t *testing.T) {
	noPropagationWait(t)
	gl := &buildGLClient{createBuildErrs: []error{errors.New("role required"), errors.New("still failing")}}
	d, _ := newBuildDeployer(gl, &fakeIAMClient{getRoleErr: &smithy.GenericAPIError{Code: "NoSuchEntity"}})

	_, err := d.CreateBuild(context.Background(), "bucket", "key.zip")

	if err == nil || !strings.Contains(err.Error(), "creating build with role") {
		t.Errorf("CreateBuild() error = %v, want the retry failure reported", err)
	}
}

// ZipAndUpload puts the archive in the configured bucket under the configured
// prefix, without touching bucket creation (#863).
func TestZipAndUploadUsesConfiguredBucketAndPrefix(t *testing.T) {
	buildDir := stubWrapperAndBuild(t)
	s3Fake := &fakeS3Client{}
	d := &Deployer{
		opts:         DeployOptions{FleetName: "fleet-1", S3Bucket: "acme-builds", S3Prefix: "team-a/ludus", Arch: "amd64", ServerPort: 7777},
		s3Client:     s3Fake,
		Runner:       runner.NewRunner(false, true),
		outputWriter: &bytes.Buffer{},
	}

	bucket, key, err := d.ZipAndUpload(context.Background(), buildDir)

	if err != nil {
		t.Fatalf("ZipAndUpload() error = %v", err)
	}
	if bucket != "acme-builds" || !strings.HasPrefix(key, "team-a/ludus/fleet-1/") || !strings.HasSuffix(key, ".zip") {
		t.Errorf("ZipAndUpload() = %q, %q; want the configured bucket and prefix", bucket, key)
	}
	if s3Fake.putCalls != 1 || s3Fake.putBucket != bucket || s3Fake.putKey != key {
		t.Errorf("PutObject = %d calls to %s/%s, want one upload to %s/%s", s3Fake.putCalls, s3Fake.putBucket, s3Fake.putKey, bucket, key)
	}
}

// stubWrapperAndBuild caches a fake game server wrapper binary under a temp
// home (so no clone or build runs) and returns a server build directory.
func stubWrapperAndBuild(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	binary := wrapper.BinaryPath(filepath.Join(home, ".cache", "ludus", "game-server-wrapper"), "linux", "amd64")
	buildDir := t.TempDir()
	for path, content := range map[string]string{binary: "wrapper", filepath.Join(buildDir, "server.bin"): "server"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return buildDir
}
