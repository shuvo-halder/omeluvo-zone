package httpapi

import (
	"os/exec"
	"strings"
	"testing"
)

// #70: install-script dry-runs cover checksum verification against the
// release sha256sums.txt, consumed-token clearing, clock warning, and
// full uninstall (containers/proxy/firewall/volumes) with --keep-data.
// Assertions are host-OS agnostic: docker/apt/dnf steps vary by host.
func TestInstallScriptDryRunPolish(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	script := "../../../../scripts/install-agent.sh"
	run := func(args ...string) (string, error) {
		out, err := exec.Command(bash, append([]string{script}, args...)...).CombinedOutput()
		return string(out), err
	}

	out, err := run("--dry-run", "--panel", "https://zone.example.com", "--token", "dry-run-token")
	if err != nil {
		t.Fatalf("install dry-run: %v\n%s", err, out)
	}
	for _, want := range []string{
		"sha256sums.txt",                // default download verified (#70.1)
		"clear consumed JOIN_TOKEN",     // token scrubbed post-register (#70.2)
		"NTP synchronization",           // clock warning (#70.11)
		"zone-agent-linux-",             // release asset name
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("install dry-run missing %q:\n%s", want, out)
		}
	}
	// Static guarantees that do not depend on the test host's OS family.
	for _, want := range []string{
		"DEBIAN_FRONTEND=noninteractive", // #70.7
		"docker.io",                      // conflicting-package removal list
		"epel-release",                   // #70.8
		"--allowerasing",                 // #70.8
		"docker-ce.repo",                 // idempotent repo re-add
		"--keep-data",                    // #70.6
	} {
		if !strings.Contains(installAgentScript, want) {
			t.Fatalf("install script missing %q", want)
		}
	}

	out, err = run("--uninstall", "--dry-run")
	if err != nil {
		t.Fatalf("uninstall dry-run: %v\n%s", err, out)
	}
	for _, want := range []string{"oz-*", "oz-proxy", "firewall", "docker volume rm"} {
		if !strings.Contains(out, want) {
			t.Fatalf("uninstall dry-run missing %q:\n%s", want, out)
		}
	}

	out, err = run("--uninstall", "--keep-data", "--dry-run")
	if err != nil {
		t.Fatalf("uninstall --keep-data dry-run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "--keep-data: keep oz-* volumes") ||
		strings.Contains(out, "docker volume rm every volume") {
		t.Fatalf("--keep-data must preserve volumes:\n%s", out)
	}

	if _, err := run("--uninstall", "--keep-data", "--purge", "--dry-run"); err == nil {
		t.Fatal("--keep-data + --purge must conflict")
	}
}
