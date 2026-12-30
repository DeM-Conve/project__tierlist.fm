package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	app          = "tierlist.fm"
	format       = 1 // of the archives; an older .sql.gz is format 0
	preRestore   = "pre-restore"
	manifestName = "backup-info.txt"
	dumpName     = "db.sql"
	userTable    = "public.app_user" // the core user-data table, counted into user_rows
	stampLayout  = "20060102-150405"
)

// --- list -----------------------------------------------------------------------------

type archive struct {
	name    string // relative to BACKUP_DIR
	size    int64
	created time.Time
	tag     string
}

var (
	archivePattern  = regexp.MustCompile(`^` + regexp.QuoteMeta(app) + `-(?:([a-z0-9-]+)-)?([0-9]{8}-[0-9]{6})\.tar\.gz$`)
	oldStampPattern = regexp.MustCompile(`-([0-9]{8}-[0-9]{6})\.sql\.gz$`)
	oldDailyPattern = regexp.MustCompile(`^daily/.*-([0-9]{8})\.sql\.gz$`)
)

// parseStamp reads a local time from a file name; false if there is no such time.
func parseStamp(stamp string) (time.Time, bool) {
	t, err := time.ParseInLocation(stampLayout, stamp, time.Local)
	return t, err == nil && t.Format(stampLayout) == stamp
}

// regularFiles are the files (no links or folders) directly in the backup folder's sub.
func (p *program) regularFiles(sub string) (files []fs.FileInfo) {
	entries, _ := os.ReadDir(p.dir + "/" + sub) // no folder, no backups
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			files = append(files, info)
		}
	}
	return files
}

// listArchives is this format's archives, newest first.
func (p *program) listArchives() (list []archive) {
	for _, f := range p.regularFiles("") {
		m := archivePattern.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		if created, ok := parseStamp(m[2]); ok {
			list = append(list, archive{f.Name(), f.Size(), created, m[1]})
		}
	}
	newestFirst(list)
	return list
}

// listOld is the backups from before this format, newest first.
func (p *program) listOld() (list []archive) {
	for _, sub := range []string{"", "last/", "daily/", "weekly/", "monthly/"} {
		for _, f := range p.regularFiles(sub) {
			if !strings.HasSuffix(f.Name(), ".sql.gz") || strings.HasPrefix(f.Name(), ".") {
				continue
			}
			a := archive{name: sub + f.Name(), size: f.Size(), created: f.ModTime()}
			stamp := ""
			if m := oldStampPattern.FindStringSubmatch(a.name); m != nil {
				stamp = m[1]
			} else if m := oldDailyPattern.FindStringSubmatch(a.name); m != nil {
				stamp = m[1] + "-000000"
			}
			if t, ok := parseStamp(stamp); ok {
				a.created = t
			}
			if strings.Contains(f.Name(), "-"+preRestore+"-") {
				a.tag = preRestore
			}
			list = append(list, a)
		}
	}
	newestFirst(list)
	return list
}

func newestFirst(list []archive) {
	sort.Slice(list, func(i, j int) bool {
		if a, b := list[i].created.Unix(), list[j].created.Unix(); a != b {
			return a > b
		}
		return list[i].name > list[j].name
	})
}

func (p *program) listAll() []archive { return append(p.listArchives(), p.listOld()...) }

// path of a backup. Not filepath.Join, which reads "link/../x" differently than the kernel.
func (p *program) path(name string) string { return p.dir + "/" + name }

// resolve turns a name (relative to BACKUP_DIR) or "latest" into the name `list` gives it.
func (p *program) resolve(given string) (string, error) {
	if given == "latest" {
		for _, a := range p.listAll() {
			if a.tag != preRestore {
				return a.name, nil
			}
		}
		return "", fail(exitFailed, "no backups in %s", p.dir)
	}
	name := strings.TrimPrefix(given, p.dir+"/")
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
		return "", fail(exitUsage, "give the archive's name relative to the backup folder: '%s'", given)
	}
	if info, err := os.Stat(p.path(name)); err != nil || !info.Mode().IsRegular() {
		return "", fail(exitFailed, "no such backup: %s (see: backup list)", name)
	}
	// "./x" and links too: retention protects a restored archive by its real name.
	dir, err := realPath(p.dir)
	if err != nil {
		return "", err
	}
	file, err := realPath(p.path(name))
	if err != nil {
		return "", err
	}
	return filepath.Rel(dir, file)
}

func realPath(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

// --- reading --------------------------------------------------------------------------

// readTarGz calls each with every regular file in the archive, then reads on to the end of
// the gzip data: only there is its checksum checked, and a damaged end noticed.
func readTarGz(path string, each func(h *tar.Header, r io.Reader) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if err := each(h, tr); err != nil {
			return err
		}
	}
	_, err = io.Copy(io.Discard, gz)
	return err
}

// readGzip writes the unpacked file to w.
func readGzip(path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, gz)
	return err
}

// manifest is the text of a backup-info.txt.
type manifest string

func readManifest(r io.Reader) (manifest, error) {
	b, err := io.ReadAll(io.LimitReader(r, 1<<20))
	return manifest(b), err
}

func (m manifest) lines() []string { return strings.Split(string(m), "\n") }

// get is the key's first value, "" if it has none.
func (m manifest) get(key string) string {
	for _, l := range m.lines() {
		if v, ok := strings.CutPrefix(l, key+"="); ok {
			return v
		}
	}
	return ""
}

var wholeNumber = regexp.MustCompile(`^[0-9]+$`)

// contents is what an archive says about its data without loading it.
type contents struct {
	dumpSize int64  // -1 if it has no dump
	userRows string // "unknown" if the manifest doesn't say
}

// inspect fails if the archive can't be read to its end or has no manifest.
func (p *program) inspect(name string) (c contents, err error) {
	c.dumpSize = -1
	err = readTarGz(p.path(name), func(h *tar.Header, r io.Reader) error {
		switch h.Name {
		case dumpName:
			c.dumpSize = h.Size
		case manifestName:
			m, err := readManifest(r)
			if err != nil {
				return err
			}
			if strings.TrimSpace(string(m)) == "" {
				return errors.New("empty " + manifestName)
			}
			if c.userRows = m.get("user_rows"); !wholeNumber.MatchString(c.userRows) {
				c.userRows = "unknown"
			}
		}
		return nil
	})
	if err == nil && c.userRows == "" {
		err = errors.New("no " + manifestName)
	}
	return c, err
}

// tableRows is a table, named as pg_dump quoted it, and its rows in a dump.
type tableRows struct {
	name string
	rows int64
}

// scanDump counts the rows of every table (its COPY block, one line per row) and reports
// whether the dump ends with pg_dump's end marker.
func scanDump(path string) (tables []tableRows, complete bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	// A row can be longer than any buffer: only the start of each line is looked at. No
	// COPY line is near this size (1600 columns of 63 bytes at most).
	r := bufio.NewReaderSize(f, 1<<20)
	var lastLines [5]bool // whether each of the last lines holds the marker
	inside := false
	for n := 0; ; n++ {
		line, more, err := r.ReadLine()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
		text := string(line[:min(len(line), 1<<18)])
		for more {
			if _, more, err = r.ReadLine(); err != nil {
				return nil, false, err
			}
		}
		lastLines[n%len(lastLines)] = strings.Contains(text, "PostgreSQL database dump complete")
		switch {
		case inside && text == `\.`:
			inside = false
		case inside:
			tables[len(tables)-1].rows++
		case strings.HasPrefix(text, "COPY ") && strings.HasSuffix(text, " FROM stdin;"):
			name := strings.TrimSuffix(strings.TrimPrefix(text, "COPY "), " FROM stdin;")
			name, _, _ = strings.Cut(name, " (") // the columns
			tables, inside = append(tables, tableRows{name: name}), true
		}
	}
	for _, marker := range lastLines {
		complete = complete || marker
	}
	return tables, complete, nil
}

// dump is an archive's checked dump, unpacked.
type dump struct {
	path   string
	format int
	tables []tableRows
}

// unpack checks an archive and unpacks its dump. A bad archive is exit 3.
func (p *program) unpack(name string) (*dump, error) {
	if err := p.workdir(); err != nil {
		return nil, err
	}
	f, err := os.Open(p.path(name))
	if errors.Is(err, fs.ErrPermission) {
		return nil, fail(exitFailed, "%s is not readable by uid %d - fix its owner or PUID", name, os.Getuid())
	}
	if err != nil {
		return nil, err
	}
	f.Close()

	d := &dump{path: filepath.Join(p.work, "check.sql")}
	switch {
	case strings.HasSuffix(name, ".tar.gz"):
		d.format, err = p.unpackTarGz(name, d.path)
	case strings.HasSuffix(name, ".sql.gz"):
		if err = writeFile(d.path, func(w io.Writer) error { return readGzip(p.path(name), w) }); err != nil {
			err = fail(exitBadArchive, "%s is not a valid .gz file (damaged or cut short?): %v", name, err)
		}
	default:
		err = fail(exitBadArchive, "%s: unknown backup type (want .tar.gz or an older .sql.gz)", name)
	}
	if err != nil {
		return nil, err
	}
	var complete bool
	if d.tables, complete, err = scanDump(d.path); err != nil {
		return nil, err
	}
	if !complete {
		return nil, fail(exitBadArchive, "%s is incomplete (no end-of-dump marker)", name)
	}
	if len(d.tables) == 0 {
		return nil, fail(exitBadArchive, "%s holds no tables - is it a %s backup?", name, app)
	}
	return d, nil
}

// unpackTarGz writes the archive's db.sql to target and checks the manifest and checksums.
func (p *program) unpackTarGz(name, target string) (int, error) {
	bad := func(msg string, a ...any) (int, error) {
		return 0, fail(exitBadArchive, "%s"+msg, append([]any{name}, a...)...)
	}
	var info manifest
	hasInfo := false
	sums := map[string]string{} // of the files at the top of the archive
	err := readTarGz(p.path(name), func(h *tar.Header, r io.Reader) error {
		file := filepath.Clean(h.Name)
		sum := sha256.New()
		var err error
		switch file {
		case manifestName:
			hasInfo = true
			info, err = readManifest(r)
		case dumpName:
			err = writeFile(target, func(w io.Writer) error {
				_, err := io.Copy(io.MultiWriter(w, sum), r)
				return err
			})
		default:
			_, err = io.Copy(sum, r)
		}
		sums[file] = fmt.Sprintf("%x", sum.Sum(nil))
		return err
	})
	if err != nil {
		return bad(" is not a readable .tar.gz (damaged or cut short?): %v", err)
	}
	if !hasInfo {
		return bad(" has no %s", manifestName)
	}
	version := info.get("format")
	if !wholeNumber.MatchString(version) {
		return bad(": bad format '%s' in %s", version, manifestName)
	}
	if a := info.get("app"); a != app {
		return bad(" is a backup of '%s', not %s", a, app)
	}
	number, err := strconv.Atoi(version)
	if err != nil || number > format {
		return bad(" has format %s; this version understands up to %d - update the app first", version, format)
	}
	if info.get("db") != "postgres" {
		return bad(": db is not postgres")
	}
	hasDumpSum := false
	for _, l := range info.lines() {
		l, ok := strings.CutPrefix(l, "sha256.")
		if !ok {
			continue
		}
		path, want, _ := strings.Cut(l, "=")
		if path == "" || strings.Contains(path, "/") || strings.HasPrefix(path, "..") {
			return bad(": bad path '%s' in %s", path, manifestName)
		}
		got, ok := sums[path]
		if !ok {
			return bad(": %s is missing", path)
		}
		if got != want {
			return bad(": %s does not match its checksum", path)
		}
		hasDumpSum = hasDumpSum || path == dumpName
	}
	if !hasDumpSum {
		return bad(": no checksum for %s", dumpName)
	}
	return number, nil
}

// --- writing --------------------------------------------------------------------------

// writeFile creates path (mode 0600) with what write puts in it.
func writeFile(path string, write func(io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	err = write(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// createArchive dumps the live database into a new archive and returns its name. The archive
// gets its name only once it is complete, read back and on disk.
func (p *program) createArchive(tag string) (string, error) {
	if err := p.workdir(); err != nil {
		return "", err
	}
	if tag != "" {
		tag += "-"
	}
	var now time.Time
	var name string
	for {
		now = time.Now()
		name = app + "-" + tag + now.Format(stampLayout) + ".tar.gz"
		if _, err := os.Stat(p.path(name)); err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	logf("==> Dumping database '%s' to %s", p.db, name)
	sql := filepath.Join(p.work, "create.sql")
	defer os.Remove(sql)
	if err := p.dumpDatabase(sql); err != nil {
		return "", fail(exitFailed, "pg_dump failed")
	}
	tables, complete, err := scanDump(sql)
	if err != nil {
		return "", err
	}
	if !complete {
		return "", fail(exitFailed, "the dump looks incomplete - not keeping it")
	}
	var users int64
	for _, t := range tables {
		if t.name == userTable {
			users += t.rows
		}
	}
	sum := sha256.New()
	if err := copyFrom(sql, sum); err != nil {
		return "", err
	}
	info := fmt.Sprintf("format=%d\napp=%s\napp_version=%s\ncreated=%s\ndb=postgres\nschema_version=%s\ntag=%s\nuser_rows=%d\nsha256.%s=%x\n",
		format, app, env("APP_VERSION", "unknown"), now.Format("2006-01-02T15:04:05-07:00"), p.schemaVersion(),
		strings.TrimSuffix(tag, "-"), users, dumpName, sum.Sum(nil))

	partial := p.path("." + name + ".partial")
	err = writeTarGz(partial, info, sql, now)
	if err == nil {
		err = readGzip(partial, io.Discard)
	}
	if err == nil {
		err = p.ctx.Err()
	}
	if err == nil {
		err = os.Rename(partial, p.path(name))
	}
	if err != nil {
		os.Remove(partial)
		return "", fail(exitFailed, "could not write %s: %v", p.path(name), err)
	}
	size := int64(0)
	if f, err := os.Stat(p.path(name)); err == nil {
		size = f.Size()
	}
	logf("==> Backup done: %s (%d KiB)", name, (size+1023)/1024)
	return name, nil
}

func copyFrom(path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

// writeTarGz writes an archive of the manifest and the dump, synced to disk.
func writeTarGz(path, info, sql string, made time.Time) error {
	dumpInfo, err := os.Stat(sql)
	if err != nil {
		return err
	}
	return writeFile(path, func(w io.Writer) error {
		gz := gzip.NewWriter(w)
		tw := tar.NewWriter(gz)
		header := func(name string, size int64) *tar.Header {
			return &tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: made, Uid: os.Getuid(), Gid: os.Getgid()}
		}
		if err := tw.WriteHeader(header(manifestName, int64(len(info)))); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, info); err != nil {
			return err
		}
		if err := tw.WriteHeader(header(dumpName, dumpInfo.Size())); err != nil {
			return err
		}
		if err := copyFrom(sql, tw); err != nil {
			return err
		}
		if err := tw.Close(); err != nil {
			return err
		}
		if err := gz.Close(); err != nil {
			return err
		}
		return w.(*os.File).Sync()
	})
}
