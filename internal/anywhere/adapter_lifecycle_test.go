package anywhere

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jpvelasco/ludus/internal/deploy"
	"github.com/jpvelasco/ludus/internal/state"
)

// isolateState gives the test its own working directory (where ludus keeps
// its state) and home directory.
func isolateState(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	setTestHome(t, t.TempDir())
}

func TestAdapterDeploySavesState(t *testing.T) {
	isolateState(t)
	stubWrapperBinary(t)
	a := newRegressionDeployer(t, &fakeGameLift{}, DeployOptions{
		LocationName:   "ludus-dev",
		IPAddress:      "127.0.0.1",
		ServerBuildDir: stubServerBuild(t, hostExecutableName("LyraServer")),
		ProjectName:    "Lyra",
		ServerTarget:   "LyraServer",
		ServerPort:     7777,
	})

	got, err := a.Deploy(context.Background(), deploy.DeployInput{})

	if err != nil || got.TargetName != "anywhere" || got.Status != "active" {
		t.Fatalf("Deploy() = %+v, %v; want an active anywhere deployment", got, err)
	}
	st, err := state.Load()
	if err != nil || st.Anywhere == nil || st.Anywhere.FleetID == "" {
		t.Fatalf("saved state = %+v, %v; want the anywhere fleet recorded", st, err)
	}
	if !strings.Contains(got.Detail, st.Anywhere.FleetID) {
		t.Errorf("detail %q should name fleet %s", got.Detail, st.Anywhere.FleetID)
	}
}

func TestAdapterDeployFailureSavesNothing(t *testing.T) {
	isolateState(t)
	a := newRegressionDeployer(t, &fakeGameLift{}, DeployOptions{IPAddress: "127.0.0.1", ServerBuildDir: t.TempDir()})

	if _, err := a.Deploy(context.Background(), deploy.DeployInput{}); err == nil {
		t.Fatal("Deploy() = nil error, want the missing-executable failure")
	}
	if st, err := state.Load(); err != nil || st.Anywhere != nil {
		t.Errorf("state = %+v, %v; want no anywhere deployment after a failed deploy", st, err)
	}
}

func TestAdapterStatus(t *testing.T) {
	tests := []struct {
		name       string
		deployment *state.AnywhereState
		want       string
		wantDetail string
	}{
		{"no deployment recorded", nil, "not_deployed", "no Anywhere deployment found"},
		{"server process is gone", &state.AnywhereState{FleetID: "fleet-1", PID: 0}, "not_deployed", "is not running"},
		{"live server and fleet", &state.AnywhereState{FleetID: "fleet-1", PID: os.Getpid(), IPAddress: "127.0.0.1", ServerPort: 7777}, "active", "fleet fleet-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateState(t)
			if tt.deployment != nil {
				if err := state.UpdateAnywhere(tt.deployment); err != nil {
					t.Fatal(err)
				}
			}
			a := newRegressionDeployer(t, &fakeGameLift{}, DeployOptions{})

			got, err := a.Status(context.Background())

			if err != nil || got.Status != tt.want || !strings.Contains(got.Detail, tt.wantDetail) {
				t.Errorf("Status() = %+v, %v; want %s mentioning %q", got, err, tt.want, tt.wantDetail)
			}
		})
	}
}

func TestAdapterCreateSession_RequiresDeployment(t *testing.T) {
	isolateState(t)
	a := newRegressionDeployer(t, &fakeGameLift{}, DeployOptions{})

	if _, err := a.CreateSession(context.Background(), 4); err == nil || !strings.Contains(err.Error(), "ludus deploy anywhere") {
		t.Fatalf("CreateSession() error = %v, want guidance to deploy first", err)
	}
}

func TestAdapterCreateSession(t *testing.T) {
	isolateState(t)
	fake := &fakeGameLift{}
	a := newRegressionDeployer(t, fake, DeployOptions{})
	if err := state.UpdateAnywhere(&state.AnywhereState{FleetID: "fleet-1", LocationName: "custom-loc"}); err != nil {
		t.Fatal(err)
	}

	info, err := a.CreateSession(context.Background(), 4)

	if err != nil || info.SessionID != "sess-test" || !fake.createdSession {
		t.Fatalf("CreateSession() = %+v, %v; want sess-test", info, err)
	}
}

func TestAdapterDescribeSession(t *testing.T) {
	fake := &fakeGameLift{}
	a := newRegressionDeployer(t, fake, DeployOptions{})

	status, err := a.DescribeSession(context.Background(), "sess-test")

	if err != nil || status != "ACTIVE" || !fake.describedSessions {
		t.Errorf("DescribeSession() = %q, %v; want ACTIVE", status, err)
	}
}
