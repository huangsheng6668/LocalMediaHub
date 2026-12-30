package service

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidateSystemBrowseRequiresConfiguredRoots(t *testing.T) {
	root := t.TempDir()

	_, err := ValidateSystemBrowse(root, nil)
	if err == nil {
		t.Fatal("expected access to be denied when no system roots are configured")
	}
}

func TestIsPathWithinRoots(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "nested", "video.mp4")
	outside := t.TempDir()

	ok, err := IsPathWithinRoots(child, []string{root})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatalf("expected %q to be within %q", child, root)
	}

	ok, err = IsPathWithinRoots(outside, []string{root})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Fatalf("expected %q to be outside %q", outside, root)
	}
}

func TestIsPathWithinRootsCaseInsensitive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("skipping Windows case-insensitive test on non-Windows OS")
	}

	root := t.TempDir()
	child := filepath.Join(root, "SubFolder", "video.mp4")

	// Test drive letter case difference (e.g. e:\ vs E:\)
	lowerRoot := strings.ToLower(root[:1]) + root[1:]
	upperChild := strings.ToUpper(child[:1]) + child[1:]

	ok, err := IsPathWithinRoots(upperChild, []string{lowerRoot})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatalf("expected %q with upper drive letter to match %q with lower drive letter", upperChild, lowerRoot)
	}

	// Test folder casing difference
	lowerChildFolder := filepath.Join(root, "subfolder", "video.mp4")
	ok, err = IsPathWithinRoots(lowerChildFolder, []string{root})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatalf("expected %q with lower folder name to match %q", lowerChildFolder, root)
	}
}

func TestValidateAccessibleMediaPathAllowsScanRoots(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "poster.jpg")
	if err := os.WriteFile(filePath, []byte("img"), 0o644); err != nil {
		t.Fatalf("failed to create media file: %v", err)
	}

	if _, err := ValidateAccessibleMediaPath(filePath, []string{root}, nil, []string{".jpg"}); err != nil {
		t.Fatalf("expected scan-root media path to be accessible, got %v", err)
	}
}

func TestValidateAccessibleMediaPathAllowsSystemRoots(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "clip.mp4")
	if err := os.WriteFile(filePath, []byte("video"), 0o644); err != nil {
		t.Fatalf("failed to create media file: %v", err)
	}

	if _, err := ValidateAccessibleMediaPath(filePath, nil, []string{root}, []string{".mp4"}); err != nil {
		t.Fatalf("expected system-root media path to be accessible, got %v", err)
	}
}

func TestValidateAccessibleMediaPathRejectsPathsOutsideAllRoots(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	filePath := filepath.Join(outside, "clip.mp4")
	if err := os.WriteFile(filePath, []byte("video"), 0o644); err != nil {
		t.Fatalf("failed to create outside media file: %v", err)
	}

	_, err := ValidateAccessibleMediaPath(filePath, []string{root}, nil, []string{".mp4"})
	if err == nil {
		t.Fatal("expected media path outside configured roots to be denied")
	}
}

func TestValidateSystemMediaAccessRequiresConfiguredRoots(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "clip.mp4")
	if err := os.WriteFile(filePath, []byte("video"), 0o644); err != nil {
		t.Fatalf("failed to create media file: %v", err)
	}

	_, err := ValidateSystemMediaAccess(filePath, nil, []string{".mp4"})
	if err == nil {
		t.Fatal("expected access to be denied when no system roots are configured")
	}
}

func TestValidateSystemMediaAccessAllowsFileWithinRoots(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "clip.mp4")
	if err := os.WriteFile(filePath, []byte("video"), 0o644); err != nil {
		t.Fatalf("failed to create media file: %v", err)
	}

	_, err := ValidateSystemMediaAccess(filePath, []string{root}, []string{".mp4"})
	if err != nil {
		t.Fatalf("expected media file within roots to be accessible, got %v", err)
	}
}

func TestValidateSystemMediaAccessRejectsPathOutsideRoots(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	filePath := filepath.Join(outside, "secret.jpg")
	if err := os.WriteFile(filePath, []byte("img"), 0o644); err != nil {
		t.Fatalf("failed to create media file: %v", err)
	}

	_, err := ValidateSystemMediaAccess(filePath, []string{root}, []string{".jpg"})
	if err == nil {
		t.Fatal("expected media file outside roots to be denied")
	}
}

func TestValidateSystemMediaAccessRejectsDisallowedExtension(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(filePath, []byte("txt"), 0o644); err != nil {
		t.Fatalf("failed to create file: %v", err)
	}

	_, err := ValidateSystemMediaAccess(filePath, []string{root}, []string{".mp4", ".jpg"})
	if err == nil {
		t.Fatal("expected non-media extension to be denied")
	}
}

func TestContainsBlockedSegmentMatchesWholeSegment(t *testing.T) {
	cases := map[string]bool{
		// 真实段 → 命中
		filepath.Join("D:", "Media", "windows", "x.jpg"):          true,
		filepath.Join("D:", "Media", "System32", "x.jpg"):         true, // 大小写不敏感
		filepath.Join("D:", "Media", "Program Files (x86)", "x"):  true, // 并集新成员 + 含括号空格
		filepath.Join("D:", "Media", "$RECYCLE.BIN", "x.jpg"):     true,
		// 非整段 → 不命中（修复旧子串误伤）
		filepath.Join("D:", "Media", "windows-screenshots", "x"):  false,
		filepath.Join("D:", "Media", "mywindows", "x.jpg"):        false,
		filepath.Join("D:", "Media", "clip.mp4"):                  false,
	}
	for path, wantBlocked := range cases {
		err := containsBlockedSegment(path)
		gotBlocked := err != nil
		if gotBlocked != wantBlocked {
			t.Errorf("containsBlockedSegment(%q) blocked=%v, want %v", path, gotBlocked, wantBlocked)
		}
	}
}

func TestResolveWithinRootsRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.jpg")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatalf("create target: %v", err)
	}
	link := filepath.Join(root, "link.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation not supported on this platform: %v", err)
	}

	_, err := ResolveWithinRoots(link, []string{root})
	if err == nil {
		t.Fatal("expected symlink escaping roots to be rejected")
	}
}

// Under the reparse-point policy ALL links under roots are rejected (junctions
// are not resolved by filepath.EvalSymlinks on Windows, so the only safe rule is
// to deny links outright).
func TestResolveWithinRootsRejectsInRootSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real.jpg")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatalf("create target: %v", err)
	}
	link := filepath.Join(root, "link.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation not supported on this platform: %v", err)
	}

	if _, err := ResolveWithinRoots(link, []string{root}); err == nil {
		t.Fatal("expected in-root symlink to be rejected under the reparse-point policy")
	}
}

// TestResolveWithinRootsRejectsJunction guards the threat that motivated the
// reparse-point policy: directory junctions, which filepath.EvalSymlinks does
// NOT resolve on Windows (Go 1.24). Junctions need no administrator privilege
// (unlike symlinks), so this runs on every Windows host.
func TestResolveWithinRootsRejectsJunction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junction test is Windows-specific")
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatalf("create target: %v", err)
	}
	link := filepath.Join(root, "link")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, outside)
	if err := cmd.Run(); err != nil {
		t.Skipf("mklink /J failed: %v", err)
	}
	if _, err := ResolveWithinRoots(link, []string{root}); err == nil {
		t.Fatal("expected junction under root to be rejected")
	}
	through := filepath.Join(link, "secret.jpg")
	if _, err := ResolveWithinRoots(through, []string{root}); err == nil {
		t.Fatal("expected path traversing a junction to be rejected")
	}
}

func TestResolveWithinRootsRejectsUNC(t *testing.T) {
	_, err := ResolveWithinRoots(`\\server\share\file.jpg`, []string{`\\server\share`})
	if err == nil {
		t.Fatal("expected UNC path to be rejected")
	}
}

func TestResolveWithinRootsRejectsPathOutsideRoots(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	filePath := filepath.Join(outside, "clip.mp4")
	if err := os.WriteFile(filePath, []byte("v"), 0o644); err != nil {
		t.Fatalf("create file: %v", err)
	}
	if _, err := ResolveWithinRoots(filePath, []string{root}); err == nil {
		t.Fatal("expected path outside roots to be rejected")
	}
}

func TestValidateDeletionRejectsRootItself(t *testing.T) {
	root := t.TempDir()
	if _, err := ValidateDeletion(root, []string{root}); err == nil {
		t.Fatal("expected deleting a root directory to be rejected")
	}
}

func TestValidateDeletionRejectsRootItselfCaseInsensitive(t *testing.T) {
	root := filepath.Join(os.TempDir(), "LMH-CaseRoot")
	os.MkdirAll(root, 0755)
	defer os.RemoveAll(root)
	// Windows 保留用户提交的大小写，词法清洗不归一盘符以外的段
	variants := []string{strings.ToUpper(root), strings.ToLower(root)}
	for _, v := range variants {
		if _, err := ValidateDeletion(v, []string{root}); err == nil {
			t.Fatalf("ValidateDeletion(%q) should reject the root itself", v)
		}
	}
}

func TestValidateDeletionAllowsChildFile(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "clip.mp4")
	if err := os.WriteFile(child, []byte("v"), 0o644); err != nil {
		t.Fatalf("create child: %v", err)
	}
	resolved, err := ValidateDeletion(child, []string{root})
	if err != nil {
		t.Fatalf("expected child file deletion to be allowed, got %v", err)
	}
	if resolved != child {
		t.Errorf("expected resolved %q, got %q", child, resolved)
	}
}

func TestIsBlockedRoot(t *testing.T) {
	cases := []struct {
		name string
		path string
		want bool
	}{
		// Blocked — segment matches
		{"windows root", `C:\Windows`, true},
		{"windows nested", `C:\Foo\Windows\bar`, true},
		{"system32", `C:\Windows\System32\foo`, true},
		{"program files with parens", `C:\Program Files (x86)\App`, true},
		{"recycle bin", `D:\$Recycle.Bin\x`, true},
		{"system volume information", `C:\System Volume Information`, true},
		// Not blocked — segment is a substring but not whole segment
		{"windows-screenshots (substring)", `D:\Media\windows-screenshots`, false},
		{"myprogram files (substring)", `E:\Foo\myprogram files`, false},
		// Not blocked — clean media paths
		{"user media", `E:\Photos\vacation`, false},
		{"idm downloads", `H:\IDM_Download\Video`, false},
		// Forward-slash bypass attempts (T8-01) — must still be blocked on Windows
		{"windows root with forward slashes (T8-01 bypass attempt)", `C:/Windows`, true},
		{"windows nested with forward slashes", `C:/Foo/Windows/bar`, true},
		{"program files with forward slashes", `C:/Program Files/App`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := tc.path
			if runtime.GOOS != "windows" {
				// Backslashes are literal filename characters on Unix.
				_, path, _ = strings.Cut(path, ":")
				path = strings.ReplaceAll(path, `\`, "/")
			}
			if got := IsBlockedRoot(path); got != tc.want {
				t.Errorf("IsBlockedRoot(%q) = %v, want %v", path, got, tc.want)
			}
		})
	}
}

func TestValidateMediaFilePathErrorClassification(t *testing.T) {
	tmp := t.TempDir()

	// Not exist — must NOT leak the path
	t.Run("not exist", func(t *testing.T) {
		missingPath := filepath.Join(tmp, "nonexistent-file.mp4")
		err := validateMediaFilePath(missingPath, []string{".mp4"})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if err.Error() != "file not found" {
			t.Errorf("error = %q, want %q (must not contain path)", err.Error(), "file not found")
		}
		if strings.Contains(err.Error(), missingPath) {
			t.Errorf("error leaks path: %q", err.Error())
		}
	})

	// Accessible file with allowed extension — no error
	t.Run("accessible allowed ext", func(t *testing.T) {
		p := filepath.Join(tmp, "video.mp4")
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		err := validateMediaFilePath(p, []string{".mp4"})
		if err != nil {
			t.Errorf("expected no error, got: %v", err)
		}
	})

	// Accessible file with wrong extension — "file type not allowed"
	t.Run("wrong ext", func(t *testing.T) {
		p := filepath.Join(tmp, "data.txt")
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		err := validateMediaFilePath(p, []string{".mp4"})
		if err == nil || err.Error() != "access denied: file type not allowed" {
			t.Errorf("error = %v, want %q", err, "access denied: file type not allowed")
		}
	})
}


func TestIsLinkEntry(t *testing.T) {
	if IsLinkEntry(0) {
		t.Fatal("regular file mode should not be link entry")
	}
	if IsLinkEntry(fs.ModeDir) {
		t.Fatal("directory mode should not be link entry")
	}
	if !IsLinkEntry(fs.ModeSymlink) {
		t.Fatal("symlink mode must be detected as link entry")
	}
	if !IsLinkEntry(fs.ModeIrregular) {
		t.Fatal("irregular mode (Windows junction) must be detected as link entry")
	}
}
