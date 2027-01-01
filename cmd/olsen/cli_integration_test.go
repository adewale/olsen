package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/testsupport"
	"github.com/adewale/olsen/pkg/models"
)

// TestCLICommands_Integration tests that all CLI commands are actually implemented
// and don't just exit with stub messages.
//
// This test ensures that:
// 1. All documented commands exist
// 2. Commands don't exit with "not yet implemented" messages
// 3. Commands actually perform their documented functionality
// 4. Exit codes are correct (0 for success, non-zero for errors)

var olsenBinary = "../../bin/olsen"

// TestMain builds the olsen binary into a temp dir before running the
// integration tests, so `go test ./...` works without a prior `make build`.
func TestMain(m *testing.M) {
	os.Exit(runCLITests(m))
}

// runCLITests does TestMain's work and returns the exit code. It is a separate
// function so that its deferred cleanup runs: os.Exit skips deferred calls,
// which leaked the temp dir and its ~18 MB binary on every run.
func runCLITests(m *testing.M) int {
	tmpDir, err := os.MkdirTemp("", "olsen_cli_test")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create temp dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	binary := filepath.Join(tmpDir, "olsen")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Stdout = os.Stderr
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to build olsen binary: %v\n", err)
		return 1
	}
	olsenBinary = binary

	return m.Run()
}

// ensureBinary ensures the olsen binary exists
func ensureBinary(t *testing.T) {
	if _, err := os.Stat(olsenBinary); os.IsNotExist(err) {
		t.Fatalf("olsen binary not found at %s. Run 'make build' first.", olsenBinary)
	}
}

// runCommand executes the olsen binary with given args and returns stdout, stderr, and exit code
func runCommand(t *testing.T, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()

	cmd := exec.Command(olsenBinary, args...)

	outBytes, err := cmd.CombinedOutput()
	output := string(outBytes)

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("Failed to run command: %v", err)
		}
	} else {
		exitCode = 0
	}

	return output, output, exitCode
}

// TestVersionCommand verifies the version command works
func TestVersionCommand(t *testing.T) {
	ensureBinary(t)

	stdout, _, exitCode := runCommand(t, "version")

	if exitCode != 0 {
		t.Errorf("version command should exit with 0, got %d", exitCode)
	}

	if !strings.Contains(stdout, "olsen version") {
		t.Errorf("version command should output version info, got: %s", stdout)
	}

	// Should not contain stub messages
	if strings.Contains(stdout, "not yet implemented") {
		t.Error("version command should not be a stub")
	}
}

// TestHelpCommand verifies the help command works
func TestHelpCommand(t *testing.T) {
	ensureBinary(t)

	stdout, _, exitCode := runCommand(t, "help")

	if exitCode != 0 {
		t.Errorf("help command should exit with 0, got %d", exitCode)
	}

	if !strings.Contains(stdout, "Olsen") {
		t.Errorf("help command should output usage info, got: %s", stdout)
	}
}

// TestIndexCommand_NotStub verifies index command is implemented
func TestIndexCommand_NotStub(t *testing.T) {
	ensureBinary(t)

	// Create temporary test directory
	tmpDir := t.TempDir()
	testPhotoDir := filepath.Join(tmpDir, "photos")
	if err := os.MkdirAll(testPhotoDir, 0755); err != nil {
		t.Fatalf("Failed to create test photo dir: %v", err)
	}

	dbPath := filepath.Join(tmpDir, "test.db")

	stdout, _, exitCode := runCommand(t, "index", testPhotoDir, "--db", dbPath, "--w", "1")

	// Should not contain stub messages
	if strings.Contains(stdout, "not yet fully implemented") {
		t.Error("❌ FAIL: index command is still a stub")
		t.Logf("Output: %s", stdout)
	}

	if strings.Contains(stdout, "Please use ./indexphotos.sh") {
		t.Error("❌ FAIL: index command redirects to shell script instead of working")
	}

	// Should exit with 0 for empty directory (valid case)
	if exitCode != 0 {
		// Allow exit code 0 or success indicators in output
		if !strings.Contains(stdout, "0 photos indexed") && !strings.Contains(stdout, "complete") {
			t.Errorf("index command should succeed for empty directory, got exit code %d", exitCode)
		}
	}

	// Database should be created
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		t.Error("index command should create database file")
	}
}

// TestExploreCommand_NotStub verifies explore command is implemented
func TestExploreCommand_NotStub(t *testing.T) {
	ensureBinary(t)

	// We can't actually start the server in tests, so we'll check for stub messages
	// by running with --help
	stdout, _, _ := runCommand(t, "explore", "--help")

	if strings.Contains(stdout, "not yet fully implemented") {
		t.Error("❌ FAIL: explore command is still a stub")
		t.Logf("Output: %s", stdout)
	}

	if strings.Contains(stdout, "Please use ./explorer.sh") {
		t.Error("❌ FAIL: explore command redirects to shell script instead of working")
	}
}

// TestStatsCommand_NotStub verifies stats command is implemented
func TestStatsCommand_NotStub(t *testing.T) {
	ensureBinary(t)

	// Create temporary database
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	stdout, _, exitCode := runCommand(t, "stats", "--db", dbPath)

	if strings.Contains(stdout, "not yet implemented") {
		t.Error("❌ FAIL: stats command is still a stub")
		t.Logf("Output: %s", stdout)
	}

	// Should handle missing database gracefully
	if exitCode == 0 {
		t.Error("stats command should exit with non-zero for missing database")
	}
}

func TestAnalyzeCommand(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "photos.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testsupport.InsertPhotos(t, db,
		testsupport.NewPhoto().Build(), testsupport.NewPhoto().Build(),
		testsupport.NewPhoto().Build(), testsupport.NewPhoto().WithoutDate().Build(),
	)
	for range 2 {
		out, _, code := runCommand(t, "analyze", "--db", dbPath)
		if code != 0 || !strings.Contains(out, "Burst groups detected: 1") {
			t.Fatalf("analyze (exit %d): %s", code, out)
		}
		var groups, members int
		if err := db.QueryRow("SELECT COUNT(*), (SELECT COUNT(*) FROM photos WHERE burst_group_id IS NOT NULL) FROM burst_groups").Scan(&groups, &members); err != nil {
			t.Fatal(err)
		}
		if groups != 1 || members != 3 {
			t.Fatalf("expected one saved burst of three photos, got %d groups and %d members", groups, members)
		}
	}
}

func TestShowAndThumbnail(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "catalog.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	scan := testsupport.NewPhoto().WithCamera("", "").WithLens("").WithoutDate().Build()
	scan.ShutterSpeed = ""
	photo := testsupport.NewPhoto().WithThumbnail(models.ThumbnailSmall).WithThumbnail(models.ThumbnailMedium).Build()
	testsupport.InsertPhotos(t, db, scan, photo)

	out, _, code := runCommand(t, "show", "1", "--db", dbPath)
	if code != 0 || !strings.Contains(out, scan.FilePath) || strings.Contains(out, "Camera:") {
		t.Errorf("show without EXIF (exit %d): %s", code, out)
	}
	out, _, code = runCommand(t, "show", "--db", dbPath, "2")
	if code != 0 || !strings.Contains(out, "Shutter speed: 1/250s") || !strings.Contains(out, "Camera: Canon EOS R5") {
		t.Errorf("show with EXIF (exit %d): %s", code, out)
	}
	path := filepath.Join(dir, "out.jpg")
	for _, id := range []string{"2oops", "1"} {
		if out, _, code := runCommand(t, "thumbnail", id, "--db", dbPath, "-o", path); code == 0 {
			t.Errorf("unexpected success for %s: %s", id, out)
		}
	}
	if out, _, code := runCommand(t, "thumbnail", "2", "--db", dbPath, "-s", "256", "-o", path); code != 0 {
		t.Fatal(out)
	}
	if out, _, code := runCommand(t, "thumbnail", "2", "--db", dbPath, "-o", path); code == 0 {
		t.Errorf("overwrote existing file: %s", out)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "thumb_256" {
		t.Errorf("exported data = %q, error = %v", data, err)
	}
}

func TestIndexPerfStats(t *testing.T) {
	photos, err := filepath.Abs("../../testdata/photos")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	for _, processed := range []int{4, 0} {
		out, _, code := runCommand(t, "index", photos, "--perfstats")
		if code != 0 || !strings.Contains(out, "PERFORMANCE STATISTICS") || strings.Contains(out, "NaN") {
			t.Fatalf("index --perfstats (exit %d): %s", code, out)
		}
		files, err := filepath.Glob("perfstats_*.json")
		if err != nil || len(files) != 1 {
			t.Fatalf("expected one report, got %v, error = %v", files, err)
		}
		data, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Summary  models.PerfSummary
			Detailed []models.PerfStats
		}
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		s := report.Summary
		if s.TotalPhotos != 4 || s.ProcessedPhotos != processed || s.SkippedPhotos != 4-processed || len(report.Detailed) != 4 {
			t.Errorf("unexpected report: %+v", report)
		}
		if err := os.Remove(files[0]); err != nil {
			t.Fatal(err)
		}
	}
}

// TestVerifyCommand_Exists verifies verify command exists
func TestVerifyCommand_Exists(t *testing.T) {
	ensureBinary(t)

	stdout, _, _ := runCommand(t, "verify", "--help")

	if strings.Contains(stdout, "Unknown command 'verify'") {
		t.Error("❌ FAIL: verify command does not exist")
	}

	if strings.Contains(stdout, "not yet implemented") {
		t.Error("❌ FAIL: verify command is a stub")
	}
}

// TestIndexCommand_WithRealPhotos tests actual indexing functionality
func TestIndexCommand_WithRealPhotos(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ensureBinary(t)

	// Use testdata/dng if it exists
	testPhotoDir := "../../testdata/dng"
	if _, err := os.Stat(testPhotoDir); os.IsNotExist(err) {
		t.Skip("testdata/dng not found, skipping real photo test")
	}

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	stdout, _, exitCode := runCommand(t, "index", testPhotoDir, "--db", dbPath, "--w", "2")

	if exitCode != 0 {
		t.Errorf("index command should succeed with test photos, got exit code %d", exitCode)
		t.Logf("Output: %s", stdout)
	}

	// Should show progress or completion message
	if !strings.Contains(stdout, "indexed") && !strings.Contains(stdout, "complete") {
		t.Error("index command should show completion status")
	}

	// Database should exist and have content
	if info, err := os.Stat(dbPath); err != nil {
		t.Error("index command should create database file")
	} else if info.Size() == 0 {
		t.Error("database should not be empty after indexing")
	}
}

// TestStatsCommand_WithDatabase checks that incomplete EXIF doesn't silently
// drop photos from the camera counts.
func TestStatsCommand_WithDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testsupport.InsertPhotos(t, db,
		testsupport.NewPhoto().WithCamera("Leica", "").Build(),
		testsupport.NewPhoto().WithCamera("", "EOS R").Build(),
		testsupport.NewPhoto().WithCamera("", "").Build(),
	)
	out, _, code := runCommand(t, "stats", "--db", dbPath)
	if code != 0 {
		t.Fatalf("stats failed (exit %d): %s", code, out)
	}
	for _, want := range []string{"Total photos: 3", "Leica: 1 photos", "EOS R: 1 photos"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}

// TestAllCommandsInHelp verifies all documented commands appear in help
func TestAllCommandsInHelp(t *testing.T) {
	ensureBinary(t)

	stdout, _, _ := runCommand(t, "help")

	expectedCommands := []string{
		"index",
		"explore",
		"analyze",
		"stats",
		"show",
		"thumbnail",
		"verify",
		"version",
		"help",
	}

	for _, cmd := range expectedCommands {
		if !strings.Contains(stdout, cmd) {
			t.Errorf("help output should mention '%s' command", cmd)
		}
	}
}

// TestCommandExitCodes verifies proper exit codes
func TestCommandExitCodes(t *testing.T) {
	ensureBinary(t)

	tests := []struct {
		name     string
		args     []string
		wantZero bool
	}{
		{"version succeeds", []string{"version"}, true},
		{"help succeeds", []string{"help"}, true},
		{"unknown command fails", []string{"notacommand"}, false},
		{"index without args fails", []string{"index"}, false},
		{"stats with missing db fails", []string{"stats", "--db", "/nonexistent/db.db"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, exitCode := runCommand(t, tt.args...)

			if tt.wantZero && exitCode != 0 {
				t.Errorf("Expected exit code 0, got %d", exitCode)
			}
			if !tt.wantZero && exitCode == 0 {
				t.Errorf("Expected non-zero exit code, got 0")
			}
		})
	}
}
