package e2eseed

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/datadir"
	"github.com/CallHarborMCP/callharbor/internal/storage"
)

// Environment names read by the command when a flag is not given.
const (
	EnvDataDir = "CALLHARBOR_DATA_DIR"
	EnvOwners  = "E2ESEED_OWNERS"
)

// Exit codes. A usage error exits 2, so a script can tell it from a failed run.
const (
	ExitOK    = 0
	ExitFail  = 1
	ExitUsage = 2
)

// ownerList collects repeated --owner flags.
type ownerList []string

func (o *ownerList) String() string { return strings.Join(*o, ",") }

func (o *ownerList) Set(v string) error {
	*o = append(*o, v)
	return nil
}

// Run executes one seeding run and returns its exit code. The manifest is
// written to stdout as JSON; diagnostics go to stderr. Its inputs are
// parameters, so the whole command can be tested without a process.
func Run(args []string, getenv func(string) string, stdout, stderr io.Writer, now func() time.Time) int {
	fs := flag.NewFlagSet("e2eseed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "data directory holding "+datadir.DatabaseFile+" (default $"+EnvDataDir+")")
	token := fs.String("token", "", "letters or digits placed in every seeded recipient")
	var owners ownerList
	fs.Var(&owners, "owner", "existing username to seed; repeat for each owner")
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "e2eseed: unexpected argument %q\n", fs.Arg(0))
		return ExitUsage
	}

	dir := *dataDir
	if dir == "" {
		dir = getenv(EnvDataDir)
	}
	if dir == "" {
		_, _ = fmt.Fprintln(stderr, "e2eseed: --data-dir or "+EnvDataDir+" is required")
		return ExitUsage
	}
	if len(owners) == 0 {
		fromEnv, err := ownersFromEnv(getenv(EnvOwners))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "e2eseed: %v\n", err)
			return ExitUsage
		}
		owners = fromEnv
	}
	if *token == "" {
		_, _ = fmt.Fprintln(stderr, "e2eseed: --token is required")
		return ExitUsage
	}

	man, err := SeedDataDir(context.Background(), dir, owners, *token, now())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "e2eseed: %v\n", err)
		return ExitFail
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(man); err != nil {
		_, _ = fmt.Fprintf(stderr, "e2eseed: write manifest: %v\n", err)
		return ExitFail
	}
	return ExitOK
}

// SeedDataDir opens the existing database in dir and seeds it. It refuses a
// directory with no database, and a database whose schema is not current.
// Seeding never migrates: the server owns migrations.
func SeedDataDir(ctx context.Context, dir string, owners []string, token string, now time.Time) (Manifest, error) {
	path := filepath.Join(dir, datadir.DatabaseFile)
	if _, err := os.Stat(path); err != nil {
		return Manifest{}, fmt.Errorf("no database at %s: %w", path, err)
	}
	store, err := storage.Open(ctx, path)
	if err != nil {
		return Manifest{}, fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = store.Close() }()
	if err := requireSchema(ctx, store); err != nil {
		return Manifest{}, err
	}
	return Seed(ctx, store, Options{Usernames: owners, Token: token, Now: now})
}

// requireSchema refuses a database that has no migrations applied. It reads the
// version only; it never writes to a database it does not own.
func requireSchema(ctx context.Context, store *storage.Store) error {
	v, err := store.ReadSchemaVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if v == 0 {
		return errors.New("database has no schema; start the server once to migrate it")
	}
	return nil
}

// ownersFromEnv reads the owner list from a JSON array of usernames.
func ownersFromEnv(raw string) ([]string, error) {
	if raw == "" {
		return nil, errors.New("--owner is required (or set " + EnvOwners + ")")
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil, fmt.Errorf("%s must be a JSON array of usernames: %w", EnvOwners, err)
	}
	return names, nil
}
