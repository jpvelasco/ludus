package doctor

import (
	"strings"
	"testing"
)

// Container backends build the engine and fetch the Linux toolchain inside
// the image (Setup.sh), so host-side checks must agree with `ludus init`
// and `ludus status` instead of warning about a missing host install.
func TestHostChecksSkipForContainerBackends(t *testing.T) {
	checks := map[string]func(backend string) diagnostic{
		"toolchain": func(backend string) diagnostic {
			cfg := engineConfig(t, "5.6.1")
			cfg.Engine.Backend = backend
			return checkToolchainConsistency(cfg)
		},
		"artifacts": func(backend string) diagnostic {
			cfg := engineConfig(t, "5.6.1")
			cfg.Engine.Backend = backend
			return checkStaleBuildArtifacts(cfg)
		},
	}
	for name, check := range checks {
		for _, backend := range []string{"docker", "podman"} {
			t.Run(name+"/"+backend, func(t *testing.T) {
				t.Setenv("LINUX_MULTIARCH_ROOT", t.TempDir())
				d := check(backend)
				assertDiagnostic(t, d, "ok", "skipped")
				if !strings.Contains(d.message, backend) {
					t.Errorf("message %q should name the %s backend", d.message, backend)
				}
			})
		}
	}
}

func TestToolchainStillCheckedForNativeBackend(t *testing.T) {
	cfg := engineConfig(t, "5.6.1")
	cfg.Engine.Backend = "native"
	t.Setenv("LINUX_MULTIARCH_ROOT", t.TempDir())
	assertDiagnostic(t, checkToolchainConsistency(cfg), "warn", "v25 not found")
}
