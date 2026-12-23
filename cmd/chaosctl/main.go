// Command chaosctl runs a seeded chaos experiment against a real Kairos
// cluster and checks the invariants in chaos/invariants (architecture §8).
//
//	chaosctl run -seed 1 -duration 10m -bin ./bin -pg postgres://kairos_migrator:...@localhost:5432/postgres
//
// It creates a fresh database, starts N kairos-server processes (each behind
// its own Postgres proxy), M worker processes and a load generator, registers
// the settlement and dunning workflows and two every-minute cron schedules.
// Then it injects faults on a schedule derived only from the seed:
//   - kill -9 a node, restarted 5-15 s later
//   - pause a node's scheduler for 15 s (zombie)
//   - 500 ms Postgres latency, or a Postgres cut, on one node
//   - kill -9 a worker mid-job, restarted 2-5 s later
//
// At the end it stops faults and load, lets cron catch up, waits for
// quiescence, runs each invariant query, and writes a report.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: chaosctl run [flags] | chaosctl worker [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = runChaos(context.Background(), os.Args[2:])
	case "worker":
		err = runWorker(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "chaosctl:", err)
		if errors.Is(err, errViolations) {
			os.Exit(3)
		}
		os.Exit(1)
	}
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// withUserDB returns raw with its user, password and database replaced.
func withUserDB(raw, user, password, db string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	u.User = url.UserPassword(user, password)
	u.Path = "/" + db
	return u.String(), nil
}

// viaProxy points a database URL at the proxy's address.
func viaProxy(raw, addr string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Host = addr
	return u.String()
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "localhost:5432"
	}
	if !strings.Contains(u.Host, ":") {
		return u.Host + ":5432"
	}
	return u.Host
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
