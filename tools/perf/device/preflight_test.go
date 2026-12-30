package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPackageCheckIsReadOnlyAndScoped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake adb uses a shell script")
	}
	dir := t.TempDir()
	adb := filepath.Join(dir, "adb")
	log := filepath.Join(dir, "calls")
	t.Setenv("CALL_LOG", log)
	script := `#!/bin/sh
echo "$*" >> "$CALL_LOG"
[ "$1 $2" = "-s test-phone" ] || exit 3
shift 2
case "$*" in
 "shell am get-current-user") echo "$ACTIVE_USER";;
 "shell getprop ro.build.version.sdk") echo 35;;
 "shell pm list packages -u --user 0 com.juziss.localmediahub.measure.")
  printf '%s\r\n' "$PM_OUT"
  printf '%s\r\n' "$PM_ERR" >&2
  exit "$PM_CODE";;
 *) exit 3;;
esac
`
	if err := os.WriteFile(adb, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	d := device{adb: adb, serial: "test-phone"}
	before, after := "package:"+prefix+"before", "package:"+prefix+"after"
	for _, tc := range []struct {
		name, user, out, stderr, status, want string
	}{
		{"empty", "0", "", "", "0", ""},
		{"similar names", "0", before + ".demo\r\n" + after + "2", "adb: warning: test", "0", ""},
		{"both", "0", before + "\r\n" + after, "", "0", prefix + "before, " + prefix + "after"},
		{"only after", "0", after, "", "0", "already present or retained: " + prefix + "after"},
		{"denied", "0", "", "java.lang.SecurityException: access denied", "1", "access denied"},
		{"partial", "0", before + ".demo", "Error: Shell does not have permission", "0", "does not have permission"},
		{"unexpected output", "0", "Error: package service unavailable", "", "0", "service unavailable"},
		{"invalid user", "0; exit 0", "", "", "0", "expected a number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ACTIVE_USER", tc.user)
			t.Setenv("PM_OUT", tc.out)
			t.Setenv("PM_ERR", tc.stderr)
			t.Setenv("PM_CODE", tc.status)
			// Exercise the regular path for failures and the read-only path for success.
			err := run(context.Background(), d, 1, tc.want == "")
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		switch line {
		case "-s test-phone shell am get-current-user",
			"-s test-phone shell getprop ro.build.version.sdk",
			"-s test-phone shell pm list packages -u --user 0 " + prefix:
		default:
			t.Fatalf("unexpected preflight command %q", line)
		}
	}
}

func TestNoReplaceAcrossAndroidVersions(t *testing.T) {
	for _, sdk := range []int{26, 27, 28, 36} {
		d := testDevice{user: "0", sdk: sdk}
		want := "install -t --user 0 before.apk"
		if sdk >= 28 {
			want = "install -t -R --user 0 before.apk"
		}
		if got := strings.Join(d.installArgs("before.apk"), " "); got != want {
			t.Errorf("API %d: %s", sdk, got)
		}
	}
	if confirmedSuccess("Failure [Success expected]") || !confirmedSuccess("Performing Streamed Install\r\nSuccess\r\n") {
		t.Error("install requires a separate Success line")
	}
}
