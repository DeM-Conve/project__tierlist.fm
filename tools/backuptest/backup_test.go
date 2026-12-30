// Package backuptest tests backup/backup with stub psql / pg_dump / pg_isready and
// fake archives in a temporary folder; no Docker or database. The stubs are this
// test binary under those names. Needs bash, GNU date, tar and flock.
//
//	go -C tools test ./...
package backuptest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "psql":
		os.Exit(psql(os.Args[1:]))
	case "pg_dump":
		os.Exit(pgDump(os.Args[1:]))
	case "pg_isready":
		os.Exit(0)
	case "rm":
		os.Exit(rm(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// --- the stubs: a "database" is a file in $DBS holding its dump -------------------

var (
	datname  = regexp.MustCompile(`FROM pg_database WHERE datname = '([^']*)'`)
	createDB = regexp.MustCompile(`^CREATE DATABASE "([^"]*)"`)
	dropDB   = regexp.MustCompile(`^DROP DATABASE IF EXISTS "([^"]*)"`)
	renameDB = regexp.MustCompile(`^ALTER DATABASE "([^"]*)" RENAME TO "([^"]*)"`)
)

// copyRows is the number of rows in each COPY block of a dump, in order.
func copyRows(dump []byte) (tables []string, rows []int) {
	inside := false
	for _, l := range strings.Split(string(dump), "\n") {
		switch {
		case strings.HasPrefix(l, "COPY "):
			tables, rows, inside = append(tables, strings.Fields(l)[1]), append(rows, 0), true
		case l == `\.`:
			inside = false
		case inside:
			rows[len(rows)-1]++
		}
	}
	return
}

func psql(args []string) int {
	dbs := os.Getenv("DBS")
	var db, query, file string
	for i := 0; i < len(args)-1; i++ {
		switch args[i] {
		case "-d":
			db = args[i+1]
		case "-c":
			query += args[i+1] + "\n"
		case "-f":
			file = args[i+1]
		}
	}
	path := func(name string) string { return filepath.Join(dbs, name) }
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil || os.WriteFile(path(db), b, 0o600) != nil {
			return 1
		}
		return 0
	}
	if query == "" {
		b, _ := io.ReadAll(os.Stdin)
		query = string(b)
	}
	read := func() ([]string, []int) {
		b, _ := os.ReadFile(path(db))
		return copyRows(b)
	}
	invalid := func(name string) bool {
		b, _ := os.ReadFile(path(name))
		return bytes.HasPrefix(b, []byte("INVALID\n"))
	}
	for _, q := range strings.Split(query, "\n") {
		// Postgres refuses every ALTER of an invalid database.
		if strings.HasPrefix(q, `ALTER DATABASE "yt" `) && invalid("yt") {
			return 3
		}
		if m := datname.FindStringSubmatch(q); m != nil && strings.HasPrefix(q, "SELECT 1") {
			if os.Getenv("FAIL_QUERY") != "" {
				return 2
			}
			if _, err := os.Stat(path(m[1])); err == nil {
				fmt.Println(1)
			}
		} else if m != nil && strings.HasPrefix(q, "SELECT datconnlimit") {
			if invalid(m[1]) {
				fmt.Println(-2)
			} else if _, err := os.Stat(path(m[1])); err == nil {
				fmt.Println(-1)
			}
		} else if m := createDB.FindStringSubmatch(q); m != nil {
			if os.WriteFile(path(m[1]), nil, 0o600) != nil {
				return 1
			}
		} else if m := dropDB.FindStringSubmatch(q); m != nil {
			os.Remove(path(m[1]))
		} else if m := renameDB.FindStringSubmatch(q); m != nil {
			if os.Rename(path(m[1]), path(m[2])) != nil {
				return 3
			}
		} else if strings.Contains(q, "to_regclass") {
			fmt.Println("t")
		} else if strings.HasPrefix(q, "SELECT 1, count(*) FROM ") {
			// FAIL_ROWS: the swapped-in database does not check out.
			if os.Getenv("FAIL_ROWS") == db {
				return 1
			}
			_, rows := read()
			for i, n := range rows {
				fmt.Println(i+1, n)
			}
		} else if strings.Contains(q, "count(*) FROM public.app_user") {
			tables, rows := read()
			n := 0
			for i, t := range tables {
				if t == "public.app_user" {
					n = rows[i]
				}
			}
			fmt.Println(n)
		}
	}
	return 0
}

func pgDump(args []string) int {
	var db, out string
	for i := 0; i < len(args)-1; i++ {
		switch args[i] {
		case "-d":
			db = args[i+1]
		case "-f":
			out = args[i+1]
		}
	}
	if os.Getenv("FAIL_DUMP") != "" {
		os.WriteFile(out, []byte("partial\n"), 0o600)
		return 1
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("DBS"), db))
	if err != nil || bytes.HasPrefix(b, []byte("INVALID\n")) || os.WriteFile(out, b, 0o600) != nil {
		return 1
	}
	return 0
}

// rm refuses to delete the file named in FAIL_RM.
func rm(args []string) int {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if filepath.Base(a) == os.Getenv("FAIL_RM") || os.RemoveAll(a) != nil {
			return 1
		}
	}
	return 0
}

// --- the fixture ------------------------------------------------------------------

type env struct {
	t              *testing.T
	dir, dbs, path string
	script         string
	stderr         string
	made           int
}

func setup(t *testing.T) *env {
	t.Helper()
	tmp := t.TempDir()
	e := &env{t: t, dir: filepath.Join(tmp, "backups"), dbs: filepath.Join(tmp, "dbs")}
	bin := filepath.Join(tmp, "bin")
	for _, d := range []string{e.dir, e.dbs, bin} {
		e.must(os.MkdirAll(d, 0o755))
	}
	self, err := os.Executable()
	e.must(err)
	for _, name := range []string{"psql", "pg_dump", "pg_isready", "rm"} {
		e.must(os.Symlink(self, filepath.Join(bin, name)))
	}
	e.path = bin + string(os.PathListSeparator) + os.Getenv("PATH")
	e.script, err = filepath.Abs("../../backup/backup")
	e.must(err)
	return e
}

func (e *env) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

// backup runs the program with a clean environment plus extra, and checks its exit code.
func (e *env) backup(want int, extra []string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command("bash", append([]string{e.script}, args...)...)
	cmd.Env = append([]string{"PATH=" + e.path, "DBS=" + e.dbs, "BACKUP_DIR=" + e.dir}, extra...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	code := 0
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			e.t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	e.stderr = errOut.String()
	if code != want {
		e.t.Fatalf("backup %v: exit %d, want %d\n%s", args, code, want, e.stderr)
	}
	return strings.TrimSpace(out.String())
}

// dump is a database with users rows in app_user and other rows in another table.
func dump(users, other int) []byte {
	var b strings.Builder
	for _, t := range []struct {
		name string
		n    int
	}{{"public.app_user", users}, {"public.duel", other}} {
		fmt.Fprintf(&b, "COPY %s (id) FROM stdin;\n", t.name)
		for i := 1; i <= t.n; i++ {
			fmt.Fprintln(&b, i)
		}
		b.WriteString("\\.\n")
	}
	b.WriteString("-- PostgreSQL database dump complete\n")
	return []byte(b.String())
}

func (e *env) database(users, other int) {
	e.t.Helper()
	e.must(os.WriteFile(filepath.Join(e.dbs, "yt"), dump(users, other), 0o600))
}

// fake writes an archive made hoursAgo and returns its name; tag is "" or "<tag>-".
func (e *env) fake(tag string, hoursAgo, users, other int) string {
	e.t.Helper()
	name := "tierlist.fm-" + tag + time.Now().Add(-time.Duration(hoursAgo)*time.Hour).Format("20060102-150405") + ".tar.gz"
	sql := dump(users, other)
	info := fmt.Sprintf("format=1\napp=tierlist.fm\ndb=postgres\nuser_rows=%d\nsha256.db.sql=%x\n", users, sha256.Sum256(sql))
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name string
		data []byte
	}{{"backup-info.txt", []byte(info)}, {"db.sql", sql}} {
		e.must(tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o600, Size: int64(len(f.data))}))
		_, err := tw.Write(f.data)
		e.must(err)
	}
	e.must(tw.Close())
	e.must(gz.Close())
	e.must(os.WriteFile(filepath.Join(e.dir, name), buf.Bytes(), 0o600))
	return name
}

func (e *env) archives() (names []string) {
	e.t.Helper()
	entries, err := os.ReadDir(e.dir)
	e.must(err)
	for _, f := range entries {
		if f.Name() != ".backup.lock" {
			names = append(names, f.Name())
		}
	}
	return
}

// holds checks that the database matching glob is exactly dump(users, other).
func (e *env) holds(glob string, users, other int) {
	e.t.Helper()
	m, err := filepath.Glob(filepath.Join(e.dbs, glob))
	e.must(err)
	if len(m) != 1 {
		e.t.Fatalf("databases matching %s: %v\n%s", glob, m, e.stderr)
	}
	b, err := os.ReadFile(m[0])
	e.must(err)
	if !bytes.Equal(b, dump(users, other)) {
		e.t.Errorf("database %s holds\n%s\nwant %d users, %d others", glob, b, users, other)
	}
}

// --- the tests --------------------------------------------------------------------

func TestFailedDumpPublishesNothing(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	e.backup(1, []string{"FAIL_DUMP=1"}, "create")
	if a := e.archives(); len(a) != 0 {
		t.Errorf("left %v", a)
	}
}

// keeps checks that the folder holds exactly these files.
func (e *env) keeps(want ...string) {
	e.t.Helper()
	got := e.archives()
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		e.t.Errorf("kept %v\nwant %v\n%s", got, want, e.stderr)
	}
}

func TestRetentionKeepsTwoNewestAndMostData(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	big := e.fake("", 10, 1, 500)
	e.fake("", 9, 0, 900) // bigger, but no accounts: not user data
	e.fake("", 3, 1, 0)
	e.fake("before-upgrade-", 2, 1, 0) // tagged ones count too
	second := e.fake("pre-restore-", 1, 1, 0)
	e.keeps(big, second, e.backup(0, nil, "create", "--tag", "mine"))
}

func TestRetentionKeepsThirdNewestWhenMostDataIsNew(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	e.fake("", 4, 1, 0)
	e.fake("", 3, 1, 0)
	third, second := e.fake("", 2, 1, 0), e.fake("", 1, 1, 500)
	e.backup(0, nil, "scheduled")
	a := strings.Join(e.archives(), " ")
	if strings.Count(a, "tierlist.fm-") != 3 || !strings.Contains(a, third) || !strings.Contains(a, second) {
		t.Errorf("kept %v\n%s", a, e.stderr)
	}
}

func TestRetentionNeverDeletesTheNewArchive(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	for h := 1; h <= 4; h++ {
		e.fake("", -h, 1, 0) // made "later": the clock went back
	}
	e.keeps(e.backup(0, []string{"BACKUP_KEEP_LAST=1"}, "create"))
}

func TestRetentionAlwaysKeepsMostData(t *testing.T) {
	for _, last := range []string{"1", "2"} {
		t.Run(last, func(t *testing.T) {
			e := setup(t)
			e.database(1, 0)
			big := e.fake("", 5, 1, 500)
			e.fake("", 2, 1, 0)
			e.fake("", 1, 1, 0)
			e.keeps(big, e.backup(0, []string{"BACKUP_KEEP_LAST=" + last}, "create"))
		})
	}
}

func TestRetentionKeepsUnreadableArchives(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	big := e.fake("", 9, 1, 500)
	e.fake("", 8, 1, 0)
	cut, second := e.fake("", 2, 1, 900), e.fake("", 3, 1, 0)
	garbage := e.fake("", 1, 1, 900)
	path := filepath.Join(e.dir, cut)
	info, err := os.Stat(path)
	e.must(err)
	e.must(os.Truncate(path, info.Size()/2))
	e.must(os.WriteFile(filepath.Join(e.dir, garbage), []byte("not a gzip file"), 0o600))
	// They take no place from the good ones either.
	e.keeps(big, second, cut, garbage, e.backup(0, nil, "create"))
	for _, name := range []string{cut, garbage} {
		if !strings.Contains(e.stderr, name+" can't be read") {
			t.Errorf("no warning about %s:\n%s", name, e.stderr)
		}
	}
}

func TestRefusedDeleteDoesNotFailTheBackup(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	e.fake("", 5, 1, 0)
	stuck := e.fake("", 4, 1, 0) // deleted before the older one
	third, second := e.fake("", 2, 1, 0), e.fake("", 1, 1, 0)
	e.keeps(stuck, third, second, e.backup(0, []string{"FAIL_RM=" + stuck}, "create"))
	if !strings.Contains(e.stderr, "could not delete "+stuck) {
		t.Errorf("no warning:\n%s", e.stderr)
	}
}

func TestRetentionTouchesOnlyItsArchives(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	want := []string{"notes.txt", "tierlistfm-20200101-000000.sql.gz", "other-20200101-000000.tar.gz",
		"tierlist.fm-20200101.tar.gz", "tierlist.fm-20209999-000000.tar.gz"}
	for _, n := range want {
		e.must(os.WriteFile(filepath.Join(e.dir, n), nil, 0o600))
	}
	e.fake("", 4, 1, 0)
	e.fake("", 3, 1, 0)
	want = append(want, e.fake("", 2, 1, 5), e.fake("", 1, 1, 0))
	e.keeps(append(want, e.backup(0, nil, "create"))...)
}

func TestRetentionOptions(t *testing.T) {
	e := setup(t)
	e.database(1, 0)
	e.fake("", 200, 1, 0)
	want := []string{e.fake("", 5, 1, 0), e.fake("", 4, 1, 0), e.fake("", 3, 1, 0), e.fake("", 2, 1, 0)}
	want = append(want, e.backup(0, []string{"BACKUP_KEEP_HOURS=6"}, "create"))
	e.keeps(want...)
	// A bad value deletes nothing.
	e.keeps(append(want, e.backup(0, []string{"BACKUP_KEEP_LAST=x"}, "create", "--tag", "b"))...)
}

func TestRetentionNumbersThatBashMisreads(t *testing.T) {
	for set, want := range map[string]int{
		"BACKUP_KEEP_LAST=99999999999999999999": 11, "BACKUP_KEEP_HOURS=99999999999999999999": 11,
		"BACKUP_KEEP_LAST=08": 8, "BACKUP_KEEP_LAST=00": 2, "BACKUP_KEEP_HOURS=08": 3, "BACKUP_KEEP_DAYS=08": 9,
	} {
		t.Run(set, func(t *testing.T) {
			e := setup(t)
			e.database(1, 0)
			big := e.fake("", 24*10, 1, 500)
			for d := 1; d <= 9; d++ {
				e.fake("", 24*d, 1, 0)
			}
			e.backup(0, []string{set}, "create")
			if a := e.archives(); len(a) != want || a[0] != big || strings.Contains(e.stderr, "!!") {
				t.Errorf("want %d with %s, kept %v\n%s", want, big, a, e.stderr)
			}
		})
	}
}

func TestRestoreKeepsTheRestoredArchive(t *testing.T) {
	e := setup(t)
	e.database(1, 7)
	old, big := e.fake("", 9, 2, 3), e.fake("", 8, 1, 500)
	e.fake("", 2, 1, 0)
	e.fake("", 1, 1, 0)
	safety := e.backup(0, nil, "restore", old)
	e.keeps(old, big, safety)
	time.Sleep(1100 * time.Millisecond) // a later stamp than the safety backup's
	e.keeps(big, safety, e.backup(0, nil, "create"))
}

func TestRestoreByPathKeepsTheRestoredArchive(t *testing.T) {
	for _, prefix := range []string{"./", ".//./", "DIR/", "DIR/./"} {
		t.Run(prefix, func(t *testing.T) {
			e := setup(t)
			e.database(1, 7)
			old, big := e.fake("", 9, 2, 3), e.fake("", 8, 1, 500)
			e.fake("", 1, 1, 0)
			safety := e.backup(0, nil, "restore", strings.Replace(prefix, "DIR", e.dir, 1)+old)
			e.keeps(old, big, safety)
		})
	}
}

func TestFailuresDeleteNothing(t *testing.T) {
	e := setup(t)
	e.database(1, 7)
	want := []string{e.fake("", 5, 2, 3), e.fake("", 4, 1, 0), e.fake("", 3, 1, 0), e.fake("", 2, 1, 0)}
	first := want[0]
	e.backup(1, []string{"FAIL_DUMP=1"}, "create")
	e.keeps(want...)
	e.keeps(append(want, e.backup(4, []string{"FAIL_ROWS=yt"}, "restore", first))...)
}

func TestEmptyLatestIsRefused(t *testing.T) {
	e := setup(t)
	e.database(1, 9)
	full, empty := e.fake("", 2, 1, 5), e.fake("", 1, 0, 0)
	e.backup(2, nil, "restore", "latest")
	if !strings.Contains(e.stderr, full) {
		t.Errorf("does not name the backup with data:\n%s", e.stderr)
	}
	e.holds("yt", 1, 9)
	if a := e.archives(); len(a) != 2 {
		t.Errorf("refusal changed the folder: %v", a)
	}
	e.backup(0, nil, "restore", empty) // by name it restores
	e.holds("yt", 0, 0)
}

func TestEmptyLatestIsRefusedWhenOnlyAPreRestoreBackupHasData(t *testing.T) {
	for _, hoursAgo := range []int{1, 3} { // newer and older than the empty one
		e := setup(t)
		e.database(1, 9)
		e.fake("", 2, 0, 0)
		full := e.fake("pre-restore-", hoursAgo, 1, 5)
		e.backup(2, nil, "restore", "latest")
		if !strings.Contains(e.stderr, "newest backup with data is "+full) {
			t.Errorf("does not name the backup with data:\n%s", e.stderr)
		}
		e.holds("yt", 1, 9)
	}
}

func TestRestoreTakesASafetyBackup(t *testing.T) {
	e := setup(t)
	e.database(1, 7)
	safety := e.backup(0, nil, "restore", e.fake("", 1, 2, 3))
	if !strings.HasPrefix(safety, "tierlist.fm-pre-restore-") {
		t.Fatalf("safety backup %q\n%s", safety, e.stderr)
	}
	e.holds("yt", 2, 3)
	e.backup(0, nil, "restore", safety) // undo
	e.holds("yt", 1, 7)
}

func TestFailedRestoreRollsBack(t *testing.T) {
	e := setup(t)
	e.database(1, 7)
	safety := e.backup(4, []string{"FAIL_ROWS=yt"}, "restore", e.fake("", 1, 2, 3))
	e.holds("yt", 1, 7)
	if _, err := os.Stat(filepath.Join(e.dir, safety)); err != nil || safety == "" {
		t.Errorf("no safety backup after a rollback: %q", safety)
	}
}

func TestRestoreWithNoDatabase(t *testing.T) {
	e := setup(t)
	if safety := e.backup(0, nil, "restore", e.fake("", 1, 2, 3)); safety != "" {
		t.Errorf("safety backup %q of no database", safety)
	}
	e.holds("yt", 2, 3)
}

func TestRestoreOverUndumpableData(t *testing.T) {
	e := setup(t)
	e.database(1, 7)
	e.backup(0, []string{"FAIL_DUMP=1"}, "restore", e.fake("", 1, 2, 3))
	e.holds("yt_broken_*", 1, 7)
	e.holds("yt", 2, 3)
}

func TestFailedQueryStopsTheRestore(t *testing.T) {
	e := setup(t)
	e.database(1, 7)
	e.backup(1, []string{"FAIL_QUERY=1"}, "restore", e.fake("", 1, 2, 3))
	if !strings.Contains(e.stderr, "could not ask Postgres") {
		t.Errorf("read as 'no database':\n%s", e.stderr)
	}
	e.holds("yt", 1, 7)
}

func TestRestoreOverAnInvalidDatabase(t *testing.T) {
	e := setup(t)
	e.must(os.WriteFile(filepath.Join(e.dbs, "yt"), []byte("INVALID\n"), 0o600))
	if safety := e.backup(0, nil, "restore", e.fake("", 1, 2, 3)); safety != "" {
		t.Errorf("safety backup %q of an invalid database", safety)
	}
	e.holds("yt*", 2, 3) // and nothing is kept beside it
}
