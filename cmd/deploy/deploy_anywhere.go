package deploy

import (
	"fmt"
	"runtime"

	"github.com/jpvelasco/ludus/cmd/globals"
	"github.com/jpvelasco/ludus/internal/anywhere"
	"github.com/jpvelasco/ludus/internal/config"
	"github.com/jpvelasco/ludus/internal/deploy"
	"github.com/jpvelasco/ludus/internal/diagnose"
	"github.com/jpvelasco/ludus/internal/prereq"
	"github.com/spf13/cobra"
)

var anywhereCmd = &cobra.Command{
	Use:   "anywhere",
	Short: "Deploy a local Anywhere fleet and launch the game server",
	Long: `Creates a GameLift Anywhere fleet, registers this machine as a compute,
and launches the game server via the GameLift Game Server Wrapper.

The server runs locally but GameLift manages sessions, matchmaking, and
player validation. Fleet creation takes seconds, not minutes.

Use --ip to override the auto-detected local IP address.`,
	RunE: runAnywhere,
}

func init() {
	anywhereCmd.Flags().StringVar(&anywhereIP, "ip", "", "local IP address override (default: auto-detect)")
	anywhereCmd.Flags().BoolVar(&withSession, "with-session", false, "create a game session after deployment")
	Cmd.AddCommand(anywhereCmd)
}

func applyAnywhereFlags(cfg *config.Config) {
	if region != "" {
		cfg.AWS.Region = region
	}
	if fleetName != "" {
		cfg.GameLift.FleetName = fleetName
	}
	if anywhereIP != "" {
		cfg.Anywhere.IPAddress = anywhereIP
	}
}

func runAnywhere(cmd *cobra.Command, args []string) error {
	cfg := globals.Cfg.Clone()
	applyAnywhereFlags(&cfg)

	checker := prereq.NewChecker(cfg.Engine.SourcePath, cfg.Engine.Version, false, &cfg.Game)
	if err := prereq.Validate(checker.CheckAWSReady()); err != nil {
		return err
	}
	// The Anywhere deploy builds the GameLift wrapper for this host (runtime
	// GOOS/GOARCH). Fail fast if a required build tool (make) is missing.
	if err := prereq.Validate(checker.CheckWrapperBuildReady(runtime.GOOS, runtime.GOARCH)); err != nil {
		return err
	}

	target, err := globals.ResolveTarget(cmd.Context(), &cfg, "anywhere")
	if err != nil {
		return err
	}

	if globals.DryRun {
		previewAnywhere(target)
		return nil
	}

	result, err := target.Deploy(cmd.Context(), deploy.DeployInput{
		ServerPort: cfg.Container.ServerPort,
	})
	if err != nil {
		return diagnose.DeployError(err, "anywhere")
	}

	fmt.Printf("\nAnywhere deployment ready: %s\n", result.Detail)
	if sm, ok := target.(deploy.SessionManager); ok {
		if err := maybeCreateSession(cmd.Context(), sm); err != nil {
			return err
		}
	}
	printNextStep()
	return nil
}

// printAnywherePlan renders the resolved Anywhere deploy under --dry-run so
// the location, fleet, compute, and credentials can be reviewed before any
// AWS resource is created.
func printAnywherePlan(plan anywhere.Plan) {
	ip := plan.IPAddress
	if ip == "" {
		ip = "auto-detected at deploy time"
	}
	profile := plan.AWSProfile
	if profile == "" {
		profile = "default credential chain"
	}
	fmt.Println("Dry run — would deploy to Anywhere (no AWS calls made).")
	fmt.Printf("  Region:        %s\n", plan.Region)
	fmt.Printf("  Fleet:         %s\n", plan.FleetName)
	fmt.Printf("  Location:      %s\n", plan.LocationName)
	fmt.Printf("  Compute:       %s\n", plan.ComputeName)
	fmt.Printf("  IP address:    %s\n", ip)
	fmt.Printf("  Server port:   %d\n", plan.ServerPort)
	fmt.Printf("  Wrapper AWS credentials: %s\n", profile)
	fmt.Printf("  Tags:          %v\n", plan.Tags)
}

// previewAnywhere prints the resolved plan for the dry run, or the one-line
// summary when the target cannot describe itself (e.g. a substituted target).
func previewAnywhere(target deploy.Target) {
	if adapter, ok := target.(*anywhere.TargetAdapter); ok {
		printAnywherePlan(adapter.Deployer().Plan())
		return
	}
	fmt.Println("Dry run — would deploy to Anywhere (no AWS calls made).")
}
