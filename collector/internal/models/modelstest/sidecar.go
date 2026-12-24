// Package modelstest runs the real derived-model sidecar for a test: the
// bundle built from the plugin's src/ by collector/models/build.js, as its own
// Node process on a Unix socket. A test that uses it shows what the shipped
// pair does, not what a stand-in does.
package modelstest

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// RequireEnv, when set, turns the skip for a missing Node or node_modules
// into a failure. CI sets it, so the tests cannot pass by not running.
const RequireEnv = "MODELS_REQUIRE_SIDECAR"

// RepoRoot is the repository root, found from this file's place in it.
func RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
}

// Start builds the bundle, runs it and returns its socket path. The process
// is stopped when the test ends. Without Node, or before `npm ci` at the
// repository root, the test is skipped (or failed, under RequireEnv).
func Start(t *testing.T) string {
	t.Helper()
	root := RepoRoot()
	unavailable := func(format string, args ...any) {
		t.Helper()
		if os.Getenv(RequireEnv) != "" {
			t.Fatalf(format, args...)
		}
		t.Skipf(format, args...)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		unavailable("node is not installed, so the derived-model sidecar cannot run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "node_modules", "esbuild")); err != nil {
		unavailable("esbuild is not installed: run `npm ci` at the repository root (%v)", err)
	}

	// A Unix socket path is limited to about 100 bytes, which t.TempDir()
	// can exceed.
	dir, err := os.MkdirTemp("", "ovnm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	build := exec.Command(node, filepath.Join(root, "collector", "models", "build.js"), "--outdir", dir)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the sidecar bundle: %v\n%s", err, output)
	}

	socket := filepath.Join(dir, "m.sock")
	sidecar := exec.Command(node, filepath.Join(dir, "models.cjs"))
	// Nothing inherited: the sidecar needs no credentials and gets none.
	sidecar.Env = []string{"MODELS_SOCKET=" + socket}
	stdout, err := sidecar.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	sidecar.Stderr = os.Stderr
	if err := sidecar.Start(); err != nil {
		t.Fatalf("start the sidecar: %v", err)
	}
	t.Cleanup(func() {
		_ = sidecar.Process.Kill()
		_ = sidecar.Wait()
	})

	listening := make(chan bool, 1)
	go func() {
		// The sidecar prints one line once it listens.
		listening <- bufio.NewScanner(stdout).Scan()
	}()
	select {
	case ok := <-listening:
		if !ok {
			t.Fatal("the sidecar exited before listening")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the sidecar did not start listening within 20 s")
	}
	return socket
}
