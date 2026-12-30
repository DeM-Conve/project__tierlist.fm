// Command backup takes, lists, checks and restores Tierlist.fm's backups (see usage).
// It runs in the backup image, next to pg_dump, psql, pg_isready and supercronic.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	_ "time/tzdata" // TZ works even in an image without zone files
)

const usage = `Tierlist.fm backups, backup contract v1 (one archive per backup, flat folder).

  backup create [--tag <tag>]   take a backup now, then retention; prints the archive's name
  backup list                   name<TAB>size_bytes<TAB>created_utc<TAB>tag, newest first
  backup verify <name>          check an archive and load it into a scratch database
  backup restore <name|latest>  verify, safety backup (tag pre-restore), swap it in
  backup run                    the scheduler: create + retention on BACKUP_SCHEDULE
                                (a tick with no user data yet skips both)

An archive is <BACKUP_DIR>/tierlist.fm-[<tag>-]YYYYmmdd-HHMMSS.tar.gz holding
backup-info.txt (the manifest) and db.sql (plain pg_dump --no-owner --no-privileges).
The manifest's user_rows is the number of rows in app_user (the signed-in accounts).
Older backups (*.sql.gz from scripts/backup.sh or postgres-backup-local, also under
last/ daily/ weekly/ monthly/) still list, verify and restore, as format 0.

Connects with the libpq variables PGHOST, PGPORT, PGUSER, PGPASSWORD and PGDATABASE.
Settings: BACKUP_SCHEDULE (@hourly), BACKUP_KEEP_LAST (3), BACKUP_KEEP_HOURS,
BACKUP_KEEP_DAYS, BACKUP_KEEP_WEEKS, BACKUP_KEEP_MONTHS (all 0 = off), TZ, APP_VERSION.
Messages go to stderr; stdout carries only the results above. Exit codes: 0 ok, 1 failed,
2 usage, 3 verify failed (nothing changed), 4 restore failed and was rolled back.
create, the scheduled create and restore (each with its retention) take
<BACKUP_DIR>/.backup.lock (flock) and wait for each other, so they never run at the same time.`

// The program's exit codes besides 0.
const (
	exitFailed     = 1
	exitUsage      = 2
	exitBadArchive = 3
	exitRolledBack = 4
)

// exitError ends the program with a code; an empty message has been logged already.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func fail(code int, format string, a ...any) error {
	return &exitError{code, fmt.Sprintf(format, a...)}
}

func logf(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// program is one run of the command.
type program struct {
	ctx  context.Context // cancelled by Ctrl-C or SIGTERM, until a restore starts its swap
	out  io.Writer       // results only
	dir  string          // BACKUP_DIR
	db   string          // the live database
	work string          // temporary files, removed at the end
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	p := &program{ctx: context.Background(), out: os.Stdout, dir: env("BACKUP_DIR", "/backups"), db: env("PGDATABASE", "yt")}
	defer func() {
		if p.work != "" {
			os.RemoveAll(p.work)
		}
	}()
	err := p.command(args)
	if err == nil {
		return 0
	}
	if p.ctx.Err() != nil {
		err = fail(exitFailed, "interrupted - the database was not changed")
	}
	var exit *exitError
	if !errors.As(err, &exit) {
		exit = &exitError{exitFailed, err.Error()}
	}
	if exit.msg != "" {
		logf("backup: %s", exit.msg)
	}
	return exit.code
}

func usageError() error {
	logf("%s", usage)
	return &exitError{code: exitUsage}
}

func (p *program) command(args []string) error {
	if len(args) == 0 {
		return usageError()
	}
	name, args := args[0], args[1:]
	switch name {
	case "create":
		return p.create(args)
	case "list":
		if len(args) != 0 {
			return usageError()
		}
		for _, a := range p.listAll() {
			fmt.Fprintf(p.out, "%s\t%d\t%s\t%s\n", a.name, a.size, a.created.UTC().Format("2006-01-02T15:04:05Z"), a.tag)
		}
		return nil
	case "verify":
		if len(args) != 1 {
			return usageError()
		}
		return p.verify(args[0])
	case "restore":
		if len(args) != 1 {
			return usageError()
		}
		return p.restore(args[0])
	case "run":
		if len(args) != 0 {
			return usageError()
		}
		return p.schedule()
	case "scheduled":
		return p.scheduled()
	case "-h", "--help", "help":
		logf("%s", usage)
		return nil
	}
	logf("backup: unknown command '%s'", name)
	return usageError()
}

var tagPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

func (p *program) create(args []string) error {
	tag := ""
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == "--tag":
			if len(args) == 0 {
				return usageError()
			}
			tag, args = args[0], args[1:]
		case strings.HasPrefix(arg, "--tag="):
			tag = strings.TrimPrefix(arg, "--tag=")
		case arg == "-h" || arg == "--help":
			logf("%s", usage)
			return nil
		default:
			logf("backup create: unknown argument %s", arg)
			return usageError()
		}
	}
	if tag != "" && !tagPattern.MatchString(tag) {
		return fail(exitUsage, "a tag is lowercase letters, digits and dashes: '%s'", tag)
	}
	if tag == preRestore {
		return fail(exitUsage, "the tag pre-restore is reserved for restore's safety backup")
	}
	unlock, err := p.lock()
	if err != nil {
		return err
	}
	defer unlock()
	p.handleSignals()
	if err := p.waitForDatabase(); err != nil {
		return err
	}
	name, err := p.createArchive(tag)
	if err != nil {
		return err
	}
	fmt.Fprintln(p.out, name)
	p.retain(name, "")
	return nil
}

// scheduled is what the schedule runs: create, then retention - neither while the app has
// no user data yet (a create by hand still makes one, with user_rows=0).
func (p *program) scheduled() error {
	unlock, err := p.lock()
	if err != nil {
		return err
	}
	defer unlock()
	p.handleSignals()
	if err := p.waitForDatabase(); err != nil {
		return err
	}
	if p.hasNoUsers() {
		logf("no user data yet - skipping scheduled backup")
		return nil
	}
	name, err := p.createArchive("")
	if err != nil {
		return err
	}
	p.retain(name, "")
	return nil
}

// schedule becomes supercronic (same process, so it gets the container's signals).
func (p *program) schedule() error {
	schedule := env("BACKUP_SCHEDULE", "@hourly")
	supercronic, err := exec.LookPath("supercronic")
	if err != nil {
		return err
	}
	if err := p.workdir(); err != nil {
		return err
	}
	tab := filepath.Join(p.work, "crontab")
	if err := os.WriteFile(tab, []byte(schedule+" backup scheduled\n"), 0o600); err != nil {
		return err
	}
	logf("==> %s backups: '%s' into %s (keep %s in all; extra: %s hours, %s daily, %s weekly, %s monthly)",
		app, schedule, p.dir, env("BACKUP_KEEP_LAST", "3"), env("BACKUP_KEEP_HOURS", "0"),
		env("BACKUP_KEEP_DAYS", "0"), env("BACKUP_KEEP_WEEKS", "0"), env("BACKUP_KEEP_MONTHS", "0"))
	return syscall.Exec(supercronic, []string{"supercronic", "-passthrough-logs", tab}, os.Environ())
}

func (p *program) workdir() (err error) {
	if p.work == "" {
		p.work, err = os.MkdirTemp("", "backup-")
	}
	return err
}

// handleSignals makes Ctrl-C and SIGTERM stop the running step and clean up. Called after
// lock, so that they still end a program that only waits for the lock.
func (p *program) handleSignals() {
	p.ctx, _ = signal.NotifyContext(p.ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// lock lets one create, retention or restore run at a time: the scheduler, a one-off
// container and hl share the backup folder. Waits for the lock.
func (p *program) lock() (unlock func(), err error) {
	if err := os.MkdirAll(p.dir, 0o777); err != nil {
		return nil, err
	}
	const writable = 2 // W_OK
	if syscall.Access(p.dir, writable) != nil {
		return nil, fail(exitFailed, "%s is not writable by uid %d - set PUID/PGID to the folder's owner", p.dir, os.Getuid())
	}
	path := p.dir + "/.backup.lock"
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		return nil, err
	}
	for err = syscall.EINTR; err == syscall.EINTR; {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	}
	if err != nil {
		f.Close()
		return nil, fail(exitFailed, "could not lock %s: %v", path, err)
	}
	return func() { f.Close() }, nil
}
