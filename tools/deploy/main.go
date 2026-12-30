// Command deploy is the only way to deploy: every test must pass first, then the
// containers are rebuilt and the served bundle is checked. Any failure stops
// there - nothing more is deployed. From anywhere in the repo:
//
//	go -C tools run ./deploy            frontend + backend tests, then deploy both
//	go -C tools run ./deploy frontend   frontend tests, then redeploy the frontend only
//	                                    (keeps the backend session - no re-login)
//
// It acts on the same Compose project as `docker compose` run in the repo root:
// COMPOSE_PROJECT_NAME (or the older TIERLISTFM_PROJECT), COMPOSE_FILE (else
// docker-compose.yml) and COMPOSE_ENV_FILES (else .env), so a homelab tool's
// project and override file are deployed in place.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// command is one program to run. With capture its stdout is returned instead of shown.
type command struct {
	dir     string
	env     []string // added to the environment
	capture bool
	args    []string
}

type deployer struct {
	root string
	run  func(command) (string, error)
	out  io.Writer
	wait time.Duration // for the new containers, before the bundle check
}

func main() {
	if err := realMain(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "!!", err)
		os.Exit(1)
	}
}

func realMain(args []string) error {
	target := "all"
	switch {
	case len(args) == 1 && (args[0] == "frontend" || args[0] == "all"):
		target = args[0]
	case len(args) != 0:
		return errors.New("usage: deploy [frontend]")
	}
	root, err := findRoot()
	if err != nil {
		return err
	}
	if os.Getenv("COMPOSE_PROJECT_NAME") == "" && os.Getenv("TIERLISTFM_PROJECT") != "" {
		os.Setenv("COMPOSE_PROJECT_NAME", os.Getenv("TIERLISTFM_PROJECT"))
	}
	d := &deployer{root: root, run: execute, out: os.Stdout, wait: 2 * time.Second}
	return d.deploy(target)
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "docker-compose.yml")); err == nil {
			return dir, nil
		}
		if filepath.Dir(dir) == dir {
			return "", errors.New("no docker-compose.yml here or above - run this inside the repo")
		}
		dir = filepath.Dir(dir)
	}
}

func execute(c command) (string, error) {
	cmd := exec.Command(c.args[0], c.args[1:]...)
	cmd.Dir = c.dir
	cmd.Env = append(os.Environ(), c.env...)
	cmd.Stderr = os.Stderr
	var out strings.Builder
	cmd.Stdout = os.Stdout
	if c.capture {
		cmd.Stdout = &out
	}
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s: %w", strings.Join(c.args, " "), err)
	}
	return out.String(), nil
}

func composeArgs(args ...string) []string {
	base := []string{"docker", "compose"}
	if os.Getenv("COMPOSE_FILE") == "" {
		base = append(base, "-f", "docker-compose.yml")
	}
	return append(base, args...)
}

func (d *deployer) compose(args ...string) error {
	_, err := d.run(command{dir: d.root, args: composeArgs(args...)})
	return err
}

func (d *deployer) composeOutput(args ...string) (string, error) {
	out, err := d.run(command{dir: d.root, capture: true, args: composeArgs(args...)})
	return strings.TrimSpace(out), err
}

// config is what Compose resolves from the files and the environment.
type config struct {
	Services map[string]struct {
		Build struct {
			Args map[string]string `json:"args"`
		} `json:"build"`
		Volumes []struct {
			Type   string `json:"type"`
			Source string `json:"source"`
			Target string `json:"target"`
		} `json:"volumes"`
	} `json:"services"`
}

func (d *deployer) config() (config, error) {
	var c config
	out, err := d.composeOutput("config", "--format", "json")
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(out), &c); err != nil {
		return c, fmt.Errorf("reading `docker compose config`: %w", err)
	}
	return c, nil
}

func (d *deployer) say(format string, a ...any) { fmt.Fprintf(d.out, "==> "+format+"\n", a...) }

func (d *deployer) deploy(target string) error {
	cfg, err := d.config()
	if err != nil {
		return err
	}

	d.say("Frontend: lint, tests, build")
	// Built with the same sub-path as the image, so the bundle hashes compare below.
	frontend := filepath.Join(d.root, "frontend")
	env := []string{"BASE_PATH=" + cfg.Services["frontend"].Build.Args["BASE_PATH"]}
	for _, args := range [][]string{{"npx", "oxlint"}, {"npm", "test"}, {"npx", "vite", "build"}} {
		if _, err := d.run(command{dir: frontend, env: env, args: args}); err != nil {
			return err
		}
	}

	if target != "frontend" {
		d.say("Backend: unit + integration tests with coverage gate (needs Docker)")
		if err := d.testBackend(); err != nil {
			return err
		}
	}

	d.say("All tests passed - deploying")
	if err := d.backup(cfg); err != nil {
		return fmt.Errorf("no backup, so nothing was deployed: %w", err)
	}
	up := []string{"up", "-d", "--build"}
	if target == "frontend" {
		up = append(up, "--no-deps", "frontend")
	}
	if err := d.compose(up...); err != nil {
		return err
	}
	return d.checkBundle()
}

// backup gives every deploy a restore point, taken by this checkout's backup image
// (built first, so it is never a stale one). No running db means no data to save;
// if Docker can't say, that is an error and nothing is deployed.
func (d *deployer) backup(cfg config) error {
	db, err := d.composeOutput("ps", "--status", "running", "-q", "db")
	if err != nil || db == "" {
		return err
	}
	if err := d.compose("build", "backup"); err != nil {
		return err
	}
	// A folder Docker creates for the bind mount is root's; make it as you.
	for _, v := range cfg.Services["backup"].Volumes {
		if v.Target == "/backups" && v.Type == "bind" {
			if err := os.MkdirAll(v.Source, 0o755); err != nil {
				return err
			}
		}
	}
	d.say("Backing up before the deploy")
	return d.compose("run", "--rm", "--no-deps", "-T", "backup", "backup", "create")
}

func (d *deployer) testBackend() error {
	backend := filepath.Join(d.root, "backend")
	if have("mvn") && have("javac") {
		_, err := d.run(command{dir: backend, args: []string{"mvn", "-q", "verify"}})
		return err
	}
	// No local JDK + Maven: the same `mvn verify` in the image the backend's
	// Dockerfile builds with, given Docker for the Testcontainers ITs.
	info, err := os.Stat("/var/run/docker.sock")
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.New("cannot read the group of /var/run/docker.sock")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	m2 := filepath.Join(home, ".m2")
	if err := os.MkdirAll(m2, 0o755); err != nil {
		return err
	}
	_, err = d.run(command{dir: d.root, args: []string{"docker", "run", "--rm",
		"-u", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--group-add", strconv.FormatUint(uint64(stat.Gid), 10), "--network", "host",
		"-e", "HOME=/tmp", "-e", "TESTCONTAINERS_RYUK_DISABLED=true",
		"-v", "/var/run/docker.sock:/var/run/docker.sock",
		"-v", backend + ":/app", "-v", m2 + ":/tmp/m2", "-w", "/app",
		"maven:3.9-eclipse-temurin-21",
		"mvn", "-q", "-B", "-Dmaven.repo.local=/tmp/m2/repository", "verify"}})
	if err != nil {
		return err
	}
	ids, err := d.run(command{dir: d.root, capture: true,
		args: []string{"docker", "ps", "-aq", "--filter", "label=org.testcontainers=true"}})
	if err != nil || len(strings.Fields(ids)) == 0 {
		return err
	}
	_, err = d.run(command{dir: d.root, capture: true, args: append([]string{"docker", "rm", "-f"}, strings.Fields(ids)...)})
	return err
}

func have(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

var bundleName = regexp.MustCompile(`index-[^"]*\.js`)

// checkBundle asks the new container's own nginx, so it works whether the port is
// published or a reverse proxy sits in front (and whatever sub-path it uses).
func (d *deployer) checkBundle() error {
	time.Sleep(d.wait)
	matches, err := filepath.Glob(filepath.Join(d.root, "frontend", "dist", "assets", "index-*.js"))
	if err != nil || len(matches) == 0 {
		return errors.New("no built bundle in frontend/dist/assets")
	}
	built := filepath.Base(matches[0])
	page, err := d.composeOutput("exec", "-T", "frontend", "wget", "-qO-", "http://localhost/")
	served := bundleName.FindString(page)
	if err != nil || served == "" {
		served = "nothing"
	}
	d.say("Built %s, serving %s", built, served)
	if built != served {
		return errors.New("the served bundle is not the one just built")
	}
	d.say("Deployed")
	return nil
}
