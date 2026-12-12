//go:build windows

package prereq

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/jpvelasco/ludus/internal/toolchain"
)

func (c *Checker) platformChecks() []CheckResult {
	var results []CheckResult

	results = append(results, c.checkVisualStudio())

	results = append(results, c.checkMSVCToolchainConfig())

	sdkResult, sdkBuild := c.checkWindowsSDK()
	results = append(results, sdkResult)

	if sdkBuild >= 26100 && c.EngineSourcePath != "" {
		engineVersion, _ := toolchain.DetectEngineVersion(c.EngineSourcePath, c.EngineVersion)

		// C4756: UE 5.4 + SDK >= 26100 — NAN/INFINITY macros in <math.h>
		// trigger "overflow in constant arithmetic" which /WX promotes to error.
		if engineVersion == "5.4" {
			results = append(results, c.checkC4756Patch())
		}

		// NNERuntimeORT: UE 5.6 + SDK >= 26100 — INITGUID patch needed.
		if engineVersion == "" || engineVersion == "5.6" {
			results = append(results, c.checkNNERuntimeORTPatch())
		}
	}

	// Check for Smart App Control — blocks unsigned DLLs compiled from source.
	results = append(results, c.checkSmartAppControl())

	// Check for plugin DLL dependency issues. Certain UE versions build plugin
	// DLLs into their own Binaries/Win64/ subdirectory which is not in the DLL
	// search path when other plugins depend on them. This causes cook failures
	// with GetLastError=126 (ERROR_MOD_NOT_FOUND). The fix is version-specific
	// because Epic reorganizes plugin modules across versions.
	if c.EngineSourcePath != "" {
		results = append(results, c.checkPluginDLLDeps()...)
	}

	return results
}

// c4756File describes a source file affected by the C4756 overflow warning.
type c4756File struct {
	relPath     string
	description string
}

// c4756Files lists the UE 5.4 source files that need the C4756 pragma patch.
var c4756Files = []c4756File{
	{
		filepath.Join("Engine", "Source", "Runtime", "RenderCore", "Private", "RenderGraphPrivate.cpp"),
		"uses NAN macro",
	},
	{
		filepath.Join("Engine", "Plugins", "Runtime", "AudioSynesthesia", "Source", "AudioSynesthesiaCore", "Private", "PeakPicker.cpp"),
		"uses INFINITY macro",
	},
}

// c4756State holds the detection results for the C4756 patch.
type c4756State struct {
	patched, alreadyPatched, notFound int
	firstUnpatched                    string
}

// checkC4756Patch checks and optionally fixes C4756 "overflow in constant
// arithmetic" errors in UE 5.4 source files. This occurs with MSVC 14.38 and
// Windows SDK >= 26100 because the NAN and INFINITY macros in <math.h> use
// constant expressions that trigger the warning, promoted to error by /WX.
func (c *Checker) checkC4756Patch() CheckResult {
	state, earlyResult := c.detectC4756State()
	if earlyResult != nil {
		return *earlyResult
	}
	return c.c4756Result(state)
}

// detectC4756State scans files for the C4756 pragma and optionally applies it.
// Returns an early CheckResult pointer if an error occurs mid-scan.
func (c *Checker) detectC4756State() (c4756State, *CheckResult) {
	const pragma = "#pragma warning(disable: 4756)"
	var s c4756State

	for _, f := range c4756Files {
		fullPath := filepath.Join(c.EngineSourcePath, f.relPath)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				s.notFound++
				continue
			}
			r := CheckResult{Name: "C4756 Patch", Passed: false, Message: fmt.Sprintf("cannot read %s: %v", fullPath, err)}
			return s, &r
		}

		content := string(data)
		if strings.Contains(content, pragma) {
			s.alreadyPatched++
			continue
		}

		if !c.Fix {
			if s.firstUnpatched == "" {
				s.firstUnpatched = f.relPath
			}
			continue
		}

		if r := applyC4756Patch(fullPath, content, pragma); r != nil {
			return s, r
		}
		s.patched++
	}

	return s, nil
}

// applyC4756Patch inserts the C4756 pragma before the first #include.
// Returns a CheckResult on failure, nil on success.
func applyC4756Patch(fullPath, content, pragma string) *CheckResult {
	idx := strings.Index(content, "#include")
	if idx == -1 {
		r := CheckResult{Name: "C4756 Patch", Passed: false, Message: fmt.Sprintf("could not find #include in %s; patch manually", fullPath)}
		return &r
	}

	patchedContent := content[:idx] + pragma + "\n\n" + content[idx:]
	if err := os.WriteFile(fullPath, []byte(patchedContent), 0o644); err != nil {
		r := CheckResult{Name: "C4756 Patch", Passed: false, Message: fmt.Sprintf("failed to write %s: %v", fullPath, err)}
		return &r
	}
	return nil
}

// c4756Result converts a c4756State into a CheckResult.
func (c *Checker) c4756Result(s c4756State) CheckResult {
	if s.notFound == len(c4756Files) {
		return CheckResult{
			Name: "C4756 Patch", Passed: true, Warning: true,
			Message: "source files not found (engine may be a different version); skipped",
		}
	}

	if s.firstUnpatched != "" {
		return CheckResult{
			Name: "C4756 Patch", Passed: false,
			Message: fmt.Sprintf("C4756 suppression missing in %s; "+
				"run with --fix to patch (required for MSVC 14.38 + SDK >= 26100)", s.firstUnpatched),
		}
	}

	if s.patched > 0 {
		return CheckResult{
			Name: "C4756 Patch", Passed: true,
			Message: fmt.Sprintf("patched %d file(s) (added C4756 warning suppression)", s.patched),
		}
	}

	return CheckResult{
		Name: "C4756 Patch", Passed: true,
		Message: "C4756 warning suppression present in affected files",
	}
}

func (c *Checker) checkNNERuntimeORTPatch() CheckResult {
	buildCSPath := filepath.Join(c.EngineSourcePath,
		"Engine", "Plugins", "NNE", "NNERuntimeORT",
		"Source", "NNERuntimeORT", "NNERuntimeORT.Build.cs",
	)

	result := detectORTState(buildCSPath)
	if result != nil {
		return *result
	}

	if !c.Fix {
		return CheckResult{
			Name:   "NNERuntimeORT Patch",
			Passed: false,
			Message: fmt.Sprintf("INITGUID not defined in %s; "+
				"run with --fix to patch (required for Windows SDK >= 26100)",
				buildCSPath),
		}
	}

	return applyORTPatch(buildCSPath)
}

// detectORTState reads the Build.cs file and checks if INITGUID is already present.
// Returns a CheckResult if the state is terminal (error or already patched), nil if patching is needed.
func detectORTState(buildCSPath string) *CheckResult {
	data, err := os.ReadFile(buildCSPath)
	if err != nil {
		r := CheckResult{
			Name: "NNERuntimeORT Patch", Passed: false,
			Message: fmt.Sprintf("cannot read %s: %v", buildCSPath, err),
		}
		return &r
	}

	if strings.Contains(string(data), "INITGUID") {
		r := CheckResult{
			Name: "NNERuntimeORT Patch", Passed: true,
			Message: "INITGUID definition present in NNERuntimeORT.Build.cs",
		}
		return &r
	}

	return nil
}

// applyORTPatch inserts PublicDefinitions.Add("INITGUID") after the
// ORT_USE_NEW_DXCORE_FEATURES line in the Build.cs file.
func applyORTPatch(buildCSPath string) CheckResult {
	data, err := os.ReadFile(buildCSPath)
	if err != nil {
		return CheckResult{
			Name: "NNERuntimeORT Patch", Passed: false,
			Message: fmt.Sprintf("cannot read %s: %v", buildCSPath, err),
		}
	}

	content := string(data)
	marker := `PublicDefinitions.Add("ORT_USE_NEW_DXCORE_FEATURES");`
	idx := strings.Index(content, marker)
	if idx == -1 {
		return CheckResult{
			Name: "NNERuntimeORT Patch", Passed: false,
			Message: fmt.Sprintf("could not find ORT_USE_NEW_DXCORE_FEATURES in %s; patch manually per UE_SOURCE_PATCHES.md",
				buildCSPath),
		}
	}

	// Find the end of the marker line so we can insert after it
	lineStart := strings.LastIndex(content[:idx], "\n") + 1
	indent := content[lineStart:idx]
	if trimmed := strings.TrimLeft(indent, " \t"); len(trimmed) > 0 {
		indent = indent[:len(indent)-len(trimmed)]
	}

	lineEnd := strings.Index(content[idx:], "\n")
	if lineEnd == -1 {
		lineEnd = len(content)
	} else {
		lineEnd += idx + 1 // include the newline
	}

	patchLine := indent + "PublicDefinitions.Add(\"INITGUID\");\n"
	patchedContent := content[:lineEnd] + patchLine + content[lineEnd:]

	if err := os.WriteFile(buildCSPath, []byte(patchedContent), 0o644); err != nil {
		return CheckResult{
			Name: "NNERuntimeORT Patch", Passed: false,
			Message: fmt.Sprintf("failed to write patched file: %v", err),
		}
	}

	return CheckResult{
		Name: "NNERuntimeORT Patch", Passed: true,
		Message: fmt.Sprintf("patched %s (added INITGUID definition)", buildCSPath),
	}
}

// fixCrossCompileToolchain downloads and runs the cross-compile toolchain
// installer for the detected engine version.
func (c *Checker) fixCrossCompileToolchain(tc toolchain.CheckResult) CheckResult {
	spec := tc.Required
	if spec == nil || spec.InstallerURL == "" {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  true,
			Warning: true,
			Message: "no installer URL available for this engine version",
		}
	}

	installerPath := filepath.Join(os.TempDir(), fmt.Sprintf("ludus-toolchain-%s.exe", spec.SDKVersion))
	if result := ensureToolchainInstaller(installerPath, spec); result.Name != "" {
		return result
	}

	if err := verifyToolchainInstaller(installerPath, spec.SignerIdentity); err != nil {
		removeErr := os.Remove(installerPath)
		if removeErr != nil && !os.IsNotExist(removeErr) {
			err = fmt.Errorf("%w; failed to remove rejected installer: %v", err, removeErr)
		} else {
			err = fmt.Errorf("%w; rejected installer was removed", err)
		}
		return CheckResult{
			Name:    "Toolchain",
			Passed:  false,
			Message: fmt.Sprintf("toolchain installer Authenticode verification failed: %v", err),
		}
	}

	fmt.Println("Launching toolchain installer (UAC prompt required)...")
	cmd := toolchainPowerShellCommand(installerPath, "Start-Process -FilePath $env:LUDUS_TOOLCHAIN_INSTALLER_PATH -Verb RunAs -Wait")
	if err := cmd.Run(); err != nil {
		return CheckResult{
			Name:    "Toolchain",
			Passed:  false,
			Message: fmt.Sprintf("failed to run toolchain installer: %v", err),
		}
	}

	return CheckResult{
		Name:    "Toolchain",
		Passed:  true,
		Warning: true,
		Message: fmt.Sprintf("toolchain installer completed (%s); restart your terminal for LINUX_MULTIARCH_ROOT to take effect, then re-run ludus init",
			spec.DirPrefix),
	}
}

// ensureToolchainInstaller downloads the toolchain installer if not already present.
func ensureToolchainInstaller(installerPath string, spec *toolchain.ToolchainSpec) CheckResult {
	if _, err := os.Stat(installerPath); os.IsNotExist(err) {
		fmt.Printf("Downloading cross-compile toolchain (%s)...\n", spec.DirPrefix)
		fmt.Printf("  URL: %s\n", spec.InstallerURL)
		fmt.Println("  This is a large download (400-600 MB), please be patient.")

		if err := downloadFile(installerPath, spec.InstallerURL, spec.InstallerSHA256); err != nil {
			return CheckResult{
				Name:    "Toolchain",
				Passed:  false,
				Message: fmt.Sprintf("failed to download toolchain installer: %v", err),
			}
		}
		fmt.Printf("  Downloaded to %s\n", installerPath)
	} else {
		fmt.Printf("Using cached toolchain installer: %s\n", installerPath)
	}
	return CheckResult{}
}

func toolchainPowerShellCommand(installerPath, script string) *exec.Cmd {
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "LUDUS_TOOLCHAIN_INSTALLER_PATH="+installerPath)
	return cmd
}

func verifyToolchainInstaller(installerPath, expectedSigner string) error {
	const script = `$ErrorActionPreference = 'Stop'
$signature = Get-AuthenticodeSignature -LiteralPath $env:LUDUS_TOOLCHAIN_INSTALLER_PATH
$subject = ''
if ($null -ne $signature.SignerCertificate) {
    $subject = $signature.SignerCertificate.Subject
}
[pscustomobject]@{ Status = [string]$signature.Status; Subject = [string]$subject } | ConvertTo-Json -Compress`

	cmd := toolchainPowerShellCommand(installerPath, script)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("PowerShell signature check failed: %w: %s", err, strings.TrimSpace(string(output)))
	}

	var signature struct {
		Status  string
		Subject string
	}
	if err := json.Unmarshal(output, &signature); err != nil {
		return fmt.Errorf("could not parse PowerShell signature result: %w", err)
	}
	return validateAuthenticodeSigner(signature.Status, signature.Subject, expectedSigner)
}

func (c *Checker) checkDiskSpace() CheckResult {
	checkPath := c.diskCheckPath()

	pathPtr, err := syscall.UTF16PtrFromString(checkPath)
	if err != nil {
		return CheckResult{
			Name:    "Disk Space",
			Passed:  false,
			Message: fmt.Sprintf("invalid path: %v", err),
		}
	}

	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpaceEx := kernel32.NewProc("GetDiskFreeSpaceExW")

	var freeBytesAvailable, totalBytes, totalFreeBytes uint64
	ret, _, callErr := getDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(unsafe.Pointer(&freeBytesAvailable)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFreeBytes)),
	)
	if ret == 0 {
		return CheckResult{
			Name:    "Disk Space",
			Passed:  false,
			Message: fmt.Sprintf("failed to check disk space: %v", callErr),
		}
	}

	freeGB := freeBytesAvailable / (1024 * 1024 * 1024)
	return diskSpaceResult(freeGB, c.Backend)
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func (c *Checker) checkMemory() CheckResult {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	globalMemoryStatusEx := kernel32.NewProc("GlobalMemoryStatusEx")

	var mem memoryStatusEx
	mem.Length = uint32(unsafe.Sizeof(mem))

	ret, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem)))
	if ret == 0 {
		return CheckResult{
			Name:    "Memory",
			Passed:  false,
			Message: fmt.Sprintf("failed to check memory: %v", err),
		}
	}

	totalGB := mem.TotalPhys / (1024 * 1024 * 1024)
	const requiredGB = 16

	if totalGB < requiredGB {
		return CheckResult{
			Name:    "Memory",
			Passed:  false,
			Message: fmt.Sprintf("%d GB total, need %d GB", totalGB, requiredGB),
		}
	}

	return CheckResult{
		Name:    "Memory",
		Passed:  true,
		Message: fmt.Sprintf("%d GB total", totalGB),
	}
}
