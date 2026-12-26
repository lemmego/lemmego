//go:build !windows

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// leftoverBuild stands in for a go build that is cancelled part-way: like
// go build it makes a work directory under GOTMPDIR, or under TMPDIR when
// GOTMPDIR is unset, and it leaves it there when it does not get to finish —
// here because it ignores the interrupt and is killed.
const leftoverBuild = `d="${GOTMPDIR:-$TMPDIR}/go-build$$"
mkdir -p "$d" && echo object > "$d/_pkg_.a"
trap '' INT
exec sleep 600`

// goBuildDirs lists the go-build work directories anywhere under root.
func goBuildDirs(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() && strings.HasPrefix(entry.Name(), "go-build") {
			found = append(found, path)
			return filepath.SkipDir
		}
		return nil
	})
	return found
}

// TestDevCancelledBuildsLeaveNoWorkDirectories: each save during a build
// cancels it, and a killed go build leaves its work directory — up to
// hundreds of megabytes each — in the temporary directory; a long session
// piled up a hundred of them. Builds run with a GOTMPDIR of dev's own,
// emptied after each cancelled build and removed when dev stops.
func TestDevCancelledBuildsLeaveNoWorkDirectories(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("GOTMPDIR", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "build.sh"), []byte(leftoverBuild), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &devRebuilder{
		buildCommand: func() *exec.Cmd {
			cmd := exec.Command("sh", "build.sh")
			cmd.Dir = dir
			return cmd
		},
		appCommand: func([]string) *exec.Cmd { return exec.Command("sleep", "600") },
		debounce:   10 * time.Millisecond,
		buildGrace: 100 * time.Millisecond,
		stopGrace:  time.Second,
		log:        &syncBuffer{},
	}
	changes := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx, changes) }()
	defer func() { cancel(); <-done }()

	// waitForBuilds waits until there are want work directories.
	waitForBuilds := func(want int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for len(goBuildDirs(t, temp)) != want {
			if time.Now().After(deadline) {
				t.Fatalf("work directories = %v; want %d", goBuildDirs(t, temp), want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	const cancellations = 5
	for range cancellations {
		waitForBuilds(1) // the build running now
		running := goBuildDirs(t, temp)[0]
		changes <- "main.go"
		// The next build replaces it, and only the next build's remains.
		deadline := time.Now().Add(10 * time.Second)
		for {
			dirs := goBuildDirs(t, temp)
			if len(dirs) == 1 && dirs[0] != running {
				break
			}
			if len(dirs) > 1 || time.Now().After(deadline) {
				t.Fatalf("after a cancelled build, work directories = %v; want the next build's alone", dirs)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	cancel()
	<-done
	if left := goBuildDirs(t, temp); len(left) != 0 {
		t.Fatalf("after dev stopped, work directories = %v; want none", left)
	}
	entries, _ := os.ReadDir(temp)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "lemmego-dev-build-") {
			t.Fatalf("dev's GOTMPDIR %s outlived it", entry.Name())
		}
	}
}
