package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/CallHarborMCP/callharbor/internal/app"
	"github.com/CallHarborMCP/callharbor/internal/backup"
	"github.com/CallHarborMCP/callharbor/internal/config"
	"github.com/CallHarborMCP/callharbor/internal/keyrotate"
	"github.com/CallHarborMCP/callharbor/internal/observability"
	"github.com/CallHarborMCP/callharbor/internal/secrets"
)

const usage = `usage:
  callharbor [serve]                 run the server (default)
  callharbor backup --out <dir> [--retention-days N]
                                     write a verified backup into <dir>
  callharbor restore --from <dir>    restore a backup into an empty data directory
  callharbor rotate-key --new-key-file <path>
                                     re-encrypt secrets and recordings under a new master key
`

// Exit codes. Usage errors exit 2, so scripts can tell a bad command from a
// failed operation.
const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// run dispatches one command and returns its exit code. It takes its inputs as
// parameters, so the dispatch is testable without starting a process.
func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return serveOrFail(getenv, stderr)
	}
	switch args[0] {
	case "serve":
		if len(args) > 1 {
			_, _ = fmt.Fprint(stderr, usage)
			return exitUsage
		}
		return serveOrFail(getenv, stderr)
	case "backup":
		return runBackup(args[1:], getenv, stdout, stderr)
	case "restore":
		return runRestore(args[1:], getenv, stdout, stderr)
	case "rotate-key":
		return runRotateKey(args[1:], getenv, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "callharbor: unknown command %q\n%s", args[0], usage)
		return exitUsage
	}
}

func serveOrFail(getenv func(string) string, stderr io.Writer) int {
	if err := serve(getenv); err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		return exitFail
	}
	return exitOK
}

// serve starts the HTTP server and runs until a signal or a fatal error.
func serve(getenv func(string) string) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}

	logger := observability.NewLogger(os.Stdout, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	return app.Run(ctx, cfg, logger, ln)
}

func runBackup(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "directory that receives the finished backup")
	retention := fs.Int("retention-days", 0, "days to keep finished backups; overrides CALLHARBOR_BACKUP_RETENTION_DAYS")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "callharbor: backup takes no positional arguments\n")
		return exitUsage
	}
	if *out == "" {
		_, _ = fmt.Fprintf(stderr, "callharbor: backup requires --out <dir>\n")
		return exitUsage
	}
	// fs.Visit reports only flags the caller set, so --retention-days 0 is
	// refused as out of range rather than mistaken for "not given".
	retentionGiven := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "retention-days" {
			retentionGiven = true
		}
	})
	if retentionGiven && (*retention < config.MinRetentionDays || *retention > config.MaxRetentionDays) {
		_, _ = fmt.Fprintf(stderr, "callharbor: --retention-days must be between %d and %d\n", config.MinRetentionDays, config.MaxRetentionDays)
		return exitUsage
	}

	// backup reads the same environment as the server, so a bad setting stops
	// it with the same message.
	cfg, err := config.Load(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		return exitFail
	}
	if retentionGiven {
		cfg.Retention.BackupDays = *retention
	}
	master, err := loadOptionalMasterKey(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		return exitFail
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sum, err := backup.Create(ctx, backup.Options{
		DataDir:       cfg.DataDir,
		OutDir:        absPath(*out),
		RetentionDays: cfg.Retention.BackupDays,
		Master:        master,
		Now:           time.Now,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		// A prune failure still leaves a finished backup; report it as success
		// with the error, so the operator can see both.
		if sum.Backup != "" {
			printSummary(stdout, sum)
		}
		return exitFail
	}
	printSummary(stdout, sum)
	return exitOK
}

func runRestore(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "finished backup directory to restore")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "callharbor: restore takes no positional arguments\n")
		return exitUsage
	}
	if *from == "" {
		_, _ = fmt.Fprintf(stderr, "callharbor: restore requires --from <dir>\n")
		return exitUsage
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		return exitFail
	}
	master, err := loadOptionalMasterKey(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		return exitFail
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sum, err := backup.Restore(ctx, backup.RestoreOptions{
		BackupDir: absPath(*from),
		DataDir:   cfg.DataDir,
		Master:    master,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		return exitFail
	}
	printSummary(stdout, sum)
	return exitOK
}

// runRotateKey re-encrypts the data directory under the key in --new-key-file.
// The current key comes from the same environment the server reads. The command
// refuses while the server runs, so it must be stopped first.
func runRotateKey(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rotate-key", flag.ContinueOnError)
	fs.SetOutput(stderr)
	newKeyFile := fs.String("new-key-file", "", "file holding the new base64-encoded 32-byte master key")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "callharbor: rotate-key takes no positional arguments\n")
		return exitUsage
	}
	if *newKeyFile == "" {
		_, _ = fmt.Fprintf(stderr, "callharbor: rotate-key requires --new-key-file <path>\n")
		return exitUsage
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		return exitFail
	}
	oldKey, err := secrets.LoadMasterKey(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: current master key: %v\n", err)
		return exitFail
	}
	newKey, err := secrets.ReadMasterKeyFile(absPath(*newKeyFile))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: new master key: %v\n", err)
		return exitFail
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sum, err := keyrotate.Rotate(ctx, keyrotate.Options{
		DataDir: cfg.DataDir,
		OldKey:  oldKey,
		NewKey:  newKey,
		Now:     time.Now,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "callharbor: %v\n", err)
		_, _ = fmt.Fprintln(stderr, "callharbor: the rotation did not finish. Run rotate-key again with the same two keys to resume.")
		return exitFail
	}
	printSummary(stdout, sum)
	_, _ = fmt.Fprintln(stdout, "Rotation complete. Next: replace the master key file with the new key, keep the old key until every pre-rotation backup has expired, take a fresh backup, then start the server.")
	return exitOK
}

// loadOptionalMasterKey returns the master key, or nil when none is configured.
// A key that is set but malformed is an error, not a silent absence.
func loadOptionalMasterKey(getenv func(string) string) ([]byte, error) {
	key, err := secrets.LoadMasterKey(getenv)
	if errors.Is(err, secrets.ErrNoMasterKey) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return key, nil
}

// absPath resolves a user-supplied directory to an absolute path, so the
// backup code, which requires absolute paths, can take a relative --out.
func absPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

func printSummary(w io.Writer, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(w, string(data))
}
