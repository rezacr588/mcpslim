package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProfileDeniesCredentialsAndEnv(t *testing.T) {
	p := Policy{Enabled: true, Workspace: "/work/project", Home: "/home/dev"}
	profile := Profile(p)
	for _, want := range []string{
		`(deny file-read* file-write* (subpath "/home/dev/.ssh"))`,
		`(deny file-read* file-write* (subpath "/home/dev/.aws"))`,
		`(deny file-read* file-write* (subpath "/home/dev/.gnupg"))`,
		`/work/project/`,
	} {
		if !strings.Contains(profile, want) {
			t.Errorf("profile missing %q:\n%s", want, profile)
		}
	}
	if strings.Contains(profile, "(deny network*)") {
		t.Error("network denied by default")
	}
	denied := Profile(Policy{Enabled: true, Home: "/home/dev", DenyNetwork: true})
	if !strings.Contains(denied, "(deny network*)") {
		t.Error("DenyNetwork did not render")
	}
}

func TestWrapWithoutSandboxIsIdentity(t *testing.T) {
	argv := []string{"echo", "hi"}
	got, mode, err := Wrap(argv, Policy{Enabled: false})
	if err != nil || mode != "disabled" || len(got) != 2 || got[0] != "echo" {
		t.Fatalf("wrap = %v, %q, %v", got, mode, err)
	}
	if _, _, err := Wrap(argv, Policy{DenyNetwork: true}); err == nil {
		t.Fatal("accepted a network restriction without sandboxing")
	}
}

func TestLinuxWrapRequiresBubblewrap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	t.Setenv("PATH", t.TempDir())
	got, _, err := Wrap([]string{"example-command"}, Policy{Enabled: true, Home: t.TempDir(), Workspace: t.TempDir()})
	if len(got) != 0 || err == nil || !strings.Contains(err.Error(), "requires bubblewrap") {
		t.Fatalf("wrap = %v, %v", got, err)
	}
}

func TestBubblewrapMasksCredentialsAndEnvFiles(t *testing.T) {
	userDir, workspaceDir := resolve(t.TempDir()), resolve(t.TempDir())
	ssh := filepath.Join(userDir, ".ssh")
	if err := os.Mkdir(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	netrc, env := filepath.Join(userDir, ".netrc"), filepath.Join(workspaceDir, ".env.local")
	for _, path := range []string{netrc, env} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	argv, err := bubblewrap("bwrap", []string{"example-command"}, Policy{Home: userDir, Workspace: workspaceDir, DenyNetwork: true})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(argv, "\x00")
	for _, want := range []string{
		"--tmpfs\x00" + ssh,
		"--ro-bind\x00/dev/null\x00" + netrc,
		"--ro-bind\x00/dev/null\x00" + env,
		"--unshare-net\x00--\x00example-command",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("bubblewrap command missing %q in %q", want, argv)
		}
	}
}

func TestBackendReportsThisHost(t *testing.T) {
	mode, err := Backend()
	switch runtime.GOOS {
	case "darwin":
		if _, statErr := os.Stat("/usr/bin/sandbox-exec"); statErr != nil {
			if err == nil || !strings.Contains(err.Error(), "requires Seatbelt") {
				t.Fatalf("Backend = %q, %v", mode, err)
			}
			return
		}
		if err != nil || mode != "seatbelt" {
			t.Fatalf("Backend = %q, %v; want seatbelt", mode, err)
		}
	case "linux":
		if _, lookErr := exec.LookPath("bwrap"); lookErr != nil {
			if err == nil || !strings.Contains(err.Error(), "requires bubblewrap") {
				t.Fatalf("Backend = %q, %v", mode, err)
			}
			return
		}
		if err != nil || mode != "bubblewrap" {
			t.Fatalf("Backend = %q, %v; want bubblewrap", mode, err)
		}
	default:
		if err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("Backend = %q, %v", mode, err)
		}
	}
}

func TestWrapPlatformBackend(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	if _, _, err := Wrap(nil, Policy{Enabled: true}); err == nil {
		t.Fatal("Wrap accepted an empty command")
	}
	switch runtime.GOOS {
	case "darwin":
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			t.Skip("sandbox-exec unavailable")
		}
		argv, mode, err := Wrap([]string{"echo", "hi"}, Policy{Enabled: true, Workspace: workspace, Home: home})
		if err != nil || mode != "seatbelt" {
			t.Fatalf("Wrap = %v, %q, %v", argv, mode, err)
		}
		if len(argv) != 5 || argv[0] != "/usr/bin/sandbox-exec" || argv[1] != "-p" || argv[3] != "echo" {
			t.Fatalf("argv = %v", argv)
		}
	case "linux":
		dir := t.TempDir()
		exe := filepath.Join(dir, "bwrap")
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		argv, mode, err := Wrap([]string{"echo"}, Policy{Enabled: true, Workspace: workspace, Home: home})
		if err != nil || mode != "bubblewrap" {
			t.Fatalf("Wrap = %v, %q, %v", argv, mode, err)
		}
		if len(argv) == 0 || argv[0] != exe {
			t.Fatalf("argv[0] = %v, want %s", argv, exe)
		}
	default:
		t.Skip("unsupported OS")
	}
}

func TestProfileWithoutHomeOrWorkspace(t *testing.T) {
	if paths := DefaultDenyPaths(""); paths != nil {
		t.Fatalf("DefaultDenyPaths(\"\") = %v", paths)
	}
	profile := Profile(Policy{Enabled: true})
	if !strings.Contains(profile, "(allow default)") || strings.Contains(profile, "file-read*") {
		t.Fatalf("minimal profile = %s", profile)
	}
}

func TestSeatbeltEnforcement(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS only")
	}
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}
	home := t.TempDir()
	ssh := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(ssh, "id_rsa")
	if err := os.WriteFile(secret, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(home, "notes.txt")
	if err := os.WriteFile(allowed, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	profile := Profile(Policy{Enabled: true, Workspace: home, Home: home})
	out, err := exec.Command("/usr/bin/sandbox-exec", "-p", profile, "/bin/cat", allowed).CombinedOutput()
	if err != nil {
		t.Fatalf("allowed read failed: %v\n%s\nprofile:\n%s", err, out, profile)
	}
	if err := exec.Command("/usr/bin/sandbox-exec", "-p", profile, "/bin/cat", secret).Run(); err == nil {
		t.Fatal("sandbox allowed reading ~/.ssh/id_rsa")
	}

	envFile := filepath.Join(home, ".env")
	if err := os.WriteFile(envFile, []byte("API_KEY=secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("/usr/bin/sandbox-exec", "-p", profile, "/bin/cat", envFile).Run(); err == nil {
		t.Fatal("sandbox allowed reading workspace .env")
	}
}
