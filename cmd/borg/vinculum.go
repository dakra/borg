package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dakra/borg/internal/api"
	"github.com/dakra/borg/internal/cubes"
	"github.com/dakra/borg/internal/githook"
	"github.com/dakra/borg/internal/harness"
	"github.com/dakra/borg/internal/home"
	"github.com/dakra/borg/internal/rex"
	"github.com/dakra/borg/internal/store"
	"github.com/dakra/borg/internal/vinculum"
)

const version = vinculum.Version

// maxSocketPath is the longest Unix socket path every supported system
// accepts.
const maxSocketPath = 100

// lockWait is how long a starting vinculum waits for the cube's lock.
const lockWait = 3 * time.Second

// askWait is the longest `borg ask` waits for an answer. It stays under the
// two minutes after which harnesses end a shell command.
const askWait = 100 * time.Second

// fakeHarnessEnv names the environment variable that holds the path of the
// stand-in harness, which tests start drones with as the harness "fake".
const fakeHarnessEnv = "BORG_FAKE_HARNESS"

func cmdVinculum(e *env, args []string) error {
	o := newOpts()
	cube := o.str("cube")
	rest, err := o.parse(args)
	if err != nil {
		return err
	}
	if inDrone() {
		return errQueenOnly
	}
	if len(rest) == 0 {
		return runVinculum(e, *cube)
	}
	name, entry, err := resolveCube(*cube)
	if err != nil {
		return err
	}
	c := newClient(cubes.SocketPath(entry.Home))
	switch rest[0] {
	case "status":
		var st api.Status
		if err := c.call(context.Background(), "GET", "/v1/status", nil, &st); err != nil {
			fmt.Fprintf(e.stdout, "the vinculum of cube %s is not running\n", name)
			return nil
		}
		fmt.Fprintf(e.stdout, "the vinculum of cube %s runs as process %d (borg %s)\n", st.Cube, st.PID, st.Version)
		return nil
	case "stop":
		if !c.up() {
			fmt.Fprintf(e.stdout, "the vinculum of cube %s is not running\n", name)
			return nil
		}
		var st api.Status
		if err := c.call(context.Background(), "POST", "/v1/stop", nil, &st); err != nil {
			return err
		}
		// Its process holds the cube's lock until it is gone.
		for deadline := time.Now().Add(10 * time.Second); syscall.Kill(st.PID, 0) == nil; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				return fmt.Errorf("the vinculum, process %d, did not stop", st.PID)
			}
		}
		return nil
	}
	return fmt.Errorf("unknown vinculum command %q", rest[0])
}

// sharedSubscriptions returns the subscriptions.toml of borg's config
// directory, which says what a cube's cube.toml leaves open.
func sharedSubscriptions() string {
	dir, err := cubes.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, home.SubscriptionsFile)
}

// runVinculum runs a cube's vinculum in the foreground until it is stopped.
func runVinculum(e *env, cube string) error {
	name, entry, err := resolveCube(cube)
	if err != nil {
		return err
	}
	h, err := home.Open(entry.Home)
	if err != nil {
		return err
	}
	socket := cubes.SocketPath(entry.Home)
	if len(socket) > maxSocketPath {
		return fmt.Errorf("%s is too long a path for a socket", socket)
	}

	// The lock is held for the life of the process: one vinculum per cube.
	// A vinculum that is stopping holds it a moment longer; one that
	// answers stays.
	lock, err := os.OpenFile(filepath.Join(entry.Home, "vinculum.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	for deadline := time.Now().Add(lockWait); syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil; time.Sleep(50 * time.Millisecond) {
		if newClient(socket).up() || time.Now().After(deadline) {
			return fmt.Errorf("the vinculum of cube %s already runs", name)
		}
	}

	terminals := &rex.Rex{}
	if err := terminals.Check(); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(entry.Home, "state.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}

	// Holding the lock means no vinculum listens on a socket left behind.
	os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer os.Remove(socket)
	if err := os.Chmod(socket, 0o600); err != nil {
		return err
	}

	hooks := h.Path("githooks")
	if err := githook.Write(hooks, self); err != nil {
		return err
	}

	// A drone finds its cube in the same list of cubes as the Queen, and
	// a vinculum it starts runs the same stand-in harness.
	droneEnv := map[string]string{}
	for _, name := range []string{cubes.ConfigDirEnv, fakeHarnessEnv} {
		if value := os.Getenv(name); value != "" {
			droneEnv[name] = value
		}
	}

	logger := log.New(e.stderr, "", log.LstdFlags)
	srv := &vinculum.Server{
		Cube:           name,
		Home:           h,
		Store:          st,
		Rex:            terminals,
		Reach:          func(host string) vinculum.Reach { return &rex.Rex{Server: host} },
		Adapters:       harness.Adapters(h.Path("harness"), os.Getenv(fakeHarnessEnv)),
		Shared:         sharedSubscriptions(),
		BorgBin:        self,
		Socket:         socket,
		GitHooks:       hooks,
		DroneEnv:       droneEnv,
		Log:            logger,
		RetireAfter:    3 * time.Second,
		RetireTimeout:  2 * time.Minute,
		ReconcileEvery: 15 * time.Second,
		DeliverEvery:   2 * time.Second,
		WakeRetry:      20 * time.Second,
		WakeTries:      3,
		PresenceFor:    90 * time.Second,
		AskWait:        askWait,
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	logger.Printf("vinculum of cube %s listens on %s", name, socket)
	err = srv.Serve(ctx, l)
	logger.Printf("vinculum of cube %s stopped", name)
	return err
}
