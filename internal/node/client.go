package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// ErrUnreachable matches (errors.Is) every failure to talk to the node, as
// opposed to a refusal the node answered with. Whether what was asked
// happened is then unknown.
var ErrUnreachable = errors.New("node unreachable")

// sshOptions make ssh fail rather than ask, and notice a dead connection
// within a minute.
var sshOptions = []string{
	"-o", "BatchMode=yes",
	"-o", "ConnectTimeout=10",
	"-o", "ServerAliveInterval=15",
	"-o", "ServerAliveCountMax=3",
}

// sshFailed is ssh's own exit status, apart from the remote command's.
const sshFailed = 255

// Client talks to one node.
type Client struct {
	Config store.NodeConfig
	// Cluster is the hub's id, which the node checks.
	Cluster string
}

// Dial is the client of w's node. It connects to nothing yet.
func Dial(w *store.Workspace, name string) (Client, error) {
	cfg, err := w.Node(name)
	if err != nil {
		return Client{}, observability.WrapError(observability.CodeNotFound, "reaching a node", err)
	}
	cluster, err := w.EnsureCluster("")
	if err != nil {
		return Client{}, err
	}
	return Client{Config: cfg, Cluster: cluster}, nil
}

// command is `ssh <node> mate node serve --root <root> <op>`, run by the
// user's login shell so that mate, herdr and the harnesses are on PATH as
// they are for a person.
func (c Client) command(ctx context.Context, op string) *exec.Cmd {
	binary := c.Config.Binary
	if binary == "" {
		binary = "mate"
	}
	remote := strings.Join([]string{"exec", quotePath(binary), "node", "serve", "--root", quote(c.Config.Root), op}, " ")
	args := append([]string{}, sshOptions...)
	args = append(args, "-T", c.Config.SSH, `exec "$SHELL" -lc `+quote(remote))
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.WaitDelay = time.Second
	return cmd
}

// quote makes s one word of a POSIX shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// quotePath is quote for a path that may start in the node's home.
func quotePath(s string) string {
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		return `"$HOME"/` + quote(rest)
	}
	return quote(s)
}

func (c Client) request(body any) ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Request{Protocol: Protocol, Cluster: c.Cluster, Body: raw})
}

// Call runs op on the node and reads its answer into out, which may be nil.
// A refusal of the node's is its own coded error; everything else is
// ErrUnreachable.
func (c Client) Call(ctx context.Context, op string, body, out any) error {
	req, err := c.request(body)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := c.command(runCtx, op)
	cmd.Stdin = bytes.NewReader(req)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return c.unreachable(op, err.Error(), err)
	}
	// The answer ends the call, not the end of the connection: a program
	// the node started and left running may hold that open.
	var answer []byte
	_ = readFrames(stdout, func(data []byte) error {
		answer = data
		return io.EOF
	})
	if answer != nil {
		cancel()
	}
	runErr := cmd.Wait()
	if answer != nil {
		var resp Response
		if err := json.Unmarshal(answer, &resp); err != nil {
			return c.unreachable(op, "its answer could not be read", err)
		}
		return c.read(resp, out)
	}
	if ctx.Err() != nil {
		runErr = ctx.Err()
	}
	return c.unreachable(op, why(runErr, stderr.String()), runErr)
}

func (c Client) read(resp Response, out any) error {
	if resp.Protocol != Protocol {
		return observability.NewError(observability.CodeStateConflict, fmt.Sprintf(
			"node %s speaks protocol %d and this mate %d: install the same mate on both", c.Config.Name, resp.Protocol, Protocol))
	}
	if resp.Error != "" {
		return observability.NewError(observability.Code(resp.Code), fmt.Sprintf("node %s: %s", c.Config.Name, resp.Error))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(resp.Body, out)
}

// why is one line on a run that gave no answer.
func why(err error, stderr string) string {
	last := ""
	for line := range strings.Lines(stderr) {
		if s := strings.TrimSpace(line); s != "" {
			last = s
		}
	}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == sshFailed:
		return "ssh: " + last
	case last != "":
		return last
	case err != nil:
		return err.Error()
	}
	return "it gave no answer"
}

func (c Client) unreachable(op, why string, cause error) error {
	err := ErrUnreachable
	if cause != nil {
		err = fmt.Errorf("%w: %w", ErrUnreachable, cause)
	}
	return observability.WrapError(observability.CodeRuntimeUnavailable,
		fmt.Sprintf("node %s (%s) did not answer %s: %s", c.Config.Name, c.Config.SSH, op, why), err)
}

// StreamSilence is how long a stream may say nothing, heartbeats included,
// before the hub takes the node for lost.
const StreamSilence = 3 * HeartbeatEvery

// Stream follows req's Crews, handing each frame to fn, until ctx ends, the
// connection does, the node is silent for silence, or fn returns an error.
func (c Client) Stream(ctx context.Context, req SyncRequest, silence time.Duration, fn func(Frame) error) error {
	body, err := c.request(req)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := c.command(ctx, OpStream)
	// Standard input stays open: its end is how the node learns that the
	// hub is gone.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return c.unreachable(OpStream, err.Error(), err)
	}
	var silent atomic.Bool
	watchdog := time.AfterFunc(silence, func() { silent.Store(true); cancel() })
	defer watchdog.Stop()
	_, werr := stdin.Write(append(body, '\n'))
	var fnErr error
	if werr == nil {
		fnErr = readFrames(stdout, func(data []byte) error {
			// Applying a record may fetch a branch: that is not the
			// node's silence.
			watchdog.Stop()
			defer watchdog.Reset(silence)
			var resp Response
			if err := json.Unmarshal(data, &resp); err != nil {
				return err
			}
			var f Frame
			if err := c.read(resp, &f); err != nil {
				return err
			}
			return fn(f)
		})
	}
	cancel()
	_ = stdin.Close()
	waitErr := cmd.Wait()
	switch {
	case fnErr != nil:
		return fnErr
	case silent.Load():
		return c.unreachable(OpStream, fmt.Sprintf("no heartbeat for %s", silence), nil)
	}
	return c.unreachable(OpStream, why(waitErr, stderr.String()), nil)
}

// readFrames hands fn every marked line of r. The end of r is not an error.
func readFrames(r io.Reader, fn func([]byte) error) error {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil
		}
		if data, ok := strings.CutPrefix(line, marker); ok {
			if err := fn([]byte(data)); err != nil {
				return err
			}
		}
	}
}

// RepoURL is dir of the node as git reaches it.
func (c Client) RepoURL(dir string) string { return c.Config.SSH + ":" + dir }

// GitEnv makes git reach the node by the same ssh.
func (c Client) GitEnv() []string {
	return []string{
		"GIT_SSH_COMMAND=ssh " + strings.Join(sshOptions, " "),
		"GIT_SSH_VARIANT=ssh",
	}
}
