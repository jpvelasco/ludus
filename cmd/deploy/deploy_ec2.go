package deploy

import (
	"fmt"
	"time"

	"github.com/jpvelasco/ludus/cmd/globals"
	"github.com/jpvelasco/ludus/internal/config"
	"github.com/jpvelasco/ludus/internal/deploy"
	"github.com/jpvelasco/ludus/internal/diagnose"
	"github.com/jpvelasco/ludus/internal/ec2fleet"
	"github.com/jpvelasco/ludus/internal/prereq"
	"github.com/spf13/cobra"
)

var ec2Cmd = &cobra.Command{
	Use:   "ec2",
	Short: "Deploy a GameLift Managed EC2 fleet",
	Long: `Deploys the server build to a GameLift Managed EC2 fleet by:

  1. Zipping the server build with the Game Server Wrapper
  2. Uploading to S3
  3. Creating a GameLift Build
  4. Creating an EC2 fleet with runtime configuration
  5. Waiting for fleet to become ACTIVE

No Docker or containers required — GameLift runs the server binary directly on EC2.`,
	RunE: runEC2,
}

func init() {
	ec2Cmd.Flags().StringVar(&ec2Arch, "arch", "", `target CPU architecture: amd64, arm64 (default: from ludus.yaml)`)
	ec2Cmd.Flags().BoolVar(&withSession, "with-session", false, "create a game session after deployment")
	Cmd.AddCommand(ec2Cmd)
}

func applyEC2Flags(cfg *config.Config) {
	if region != "" {
		cfg.AWS.Region = region
	}
	if instanceType != "" {
		cfg.GameLift.InstanceType = instanceType
	}
	if fleetName != "" {
		cfg.GameLift.FleetName = fleetName
	}
	if ec2Arch != "" {
		cfg.Game.Arch = ec2Arch
	}
}

// validateEC2Prereqs runs the readiness checks for an EC2 deploy: AWS creds, and
// the GameLift wrapper build toolchain (the wrapper is built for linux/<arch>;
// fail fast if make is missing).
func validateEC2Prereqs(cfg *config.Config) error {
	checker := prereq.NewChecker(cfg.Engine.SourcePath, cfg.Engine.Version, false, &cfg.Game)
	if err := prereq.Validate(checker.CheckAWSReady()); err != nil {
		return err
	}
	return prereq.Validate(checker.CheckWrapperBuildReady("linux", cfg.Game.ResolvedArch()))
}

// printEC2Plan renders the account-level names a deploy would use under
// --dry-run, so a shared-account operator can check them against their IAM
// policy before anything is created (#863).
func printEC2Plan(plan ec2fleet.Plan) {
	fmt.Println("Dry run — would deploy to EC2 (no AWS calls made).")
	boundary := "no boundary"
	if plan.IAMPermissionsBoundary != "" {
		boundary = "boundary " + plan.IAMPermissionsBoundary
	}
	fmt.Printf("  IAM role:      %s (path %s, %s)\n", plan.IAMRoleName, plan.IAMPath, boundary)
	bucket := plan.S3Bucket
	if bucket == "" {
		bucket = "ludus-builds-<account-id> (created if missing)"
	}
	fmt.Printf("  Build archive: s3://%s/%s/\n", bucket, plan.S3KeyPrefix)
}

func runEC2(cmd *cobra.Command, args []string) error {
	cfg := globals.Cfg.Clone()
	applyEC2Flags(&cfg)

	if err := validateEC2Prereqs(&cfg); err != nil {
		return err
	}

	target, err := globals.ResolveTarget(cmd.Context(), &cfg, "ec2")
	if err != nil {
		return err
	}

	printPricingHints(cfg.GameLift.InstanceType, cfg.Game.ResolvedArch())

	if globals.DryRun {
		printEC2Plan(globals.BuildEC2Options(&cfg, cfg.AWS.Region).Plan())
		return nil
	}

	serverBuildDir := config.ResolveServerBuildDir(&cfg)
	if serverBuildDir == "" {
		return fmt.Errorf("could not determine server build directory; set game.projectPath in ludus.yaml")
	}

	start := time.Now()
	result, err := target.Deploy(cmd.Context(), deploy.DeployInput{
		ServerBuildDir: serverBuildDir,
		ServerPort:     cfg.Container.ServerPort,
	})
	if err != nil {
		return diagnose.DeployError(err, "ec2")
	}

	elapsed := time.Since(start)
	fmt.Printf("\nEC2 fleet deployed: %s\n", result.Detail)
	fmt.Printf("Duration: %s\n", elapsed.Round(time.Second))
	if sm, ok := target.(deploy.SessionManager); ok {
		if err := maybeCreateSession(cmd.Context(), sm); err != nil {
			return err
		}
	}
	printNextStep()
	return nil
}
