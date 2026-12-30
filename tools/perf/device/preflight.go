package main

import (
	"fmt"
	"strconv"
	"strings"
)

// Use the same Android user from preflight through cleanup. An unscoped
// package listing can fail just because shell cannot access another profile.
type testDevice struct {
	device
	user string
	sdk  int
}

func (d device) shellNumber(args ...string) (int, error) {
	out, err := d.call(append([]string{"shell"}, args...)...)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(out, 10, 31)
	if err != nil {
		return 0, fmt.Errorf("adb shell %s returned %q, expected a number", strings.Join(args, " "), out)
	}
	return int(n), nil
}

func (d device) preflight() (testDevice, error) {
	user, err := d.shellNumber("am", "get-current-user")
	if err != nil {
		return testDevice{}, fmt.Errorf("cannot determine active Android user: %w", err)
	}
	sdk, err := d.shellNumber("getprop", "ro.build.version.sdk")
	if err != nil {
		return testDevice{}, fmt.Errorf("cannot determine Android API level: %w", err)
	}
	if sdk < 26 {
		return testDevice{}, fmt.Errorf("Android API %d is too old, need Android 8 or later", sdk)
	}
	target := testDevice{device: d, user: strconv.Itoa(user), sdk: sdk}
	// Limit the result to test packages. Include retained package records.
	out, err := d.call("shell", "pm", "list", "packages", "-u", "--user", target.user, prefix)
	if err == nil {
		err = checkPackages(out)
	}
	if err != nil {
		return testDevice{}, fmt.Errorf("package check stopped (Android user %d, API %d): %w", user, sdk, err)
	}
	return target, nil
}

func checkPackages(out string) error {
	var occupied []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch line {
		case "":
			continue
		case "package:" + prefix + "before", "package:" + prefix + "after":
			occupied = append(occupied, strings.TrimPrefix(line, "package:"))
		default:
			// pm filters by substring. A longer package name is not a conflict.
			// Reject diagnostic text even when the shell returned status zero.
			name, ok := strings.CutPrefix(line, "package:")
			if !ok || !strings.Contains(name, prefix) || strings.ContainsAny(name, " \t:") {
				return fmt.Errorf("unexpected pm list packages output: %q", line)
			}
		}
	}
	if len(occupied) > 0 {
		return fmt.Errorf("already present or retained: %s. Refusing to overwrite. Check Settings for previous LMH Test apps", strings.Join(occupied, ", "))
	}
	return nil
}

func (d testDevice) installArgs(apk string) []string {
	// Android 8 requires -r to replace. From Android 9 replacement is
	// the default. Guard against a package appearing after preflight.
	args := []string{"install", "-t"}
	if d.sdk >= 28 {
		args = append(args, "-R")
	}
	return append(args, "--user", d.user, apk)
}
