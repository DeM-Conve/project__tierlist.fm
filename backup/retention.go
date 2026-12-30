package main

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// removeFile is replaced by a test.
var removeFile = os.Remove

// keepSetting reads a BACKUP_KEEP_* number; one too big to matter is capped.
func keepSetting(name, fallback string) (int, bool) {
	v := env(name, fallback)
	if !wholeNumber.MatchString(v) {
		return 0, false
	}
	const most = 999999999
	if n, err := strconv.Atoi(v); err == nil && n < most {
		return n, true
	}
	return most, true
}

// retain runs after every new backup. It keeps BACKUP_KEEP_LAST archives in all, tagged and
// pre-restore ones included: the new one, the one just restored, the one with the most user
// data (the newest of equals), all three whatever BACKUP_KEEP_LAST is, and the next newest.
// Optional additions (0 = off): every archive younger than BACKUP_KEEP_HOURS, and the newest
// one per day / ISO week / month for the newest BACKUP_KEEP_DAYS days, _WEEKS weeks and
// _MONTHS months that have backups.
//
// It never deletes created (the archive just made, counted as the newest whatever the clock
// says), restored (if any), an archive it can't read (it may be the only copy of something;
// not counted) or older-format files. It only warns: the backup itself is fine.
func (p *program) retain(created, restored string) {
	last, ok1 := keepSetting("BACKUP_KEEP_LAST", "3")
	hours, ok2 := keepSetting("BACKUP_KEEP_HOURS", "0")
	days, ok3 := keepSetting("BACKUP_KEEP_DAYS", "0")
	weeks, ok4 := keepSetting("BACKUP_KEEP_WEEKS", "0")
	months, ok5 := keepSetting("BACKUP_KEEP_MONTHS", "0")
	if !(ok1 && ok2 && ok3 && ok4 && ok5) {
		logf("!! Retention skipped: BACKUP_KEEP_LAST/_HOURS/_DAYS/_WEEKS/_MONTHS must be whole numbers")
		return
	}

	var newest *archive
	var others []archive // newest first
	fullest, most := "", int64(0)
	readable := map[string]bool{}
	for _, a := range p.listArchives() {
		c, err := p.inspect(a.name)
		if err != nil || c.dumpSize < 0 {
			logf("!! Retention: %s can't be read (damaged, or not yours?) - keeping it; check it yourself", a.name)
			continue
		}
		readable[a.name] = true
		// How much user data: the size of the dump. user_rows counts only accounts, so after a
		// data loss a near-empty database still "has data", but its dump is small.
		data := c.dumpSize
		if c.userRows == "0" {
			data = 0
		}
		// On a tie the new archive wins, then the newest.
		if data > most || (a.name == created && data > 0 && data == most) {
			fullest, most = a.name, data
		}
		if a.name == created {
			a := a
			newest = &a
		} else {
			others = append(others, a)
		}
	}
	if newest == nil {
		logf("!! Retention skipped: the new %s is missing or can't be read", created)
		return
	}
	archives := append([]archive{*newest}, others...)

	keep := map[string]bool{created: true}
	if fullest != "" {
		keep[fullest] = true
	}
	// Counted before the other places are filled; an old-format or unreadable one takes none.
	if readable[restored] {
		keep[restored] = true
	}
	for _, a := range archives { // the next newest fill the other places
		if len(keep) >= last {
			break
		}
		keep[a.name] = true
	}

	now := time.Now().Unix()
	perDay, perWeek, perMonth := newPeriods(days), newPeriods(weeks), newPeriods(months)
	for _, a := range archives {
		if hours > 0 && now-a.created.Unix() < int64(hours)*3600 {
			keep[a.name] = true
		}
		year, week := a.created.ISOWeek()
		// Each is asked every time: it also notes the period as having its newest.
		day := perDay.keepsNewest(a.created.Format("2006-01-02"))
		inWeek := perWeek.keepsNewest(strconv.Itoa(year) + "-" + strconv.Itoa(week))
		month := perMonth.keepsNewest(a.created.Format("2006-01"))
		if keep[a.name] || day || inWeek || month {
			continue
		}
		logf("==> Retention: deleting %s", a.name)
		if err := removeFile(p.path(a.name)); err != nil && !os.IsNotExist(err) {
			logf("!! Retention: could not delete %s - the backup itself is fine (%s)", a.name, strings.TrimSpace(err.Error()))
		}
	}
}

// periods keeps the newest archive of each of the newest `left` days, weeks or months.
type periods struct {
	left int
	seen map[string]bool
}

func newPeriods(n int) *periods { return &periods{left: n, seen: map[string]bool{}} }

// keepsNewest is asked with archives newest first.
func (p *periods) keepsNewest(period string) bool {
	if p.seen[period] {
		return false
	}
	p.seen[period] = true
	if p.left == 0 {
		return false
	}
	p.left--
	return true
}
