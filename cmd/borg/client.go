package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/cubes"
	"github.com/dakra/borg/internal/githook"
)

// client talks to one cube's vinculum over its Unix socket.
type client struct {
	socket string
	http   *http.Client
}

// inDrone reports whether this process runs in a drone's terminal. A drone
// is given its vinculum's socket and reaches no other cube.
func inDrone() bool { return os.Getenv("BORG_SOCKET") != "" }

// errQueenOnly refuses a command that never reaches a vinculum, when it is
// run in a drone's terminal.
var errQueenOnly = errors.New("this command is the Queen's; a drone cannot run it")

// resolveCube finds a cube in the Queen's list: the named one, else the one
// BORG_CUBE names, else the default.
func resolveCube(cube string) (string, cubes.Cube, error) {
	reg, err := cubes.Load()
	if err != nil {
		return "", cubes.Cube{}, err
	}
	if cube == "" {
		cube = os.Getenv("BORG_CUBE")
	}
	return reg.Resolve(cube)
}

// connect returns a client for the cube: in a drone's terminal the drone's
// own cube, anywhere else the named or default one. A vinculum that does not
// run is started, and the call waits up to wait for it to answer.
func connect(cube string, wait time.Duration) (*client, error) {
	if inDrone() {
		if cube != "" {
			return nil, errors.New("a drone reaches only its own cube")
		}
		c := newClient(os.Getenv("BORG_SOCKET"))
		if c.up() {
			return c, nil
		}
		return c, c.waitUp(wait, c.startOwn())
	}
	name, entry, err := resolveCube(cube)
	if err != nil {
		return nil, err
	}
	c := newClient(cubes.SocketPath(entry.Home))
	if c.up() {
		return c, nil
	}
	exited, err := startVinculum(name, entry.Home)
	if err != nil {
		return nil, err
	}
	return c, c.waitUp(wait, exited)
}

// startOwn starts the vinculum a drone belongs to, when the cube's home is
// on this machine. It returns nil when it started nothing.
func (c *client) startOwn() <-chan error {
	name, entry, err := resolveCube("")
	if err != nil || cubes.SocketPath(entry.Home) != c.socket {
		return nil
	}
	exited, _ := startVinculum(name, entry.Home)
	return exited
}

func newClient(socket string) *client {
	return &client{
		socket: socket,
		http: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
		}},
	}
}

func (c *client) up() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return c.call(ctx, "GET", "/v1/status", nil, nil) == nil
}

// waitUp waits until the vinculum answers. exited, when not nil, reports
// why the vinculum this command started has ended; another command's may
// still come up, so the wait goes on for a moment.
func (c *client) waitUp(wait time.Duration, exited <-chan error) error {
	deadline := time.Now().Add(wait)
	var why error
	for {
		if c.up() {
			return nil
		}
		if time.Now().After(deadline) {
			if why != nil {
				return fmt.Errorf("the vinculum did not start: %w", why)
			}
			return fmt.Errorf("the vinculum at %s does not answer", c.socket)
		}
		select {
		case why = <-exited:
			exited = nil
			if soon := time.Now().Add(2 * time.Second); soon.Before(deadline) {
				deadline = soon
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// startVinculum starts a cube's vinculum as a process of its own that
// outlives this command. Its output goes to vinculum.log in the cube's home.
// The returned channel reports when that process ends, with the last error
// in the log since its start, or else with where the log is.
func startVinculum(cube, home string) (<-chan error, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	log := filepath.Join(home, "vinculum.log")
	logFile, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()
	before, err := logFile.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, "vinculum", "--cube", cube)
	cmd.Dir = home
	cmd.Env = queenEnv(os.Environ())
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the vinculum: %w", err)
	}
	exited := make(chan error, 1)
	go func() {
		cmd.Wait()
		exited <- lastError(log, before)
	}()
	return exited, nil
}

// lastError returns the last error that a borg process printed to the file
// at path, from the offset from on, or else an error that names the file.
func lastError(path string, from int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	said, _ := io.ReadAll(io.NewSectionReader(f, from, 1<<20))
	for _, line := range slices.Backward(strings.Split(string(said), "\n")) {
		if why, ok := strings.CutPrefix(line, "borg: "); ok {
			return errors.New(why)
		}
	}
	return fmt.Errorf("see %s", path)
}

// queenEnv returns an environment without what marks a drone's terminal, so
// that a vinculum started from one does not take itself for a drone, and
// runs git as the Queen does.
func queenEnv(environ []string) []string {
	var out []string
	for _, kv := range githook.Strip(environ) {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "REX_BLOCK", "BORG_SOCKET", "BORG_CUBE", "BORG_DRONE":
		default:
			out = append(out, kv)
		}
	}
	return out
}

// post sends one request and returns the HTTP status it was answered with,
// whatever that is. An answer of 200 is decoded into out.
func (c *client) post(ctx context.Context, path string, in, out any) (int, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://borg"+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK && out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return 0, err
		}
	}
	return res.StatusCode, nil
}

// call sends one request. in and out may be nil.
func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	res, err := c.send(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// send returns the response to a request that succeeded; the caller closes
// its body. A response that reports an error is returned as that error.
func (c *client) send(ctx context.Context, method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://borg"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set(api.BlockHeader, os.Getenv("REX_BLOCK"))
	req.Header.Set(api.DroneHeader, os.Getenv("BORG_DRONE"))
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		defer res.Body.Close()
		var e api.Error
		if json.NewDecoder(res.Body).Decode(&e) != nil || e.Error == "" {
			return nil, fmt.Errorf("the vinculum answered %s", res.Status)
		}
		return nil, errors.New(e.Error)
	}
	return res, nil
}
