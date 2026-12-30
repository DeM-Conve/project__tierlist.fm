package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const backupRun = "run --rm --no-deps -T backup backup create"

// fake is a repo and a Docker that records what deploy runs.
type fake struct {
	d      *deployer
	calls  []string
	fail   string // a call containing this fails
	db     string // `ps -q db`
	served string
}

func newFake(t *testing.T) *fake {
	t.Helper()
	t.Setenv("COMPOSE_FILE", "")
	root := t.TempDir()
	assets := filepath.Join(root, "frontend", "dist", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "index-abc.js"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fake{db: "id\n", served: `<script src="/assets/index-abc.js">`}
	f.d = &deployer{root: root, out: io.Discard, run: func(c command) (string, error) {
		line := strings.Join(c.args, " ")
		for _, e := range c.env {
			line = e + " " + line
		}
		f.calls = append(f.calls, line)
		if f.fail != "" && strings.Contains(line, f.fail) {
			return "", errors.New("failed: " + line)
		}
		switch {
		case strings.Contains(line, "config --format json"):
			return `{"services":{"frontend":{"build":{"args":{"BASE_PATH":"/sub"}}},"backup":{"volumes":[{"type":"bind","source":"` +
				filepath.Join(root, "backups") + `","target":"/backups"}]}}}`, nil
		case strings.Contains(line, "ps --status running -q db"):
			return f.db, nil
		case strings.Contains(line, "wget"):
			return f.served, nil
		}
		return "", nil
	}}
	return f
}

// at is the index of the first call containing s, or -1.
func (f *fake) at(s string) int {
	for i, c := range f.calls {
		if strings.Contains(c, s) {
			return i
		}
	}
	return -1
}

func TestBackupBeforeDeploy(t *testing.T) {
	for _, target := range []string{"all", "frontend"} {
		f := newFake(t)
		if err := f.d.deploy(target); err != nil {
			t.Fatal(err)
		}
		build, backup, up := f.at("build backup"), f.at(backupRun), f.at("up -d --build")
		if build < 0 || backup < build || up < backup || f.at("vite build") > build {
			t.Errorf("%s: want tests, build backup, backup, up; got %q", target, f.calls)
		}
		if _, err := os.Stat(filepath.Join(f.d.root, "backups")); err != nil {
			t.Errorf("%s: backups folder not made: %v", target, err)
		}
		if f.at("BASE_PATH=/sub npx vite build") < 0 {
			t.Errorf("%s: built without the Compose BASE_PATH: %q", target, f.calls)
		}
		if only := f.at("up -d --build --no-deps frontend") >= 0; only != (target == "frontend") {
			t.Errorf("%s: frontend-only up = %v", target, only)
		}
		if target == "frontend" && (f.at("mvn") >= 0) {
			t.Errorf("frontend deploy ran the backend tests")
		}
	}
}

func TestNothingDeployedOnFailure(t *testing.T) {
	for _, fail := range []string{"config --format", "oxlint", "npm test", "vite build", "mvn",
		"ps --status running", "build backup", backupRun} {
		f := newFake(t)
		f.fail = fail
		if err := f.d.deploy("all"); err == nil {
			t.Errorf("%q failing: deploy succeeded", fail)
		}
		if f.at("up -d") >= 0 {
			t.Errorf("%q failing: deployed anyway: %q", fail, f.calls)
		}
	}
}

func TestNoRunningDbNoBackup(t *testing.T) {
	f := newFake(t)
	f.db = ""
	if err := f.d.deploy("frontend"); err != nil {
		t.Fatal(err)
	}
	if f.at(backupRun) >= 0 || f.at("up -d") < 0 {
		t.Errorf("want a deploy without a backup, got %q", f.calls)
	}
}

func TestStaleBundleFails(t *testing.T) {
	for _, served := range []string{`index-old.js`, ""} {
		f := newFake(t)
		f.served = served
		if err := f.d.deploy("frontend"); err == nil {
			t.Errorf("serving %q: deploy succeeded", served)
		}
	}
}
