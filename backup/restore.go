package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// --- Postgres, through its own client tools -----------------------------------------------

// tool prepares a Postgres client program. It never asks for a password (-w), and a Ctrl-C
// in the terminal doesn't reach it (its own process group): this program decides.
func tool(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

func psql(ctx context.Context, db string, args ...string) *exec.Cmd {
	cmd := tool(ctx, "psql", append([]string{"-X", "-q", "-w", "-v", "ON_ERROR_STOP=1", "-d", db}, args...)...)
	cmd.Env = append(os.Environ(), "PGOPTIONS=-c client_min_messages=warning")
	return cmd
}

func identifier(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func literal(s string) string    { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }

// query returns the statement's output, columns separated by a space.
func (p *program) query(db, sql string) (string, error) {
	out, err := psql(p.ctx, db, "-At", "-F", " ", "-c", sql).Output()
	return strings.TrimSpace(string(out)), err
}

// quietQuery is a query whose failure only means "unknown".
func (p *program) quietQuery(db, sql string) (string, error) {
	cmd := psql(p.ctx, db, "-At", "-c", sql)
	cmd.Stderr = nil
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// admin runs a statement in the postgres database, also after a Ctrl-C: these clean up.
func (p *program) admin(sql string) error {
	return psql(context.WithoutCancel(p.ctx), "postgres", "-c", sql).Run()
}

func (p *program) waitForDatabase() error {
	for i := 0; i < 30; i++ {
		if tool(p.ctx, "pg_isready", "-q", "-d", "postgres").Run() == nil {
			return nil
		}
		select {
		case <-p.ctx.Done():
			return p.ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fail(exitFailed, "the database at %s is not reachable - is the db service running?", env("PGHOST", "localhost"))
}

func (p *program) dumpDatabase(path string) error {
	return tool(p.ctx, "pg_dump", "-w", "--no-owner", "--no-privileges", "-d", p.db, "-f", path).Run()
}

func (p *program) schemaVersion() string {
	v, err := p.quietQuery(p.db, "SELECT version FROM flyway_schema_history WHERE success AND version IS NOT NULL ORDER BY installed_rank DESC LIMIT 1")
	if err != nil || v == "" {
		return "unknown"
	}
	return v
}

// hasNoUsers is true if the user table is empty or not there yet (the backend hasn't
// migrated), false if it can't tell.
func (p *program) hasNoUsers() bool {
	exists, err := p.quietQuery(p.db, "SELECT to_regclass("+literal(userTable)+") IS NOT NULL")
	if err != nil || exists != "t" {
		return err == nil && exists == "f"
	}
	n, err := p.quietQuery(p.db, "SELECT count(*) FROM "+userTable)
	return err == nil && n == "0"
}

func (p *program) dropDatabase(name string) error {
	return p.admin("DROP DATABASE IF EXISTS " + identifier(name) + " WITH (FORCE)")
}

func (p *program) allowConnections(name string) error {
	return p.admin("ALTER DATABASE " + identifier(name) + " WITH ALLOW_CONNECTIONS true")
}

// databaseExists: a failed query is not "no such database".
func (p *program) databaseExists(name string) (bool, error) {
	r, err := p.query("postgres", "SELECT 1 FROM pg_database WHERE datname = "+literal(name))
	if err != nil {
		return false, fail(exitFailed, "could not ask Postgres whether database '%s' exists", name)
	}
	return r == "1", nil
}

// load puts the dump into a new database of that name, replacing one that is there.
func (p *program) load(d *dump, name string) error {
	if err := p.dropDatabase(name); err != nil {
		return err
	}
	if err := p.admin("CREATE DATABASE " + identifier(name)); err != nil {
		return err
	}
	return psql(p.ctx, name, "--single-transaction", "-f", d.path).Run()
}

// rowsMatch checks that every table of the dump has as many rows in the database.
func (p *program) rowsMatch(d *dump, name string) bool {
	counts := make([]string, len(d.tables))
	for i, t := range d.tables {
		counts[i] = fmt.Sprintf("SELECT %d, count(*) FROM %s", i+1, t.name)
	}
	out, err := p.query(name, strings.Join(counts, " UNION ALL "))
	if err != nil {
		return false
	}
	actual := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		number, rows, _ := strings.Cut(l, " ")
		actual[number] = rows
	}
	match := true
	for i, t := range d.tables {
		got := actual[strconv.Itoa(i+1)]
		if got == strconv.FormatInt(t.rows, 10) {
			continue
		}
		if got == "" {
			got = "?"
		}
		logf("   %s: %d rows in the backup, %s in the database", t.name, t.rows, got)
		match = false
	}
	return match
}

// --- verify and restore -------------------------------------------------------------------

// checkInto checks a backup fully, leaving it loaded in database target.
func (p *program) checkInto(name, target string) (*dump, error) {
	d, err := p.unpack(name)
	if err != nil {
		return nil, err
	}
	logf("==> Loading %s into a scratch database to check it", name)
	if p.load(d, target) != nil {
		err = fail(exitBadArchive, "%s does not load into Postgres", name)
	} else if !p.rowsMatch(d, target) {
		err = fail(exitBadArchive, "%s: the loaded tables don't match the dump", name)
	}
	if err != nil {
		p.dropDatabase(target)
		return nil, err
	}
	return d, nil
}

func (p *program) verify(given string) error {
	p.handleSignals()
	name, err := p.resolve(given)
	if err != nil {
		return err
	}
	if err := p.waitForDatabase(); err != nil {
		return err
	}
	scratch := p.db + "_verify"
	d, err := p.checkInto(name, scratch)
	if err != nil {
		return err
	}
	if err := p.dropDatabase(scratch); err != nil {
		return fail(exitFailed, "could not drop the scratch database '%s'", scratch)
	}
	logf("==> %s is good (format %d, %d tables)", name, d.format, len(d.tables))
	return nil
}

// refuseEmptyLatest (contract section 5, step 0): "latest" with no user data is not restored
// while another backup, a pre-restore one too, has some - that takes its name.
func (p *program) refuseEmptyLatest(latest string) error {
	empty := func(name string) bool {
		if !strings.HasSuffix(name, ".tar.gz") {
			return false
		}
		c, err := p.inspect(name)
		return err == nil && c.userRows == "0"
	}
	if !empty(latest) {
		return nil
	}
	for _, a := range p.listAll() {
		if a.name != latest && !empty(a.name) {
			return fail(exitUsage, "latest (%s) has no user data; the newest backup with data is %s - restore it by name", latest, a.name)
		}
	}
	return nil
}

func (p *program) restore(given string) error {
	unlock, err := p.lock()
	if err != nil {
		return err
	}
	defer unlock()
	p.handleSignals()
	name, err := p.resolve(given)
	if err != nil {
		return err
	}
	if given == "latest" {
		if err := p.refuseEmptyLatest(name); err != nil {
			return err
		}
	}
	if err := p.waitForDatabase(); err != nil {
		return err
	}
	restored := p.db + "_restoring"
	d, err := p.checkInto(name, restored)
	if err != nil {
		return err
	}
	s := &swap{program: p, name: name, dump: d, restored: restored, old: p.db + "_before_restore"}
	if err := s.saveCurrent(); err != nil {
		p.dropDatabase(restored)
		return err
	}
	// From here on Ctrl-C is ignored: the swap finishes or rolls back.
	p.ctx = context.WithoutCancel(p.ctx)
	if err := s.swapIn(); err != nil {
		return err
	}
	if !p.rowsMatch(d, p.db) {
		return s.rollBack()
	}
	return s.finish()
}

// swap puts a checked, loaded backup in the live database's place.
type swap struct {
	*program
	name       string // the backup
	dump       *dump
	restored   string // the database it is loaded in
	old        string // what the live database is renamed to
	hasCurrent bool   // there was a live database
	keepOld    bool   // it could not be dumped, so it is kept
	safety     string // its safety backup, if any
}

// saveCurrent takes the safety backup of the live database.
func (s *swap) saveCurrent() error {
	// A DROP DATABASE that was cut short leaves a database Postgres can only drop.
	limit, _ := s.query("postgres", "SELECT datconnlimit FROM pg_database WHERE datname = "+literal(s.db))
	if limit == "-2" {
		logf("!! Database '%s' is invalid (an interrupted DROP DATABASE) - dropping it", s.db)
		if s.dropDatabase(s.db) != nil {
			return fail(exitFailed, "could not drop the invalid database '%s'", s.db)
		}
	}
	var err error
	if s.hasCurrent, err = s.databaseExists(s.db); err != nil {
		return err
	}
	if !s.hasCurrent {
		logf("==> There is no database '%s' now - no safety backup to take", s.db)
		return s.ctx.Err()
	}
	logf("==> Safety backup of the current data")
	s.safety, err = s.createArchive(preRestore)
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	if err != nil {
		// The current data can't be dumped (damaged?): keep the database itself instead.
		logf("backup: %v", err)
		s.keepOld = true
		s.old = s.db + "_broken_" + time.Now().Format("20060102150405")
		logf("!! The current data could not be dumped - keeping it as database '%s' instead", s.old)
	}
	return nil
}

func (s *swap) swapIn() error {
	logf("==> Swapping the restored database in (the old one is kept until the new one checks out)")
	live, restored, old := identifier(s.db), identifier(s.restored), identifier(s.old)
	if !s.hasCurrent {
		if s.admin("ALTER DATABASE "+restored+" RENAME TO "+live) != nil {
			return fail(exitFailed, "could not put the restored database in place (it is in '%s')", s.restored)
		}
		return nil
	}
	if !s.keepOld {
		if s.dropDatabase(s.old) != nil {
			return fail(exitFailed, "could not drop the leftover database '%s' - nothing was changed", s.old)
		}
	}
	// No new connections to the current database, end the open ones, then both renames in
	// one transaction: either both happen or neither does.
	cmd := psql(s.ctx, "postgres")
	cmd.Stdin = strings.NewReader(`ALTER DATABASE ` + live + ` WITH ALLOW_CONNECTIONS false;
SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname = ` + literal(s.db) + ` AND pid <> pg_backend_pid();
BEGIN;
ALTER DATABASE ` + live + ` RENAME TO ` + old + `;
ALTER DATABASE ` + restored + ` RENAME TO ` + live + `;
COMMIT;
`)
	cmd.Stdout = io.Discard
	if cmd.Run() != nil {
		s.allowConnections(s.db)
		s.dropDatabase(s.restored)
		return fail(exitFailed, "could not swap the restored database in (is something still connected?) - nothing was changed")
	}
	return nil
}

// finish ends a restore whose data checked out.
func (s *swap) finish() error {
	switch {
	case s.keepOld:
		logf("==> Restored %s (format %d). The old data is still in database '%s'", s.name, s.dump.format, s.old)
		logf("    (ALTER DATABASE %s WITH ALLOW_CONNECTIONS true; to look at it)", s.old)
	case s.hasCurrent:
		if s.dropDatabase(s.old) != nil {
			return fail(exitFailed, "restored %s, but could not drop the old database '%s' (safety backup: %s)", s.name, s.old, s.safety)
		}
		logf("==> Restored %s (format %d). Undo with: backup restore %s", s.name, s.dump.format, s.safety)
	default:
		logf("==> Restored %s (format %d).", s.name, s.dump.format)
	}
	if s.safety != "" {
		fmt.Fprintln(s.out, s.safety)
		// Only now that the restore worked: a rolled-back one deletes nothing.
		s.retain(s.safety, s.name)
	}
	return nil
}

// rollBack puts the old database back after the restored one did not check out.
func (s *swap) rollBack() error {
	logf("!! The restored database did not check out - rolling back")
	s.dropDatabase(s.db) // if it is still there, the rename below fails
	if s.hasCurrent {
		err := s.admin("ALTER DATABASE " + identifier(s.old) + " RENAME TO " + identifier(s.db))
		if err == nil {
			err = s.allowConnections(s.db)
		}
		if err != nil {
			hint := ""
			if s.safety != "" {
				hint = "; the safety backup is " + s.safety
			}
			return fail(exitFailed, "ROLLBACK FAILED: the old data is in database '%s'%s", s.old, hint)
		}
		if s.safety != "" {
			logf("==> Rolled back: the old data is in place (safety backup: %s)", s.safety)
			fmt.Fprintln(s.out, s.safety)
		} else {
			logf("==> Rolled back: the old data is in place")
		}
	} else {
		logf("==> Rolled back: there is no database '%s', as before", s.db)
	}
	return &exitError{code: exitRolledBack}
}
