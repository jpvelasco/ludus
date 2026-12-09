package dockerbuild

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// prepareBuildContext resolves the output directory to an absolute path and
// creates it if needed. defaultSubdir is used when OutputDir is empty.
func (b *DockerGameBuilder) prepareBuildContext(outputDir, defaultSubdir string) (string, error) {
	if outputDir == "" {
		outputDir = filepath.Join(".", defaultSubdir)
	}
	if !filepath.IsAbs(outputDir) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("getting working directory: %w", err)
		}
		outputDir = filepath.Join(cwd, outputDir)
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return "", fmt.Errorf("creating output directory: %w", err)
	}
	return outputDir, nil
}

// runServerBuildContainer writes the build script and runs the Docker container.
func (b *DockerGameBuilder) runServerBuildContainer(ctx context.Context, outputDir string) error {
	buildScript := b.generateBuildScript(true)
	cli := ContainerCLI(b.opts.Runtime)
	return b.runBuildContainer(ctx, outputDir, buildScript, cli+" game build")
}

// runClientBuildContainer writes the client build script and runs the Docker container.
func (b *DockerGameBuilder) runClientBuildContainer(ctx context.Context, outputDir string) error {
	buildScript := b.generateBuildScript(false)
	cli := ContainerCLI(b.opts.Runtime)
	return b.runBuildContainer(ctx, outputDir, buildScript, cli+" client build")
}

// chmodScript is os.Chmod, replaceable so tests can exercise the failure path.
var chmodScript = os.Chmod

// writeScriptFile writes content to a temp script the container's non-root
// user can read, and returns its path. The caller removes it.
func writeScriptFile(kind, content string) (string, error) {
	f, err := os.CreateTemp("", "ludus-"+kind+"-*.sh")
	if err != nil {
		return "", fmt.Errorf("creating temp %s script: %w", kind, err)
	}
	_, writeErr := f.WriteString(content)
	closeErr := f.Close()
	// #nosec G302 -- 0644 intentional: container non-root user must read this file
	chmodErr := chmodScript(f.Name(), 0o644)
	if err := errors.Join(writeErr, closeErr, chmodErr); err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("writing %s script: %w", kind, err)
	}
	return f.Name(), nil
}

// runBuildContainer mounts a preamble script and a build script into a container.
// The preamble runs as root (installs deps, creates non-root user), then re-execs
// the build script as the ue user via su -p.
func (b *DockerGameBuilder) runBuildContainer(ctx context.Context, outputDir, script, label string) error {
	preamble := b.scriptPreamble()

	preambleFile, err := writeScriptFile("preamble", preamble)
	if err != nil {
		return err
	}
	defer os.Remove(preambleFile)

	buildFile, err := writeScriptFile("build", script)
	if err != nil {
		return err
	}
	defer os.Remove(buildFile)

	args := []string{
		"run", "--rm",
		"--platform", "linux/amd64", // game builds run on forced amd64 engine image; arm64 is cross inside via UAT flags
		"-v", fmt.Sprintf("%s:/output", outputDir),
		"-v", fmt.Sprintf("%s:/preamble.sh:ro", preambleFile),
		"-v", fmt.Sprintf("%s:/build.sh:ro", buildFile),
	}
	args = append(args, shmSizeArgs(b.opts.ShmSize)...)

	if b.isExternalProject() {
		projectDir := filepath.Dir(b.opts.ProjectPath)
		args = append(args, "-v", fmt.Sprintf("%s:/project", projectDir))
	}

	ddcExtra, err := b.ddcArgs()
	if err != nil {
		return err
	}
	args = append(args, ddcExtra...)
	args = append(args, b.envArgs()...)

	args = append(args, b.opts.EngineImage, "bash", "/preamble.sh")

	cli := ContainerCLI(b.opts.Runtime)
	if err := b.Runner.Run(ctx, cli, args...); err != nil {
		return fmt.Errorf("%s failed: %w", label, err)
	}
	return nil
}
