package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The collector logs one of these two lines at start-up
// (cmd/ovn-collector/main.go). The harness goes on only after the first.
const (
	logFixturesOnly = "live OVN probing disabled"
	logLiveProbing  = "live OVN probing enabled"
)

// fixtureCollector is a collector process serving the eval corpus and nothing
// else.
type fixtureCollector struct {
	URL     string
	cmd     *exec.Cmd
	sidecar *exec.Cmd
	dir     string
	logs    *lockedBuffer
}

// modelsBundle is the derived-model sidecar's bundle (ovn-recon-khy.10.1),
// built by `make models-bundle` in collector/.
const modelsBundle = "../models/dist/models.cjs"

// startSidecar runs the derived-model sidecar beside the collector, as the
// second container of the pod does: Node on the bundle, listening on a Unix
// socket in a directory of its own. It gets no environment but the socket's
// path; it holds no credentials and makes no request.
func startSidecar(bundle string) (cmd *exec.Cmd, dir, socket string, err error) {
	if _, err := os.Stat(bundle); err != nil {
		return nil, "", "", fmt.Errorf("the derived-model sidecar bundle %s is missing: run `make models-bundle` in collector/ (it needs `npm ci` at the repository root)", bundle)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, "", "", fmt.Errorf("node is not installed, and the derived-model sidecar needs it: %w", err)
	}
	// Short, because a Unix socket path is limited to about 100 bytes.
	dir, err = os.MkdirTemp("", "ovnm")
	if err != nil {
		return nil, "", "", err
	}
	socket = filepath.Join(dir, "m.sock")
	cmd = exec.Command(node, bundle)
	cmd.Env = []string{"MODELS_SOCKET=" + socket}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", "", fmt.Errorf("start the derived-model sidecar: %w", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if connection, dialErr := net.DialTimeout("unix", socket, 200*time.Millisecond); dialErr == nil {
			_ = connection.Close()
			return cmd, dir, socket, nil
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			_ = os.RemoveAll(dir)
			return nil, "", "", fmt.Errorf("the derived-model sidecar did not listen on %s within 15s", socket)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startCollector runs the collector binary on the corpus, on a free local
// port, with the MCP server on.
//
// It must never reach a cluster. The collector probes whatever cluster its
// environment gives it credentials for, so the process gets an environment
// built here from nothing: no inherited variable, KUBECONFIG pointing at the
// null device, and no in-cluster service variables. And it fails closed: if
// the collector does not say it is serving files only, it is killed and the
// run stops before any tool is called.
func startCollector(ctx context.Context, binary, bundle string, c corpus) (*fixtureCollector, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	sidecar, sidecarDir, socket, err := startSidecar(bundle)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(binary)
	cmd.Env = []string{
		"PORT=" + port,
		"SNAPSHOT_DIR=" + c.SnapshotDir,
		"OVS_BONDS_DIR=" + c.OVSBondsDir,
		"FRR_BGP_DIR=" + c.FRRBGPDir,
		"HOST_ROUTES_DIR=" + c.HostRoutesDir,
		"NETWORK_CONFIG_DIR=" + c.NetworkConfigDir,
		"COLLECTOR_MODELS_SOCKET=" + socket,
		"COLLECTOR_MCP_ENABLED=true",
		"COLLECTOR_MCP_AUTH_MODE=gateway",
		"COLLECTOR_LOG_LEVEL=info",
		"KUBECONFIG=" + os.DevNull,
	}
	stopSidecar := func() {
		_ = sidecar.Process.Kill()
		_, _ = sidecar.Process.Wait()
		_ = os.RemoveAll(sidecarDir)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stopSidecar()
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		stopSidecar()
		return nil, fmt.Errorf("start %s: %w (build it with `make eval-collector` in collector/)", binary, err)
	}
	collector := &fixtureCollector{URL: "http://127.0.0.1:" + port + "/mcp", cmd: cmd, sidecar: sidecar, dir: sidecarDir, logs: &lockedBuffer{}}

	mode := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			collector.logs.add(line)
			for _, marker := range []string{logFixturesOnly, logLiveProbing} {
				if strings.Contains(line, marker) {
					select {
					case mode <- marker:
					default:
					}
				}
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()

	select {
	case marker := <-mode:
		if marker != logFixturesOnly {
			collector.Stop()
			return nil, errors.New("the collector started with live probing on: it found cluster credentials. Refusing to run evals against a cluster")
		}
	case <-time.After(15 * time.Second):
		collector.Stop()
		return nil, fmt.Errorf("the collector did not report its mode within 15s. Its output:\n%s", collector.logs.String())
	case <-ctx.Done():
		collector.Stop()
		return nil, ctx.Err()
	}

	deadline := time.Now().Add(15 * time.Second)
	for {
		connection, dialErr := net.DialTimeout("tcp", "127.0.0.1:"+port, 200*time.Millisecond)
		if dialErr == nil {
			_ = connection.Close()
			return collector, nil
		}
		if time.Now().After(deadline) {
			collector.Stop()
			return nil, fmt.Errorf("the collector did not listen on port %s within 15s. Its output:\n%s", port, collector.logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (c *fixtureCollector) Stop() {
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_, _ = c.cmd.Process.Wait()
	}
	if c.sidecar != nil && c.sidecar.Process != nil {
		_ = c.sidecar.Process.Kill()
		_, _ = c.sidecar.Process.Wait()
	}
	if c.dir != "" {
		_ = os.RemoveAll(c.dir)
	}
}

func freePort() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	return port, err
}

type lockedBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (b *lockedBuffer) add(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, line)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}

// connectMCP opens an MCP client session to the collector's /mcp.
func connectMCP(ctx context.Context, url string) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "ovn-recon-evals", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: url}, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", url, err)
	}
	return session, nil
}

// toolResultText is the text of a tool result as an MCP client hands it to a
// model: its text content blocks, in order.
func toolResultText(result *mcp.CallToolResult) string {
	parts := []string{}
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}
