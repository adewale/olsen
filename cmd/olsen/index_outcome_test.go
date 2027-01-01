package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/adewale/olsen/internal/database"
	"github.com/adewale/olsen/internal/testsupport"
)

func TestIndexBatchExitStatus(t *testing.T) {
	good, err := os.ReadFile("../../testdata/photos/test1.jpg")
	if err != nil {
		t.Fatal(err)
	}
	input := t.TempDir()
	t.Chdir(t.TempDir())
	if err = os.WriteFile(filepath.Join(input, "broken.jpg"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"index", input}, {"index", input, "--perfstats"}} {
		out, _, code := runCommand(t, args...)
		if code != 1 || !strings.Contains(out, "Failed: 1 photos") || !strings.Contains(out, "indexing failed for every file") {
			t.Fatalf("all failed exit %d: %s", code, out)
		}
	}
	if err = os.WriteFile(filepath.Join(input, "good.jpg"), good, 0600); err != nil {
		t.Fatal(err)
	}
	out, _, code := runCommand(t, "index", input)
	if code != 0 || !strings.Contains(out, "Processed: 1 photos") || !strings.Contains(out, "Failed: 1 photos") {
		t.Fatalf("partial success exit %d: %s", code, out)
	}
}

func TestIndexInterruptedExitStatus(t *testing.T) {
	input := t.TempDir()
	good, err := os.ReadFile("../../testdata/photos/test1.jpg")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 32 {
		if err := os.WriteFile(filepath.Join(input, fmt.Sprintf("%d.jpg", i)), good, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, perf := range []bool{false, true} {
		dir := t.TempDir()
		args := []string{"index", input, "--w", "1"}
		if perf {
			args = append(args, "--perfstats")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		cmd := exec.CommandContext(ctx, olsenBinary, args...)
		cmd.Dir = dir
		output, err := cmd.StdoutPipe()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		cmd.Stderr = cmd.Stdout
		if err = cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(output)
		sent, interrupted := false, false
		for scanner.Scan() {
			line := scanner.Text()
			if !sent && strings.Contains(line, "Starting indexing of") {
				// NotifyContext is live at this point. Signal only this subprocess.
				if err = cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Error(err)
				}
				sent = true
			}
			if strings.Contains(line, "Indexing interrupted after") {
				interrupted = true
			}
		}
		err = cmd.Wait()
		cancel()
		if err == nil || cmd.ProcessState.ExitCode() != 1 || !sent || !interrupted || scanner.Err() != nil {
			t.Fatalf("perf=%t signal sent=%t interrupted=%t wait=%v scan=%v", perf, sent, interrupted, err, scanner.Err())
		}
		if perf {
			if reports, _ := filepath.Glob(filepath.Join(dir, "perfstats_*.json")); len(reports) != 1 {
				t.Fatal("interrupted run lost its performance report")
			}
		}
	}
}

func TestVerifyPreviewPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photos.db")
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		reason, message string
		code            int
	}{
		{database.PreviewFileSize, "intentionally omitted due to size limits: 1", 0},
		{database.PreviewRawUnavailable, "Previews awaiting decode: 1", 1},
	} {
		if err = db.SaveIndexedPhoto(t.Context(), testsupport.NewPhoto().Build(), database.PhotoState{}, tc.reason); err != nil {
			t.Fatal(err)
		}
		out, _, code := runCommand(t, "verify", "--db", path)
		if code != tc.code || !strings.Contains(out, tc.message) {
			t.Fatalf("exit %d: %s", code, out)
		}
	}
}
