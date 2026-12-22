package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"apex/internal/exit"
)

func TestParseMountSpecFormatsAndDefaults(t *testing.T) {
	fakeHome := evalTemp(t)
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	root := filepath.Join(fakeHome, "projects", "repo")
	srcDir := filepath.Join(fakeHome, "projects", "shared")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Default ReadOnly is true (fail-closed).
	m, err := ParseMountSpec(root, srcDir+":/workspace")
	if err != nil {
		t.Fatalf("default mount: %v", err)
	}
	if !m.ReadOnly || m.HostPath != srcDir || m.GuestPath != "/workspace" || m.Tag != "workspace" {
		t.Fatalf("unexpected mount: %+v", m)
	}

	// Explicit :ro and :rw.
	mRO, err := ParseMountSpec(root, srcDir+":/opt/data:ro")
	if err != nil || !mRO.ReadOnly || mRO.GuestPath != "/opt/data" || mRO.Tag != "data" {
		t.Fatalf("ro mount = (%+v, %v)", mRO, err)
	}
	mRW, err := ParseMountSpec(root, ".:/work/app-dir:rw")
	if err != nil || mRW.ReadOnly || mRW.HostPath != root || mRW.GuestPath != "/work/app-dir" || mRW.Tag != "app-dir" {
		t.Fatalf("rw relative mount = (%+v, %v)", mRW, err)
	}

	// Tilde expansion.
	mHomeSub, err := ParseMountSpec(root, "~/projects/shared:/mnt/shared:rw")
	if err != nil || mHomeSub.HostPath != srcDir || mHomeSub.GuestPath != "/mnt/shared" || mHomeSub.ReadOnly {
		t.Fatalf("tilde mount = (%+v, %v)", mHomeSub, err)
	}

	// Windows drive letter mount syntax.
	mWin, err := ParseMountSpec(root, `C:\Users\dev\repo:/workspace:rw`)
	if err != nil {
		t.Fatalf("windows mount: %v", err)
	}
	if mWin.HostPath != `C:\Users\dev\repo` || mWin.GuestPath != "/workspace" || mWin.ReadOnly || mWin.Tag != "workspace" {
		t.Fatalf("windows mount = %+v", mWin)
	}
	mWinSlash, err := ParseMountSpec(root, `D:/code/my_app.v2:/app:ro`)
	if err != nil {
		t.Fatalf("windows slash mount: %v", err)
	}
	wantWinSlashHost := filepath.FromSlash(`D:/code/my_app.v2`)
	if mWinSlash.HostPath != wantWinSlashHost || mWinSlash.GuestPath != "/app" || !mWinSlash.ReadOnly || mWinSlash.Tag != "app" {
		t.Fatalf("windows slash mount = %+v (want HostPath %q)", mWinSlash, wantWinSlashHost)
	}

	// Host path containing ':' or ',' must be rejected (delimiter smuggling).
	for _, smuggled := range []string{
		`/tmp/a:b:/workspace:ro`,
		`/tmp/a,b:/workspace:ro`,
		filepath.Join(fakeHome, ".ssh") + `:ro:/workspace:rw`,
		`C:\Users\dev\a:b:/workspace:rw`,
		`C:\Users\dev\a,b:/workspace:rw`,
	} {
		if _, err := ParseMountSpec(root, smuggled); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("smuggled mount %q: err = %v, want exit.Corrupt", smuggled, err)
		}
	}
}

func TestParseMountSpecRejectsInvalidAndSensitive(t *testing.T) {
	fakeHome := evalTemp(t)
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	root := filepath.Join(fakeHome, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	bad := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"control", "/tmp/ok:/work\n"},
		{"no separator", "/tmp/ok"},
		{"relative guest", "/tmp/ok:work"},
		{"empty host", ":/work"},
		{"root host", "/:/work"},
		{"windows root host", `C:\:/work`},
		{"windows slash root", `C:/:/work`},
		{"bare home", fakeHome + ":/work"},
		{"tilde bare home", "~:/work"},
		{"home ancestor", filepath.Dir(fakeHome) + ":/work"},
		{"ssh dir", filepath.Join(fakeHome, ".ssh") + ":/ssh"},
		{"ssh key", filepath.Join(fakeHome, ".ssh", "id_ed25519") + ":/key"},
		{"aws dir", filepath.Join(fakeHome, ".aws") + ":/aws"},
		{"gnupg dir", filepath.Join(fakeHome, ".gnupg") + ":/gnupg"},
		{"kube dir", filepath.Join(fakeHome, ".kube") + ":/kube"},
		{"gcloud dir", filepath.Join(fakeHome, ".config", "gcloud") + ":/gcloud"},
		{"gh dir", filepath.Join(fakeHome, ".config", "gh") + ":/gh"},
		{"config ancestor", filepath.Join(fakeHome, ".config") + ":/config"},
		{"keychains dir", filepath.Join(fakeHome, "Library", "Keychains") + ":/keychains"},
		{"library ancestor", filepath.Join(fakeHome, "Library") + ":/library"},
		{"azure dir", filepath.Join(fakeHome, ".azure") + ":/azure"},
		{"docker dir", filepath.Join(fakeHome, ".docker") + ":/docker"},
		{"npmrc", filepath.Join(fakeHome, ".npmrc") + ":/npmrc"},
		{"netrc", filepath.Join(fakeHome, ".netrc") + ":/netrc"},
		{"git-credentials", filepath.Join(fakeHome, ".git-credentials") + ":/gitcreds"},
		{"win ssh dir", `C:\Users\alice\.ssh:/ssh`},
		{"win config ancestor", `C:\Users\alice\.config:/config`},
		{"win windows dir", `C:\Windows:/windows`},
		{"win bare home", `C:\Users\alice:/home`},
		{"etc", "/etc:/etc-copy"},
		{"etc passwd", "/etc/passwd:/passwd"},
		{"private etc", "/private/etc:/etc-copy"},
		{"private ancestor", "/private:/private-copy"},
		{"var ancestor", "/var:/var-copy"},
		{"var run ancestor", "/var/run:/var-run"},
		{"root dir", "/root:/root-copy"},
		{"docker sock", "/var/run/docker.sock:/docker.sock"},
		{"private docker sock", "/private/var/run/docker.sock:/docker.sock"},
		{"guest bare slash", root + ":/"},
		{"guest traversal", root + ":/work/../etc"},
		{"bad mode", root + ":/work:rwx"},
		{"double mode", root + ":/work:rw:ro"},
		{"relative escape rootless", "../outside:/work"},
	}

	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			r := root
			if tc.name == "relative escape rootless" {
				r = ""
			}
			if m, err := ParseMountSpec(r, tc.raw); !errors.Is(err, exit.Corrupt) {
				t.Fatalf("ParseMountSpec(%q, %q) = (%+v, %v), want exit.Corrupt", r, tc.raw, m, err)
			}
		})
	}
}

func TestParseMountSpecRejectsSymlinkToSensitive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	fakeHome := evalTemp(t)
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	sshDir := filepath.Join(fakeHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(fakeHome, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	linkToSSH := filepath.Join(root, "innocent")
	if err := os.Symlink(sshDir, linkToSSH); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseMountSpec(root, "./innocent:/work"); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("symlink to ~/.ssh err = %v, want exit.Corrupt", err)
	}

	linkToEtc := filepath.Join(root, "etc-link")
	if err := os.Symlink("/etc", linkToEtc); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseMountSpec(root, linkToEtc+":/work"); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("symlink to /etc err = %v, want exit.Corrupt", err)
	}

	// Dangling symlink and path under dangling symlink must be rejected.
	dangling := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(fakeHome, "does-not-exist"), dangling); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseMountSpec(root, dangling+":/work"); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("dangling symlink err = %v, want exit.Corrupt", err)
	}
	if _, err := ParseMountSpec(root, filepath.Join(dangling, "sub")+":/work"); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("path under dangling symlink err = %v, want exit.Corrupt", err)
	}

	// Non-existent leaf under symlink to ~/.ssh must be rejected.
	if _, err := ParseMountSpec(root, filepath.Join(linkToSSH, "new-file")+":/work"); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("non-existent leaf under symlink to ~/.ssh err = %v, want exit.Corrupt", err)
	}
}

func TestValidateKnownHostsPath(t *testing.T) {
	fakeHome := evalTemp(t)
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	root := filepath.Join(fakeHome, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sshDir := filepath.Join(fakeHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Allowed: empty, non-symlinked ~/.ssh/known_hosts and known_hosts2, regular path outside sensitive dirs.
	for _, ok := range []string{
		"",
		"~/.ssh/known_hosts",
		"~/.ssh/known_hosts2",
		filepath.Join(root, "known_hosts"),
	} {
		if _, err := ValidateKnownHostsPath(root, ok); err != nil {
			t.Errorf("ValidateKnownHostsPath(%q) unexpected error: %v", ok, err)
		}
	}

	bad := []string{
		"   ",
		"-oBad",
		filepath.Join(root, `bad"quote`),
		filepath.Join(root, "bad") + `\`,
		"~",
		"/",
		"../outside_hosts",
		"~/.ssh/authorized_keys",
		"~/.ssh/config",
		"~/.ssh/id_ed25519",
		"~/.zshrc",
		"~/.bashrc",
		"~/.bash_profile",
		"~/.profile",
		"~/.zprofile",
		"~/.gitconfig",
		"/etc/hosts",
	}
	for _, p := range bad {
		r := root
		if p == "../outside_hosts" {
			r = ""
		}
		if got, err := ValidateKnownHostsPath(r, p); !errors.Is(err, exit.Corrupt) {
			t.Errorf("ValidateKnownHostsPath(%q, %q) = (%q, %v), want exit.Corrupt", r, p, got, err)
		}
	}

	if runtime.GOOS != "windows" {
		// Symlink pointing to ~/.ssh/authorized_keys must be rejected.
		authKeys := filepath.Join(sshDir, "authorized_keys")
		writeFile(t, authKeys, "", 0o600)
		linkAuth := filepath.Join(root, "kh-auth")
		if err := os.Symlink(authKeys, linkAuth); err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateKnownHostsPath(root, linkAuth); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("symlink to authorized_keys err = %v, want exit.Corrupt", err)
		}

		// Symlink AT ~/.ssh/known_hosts must also be rejected (exception is non-symlinked only).
		khLink := filepath.Join(sshDir, "known_hosts")
		if err := os.Symlink(filepath.Join(root, "real_kh"), khLink); err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateKnownHostsPath(root, "~/.ssh/known_hosts"); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("symlinked ~/.ssh/known_hosts err = %v, want exit.Corrupt", err)
		}
		_ = os.Remove(khLink)

		// Symlink pointing to ~/.ssh/known_hosts must be rejected.
		khReal := filepath.Join(sshDir, "known_hosts")
		writeFile(t, khReal, "", 0o600)
		if _, err := ValidateKnownHostsPath(root, "~/.ssh/known_hosts"); err != nil {
			t.Fatalf("regular ~/.ssh/known_hosts rejected: %v", err)
		}
		linkToKH := filepath.Join(root, "kh-link")
		if err := os.Symlink(khReal, linkToKH); err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateKnownHostsPath(root, linkToKH); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("symlink to ~/.ssh/known_hosts err = %v, want exit.Corrupt", err)
		}

		// Dangling symlink must be rejected.
		dangling := filepath.Join(root, "kh-dangling")
		if err := os.Symlink(filepath.Join(root, "missing"), dangling); err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateKnownHostsPath(root, dangling); !errors.Is(err, exit.Corrupt) {
			t.Fatalf("dangling known_hosts symlink err = %v, want exit.Corrupt", err)
		}
	}
}

func TestParseMountsRejectsDuplicatesAndDisambiguatesTags(t *testing.T) {
	root := evalTemp(t)
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")

	if _, err := ParseMounts(root, []string{a + ":/work", b + ":/work:rw"}); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("duplicate guest path err = %v, want exit.Corrupt", err)
	}
	if _, err := ParseMounts(root, []string{a + ":/work", b + ":/work/"}); !errors.Is(err, exit.Corrupt) {
		t.Fatalf("duplicate cleaned guest path err = %v, want exit.Corrupt", err)
	}

	specs, err := ParseMounts(root, []string{a + ":/one/data", b + ":/two/data"})
	if err != nil {
		t.Fatalf("disambiguate tags: %v", err)
	}
	if specs[0].Tag != "data" || specs[1].Tag != "data-2" {
		t.Fatalf("tags = %q, %q; want data, data-2", specs[0].Tag, specs[1].Tag)
	}
}

func TestCrossPlatformPathSecurityRegressions(t *testing.T) {
	fakeHome := evalTemp(t)
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	root := filepath.Join(fakeHome, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	// Sensitive Windows and POSIX paths must be recognized on ALL platforms (including Windows).
	for _, sens := range []string{
		"/",
		"///",
		"/etc",
		"/etc/passwd",
		"/private",
		"/private/etc",
		"/var",
		"/var/run",
		"/var/run/docker.sock",
		"/private/var/run/docker.sock",
		"/root",
		`C:`,
		`C:\`,
		`C:/`,
		`C:\Windows`,
		`C:\Windows\System32`,
		`C:\Users`,
		`C:\Users\alice`,
		`C:\Users\alice\.ssh`,
		`C:\Users\alice\.config`,
		`C:\Users\alice\AppData\Roaming\ApexCode`,
	} {
		if !IsSensitiveHostPath(sens) {
			t.Errorf("IsSensitiveHostPath(%q) = false, want true", sens)
		}
	}

	// Safe non-sensitive POSIX and Windows paths must not be false-positived.
	for _, safe := range []string{
		"/src",
		"/opt/tools",
		`C:\Users\dev\repo`,
		`D:/code/my_app.v2`,
	} {
		if IsSensitiveHostPath(safe) {
			t.Errorf("IsSensitiveHostPath(%q) = true, want false", safe)
		}
	}

	// System persistence dirs and other-user Windows dotfiles must be rejected as writable paths on all platforms.
	for _, badWrite := range []string{
		"/Library/LaunchAgents",
		"/Library/LaunchDaemons",
		"/System/Library/LaunchAgents",
		"/System/Library/LaunchDaemons",
		`C:\Users\alice\.zshrc`,
		`C:\Users\alice\Library\LaunchAgents`,
		`C:\Windows`,
	} {
		cfg := &Config{
			Version: CurrentVersion,
			Environment: EnvironmentConfig{
				Sandbox: &SandboxConfig{WritablePaths: []string{badWrite}},
			},
		}
		if _, err := Parse(mustJSON(t, cfg)); !errors.Is(err, exit.Corrupt) {
			t.Errorf("Parse(writablePaths=%q) err = %v, want exit.Corrupt", badWrite, err)
		}
	}

	// Windows-specific extended-prefix and drive-relative bypass attempts.
	if runtime.GOOS == "windows" {
		for _, sens := range []string{
			`\`,
			`\\`,
			`\Windows`,
			`\Users\alice\.ssh`,
			`\etc`,
			`\\?\C:\Windows`,
			`\\?\C:\Users\alice\.ssh`,
			`\\.\C:\Windows`,
		} {
			if !IsSensitiveHostPath(sens) {
				t.Errorf("IsSensitiveHostPath(%q) = false on Windows, want true", sens)
			}
		}
		for _, badResolve := range []string{"/", "///", `\`, `\\`, `C:`, `C:\`, `C:/`, `\Windows`, `C:relative`} {
			if got, err := ResolvePath(root, badResolve); err == nil {
				t.Errorf("ResolvePath(root, %q) = %q on Windows, want error", badResolve, got)
			}
		}
	}
}
