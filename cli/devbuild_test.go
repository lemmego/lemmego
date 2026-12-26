//go:build !windows

package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeBuild is a build command that takes as long as the file "duration"
// says, starts a child process standing in for the compiler (its pid in
// child.pid), records each start in "builds", and fails while "fail" exists.
const fakeBuild = `echo start >> builds
sleep 60 & echo $! > child.pid
sleep "$(cat duration)"
kill $! 2>/dev/null
if [ -f fail ]; then echo "boom: syntax error at main.go:3"; exit 1; fi
exit 0
`

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// harnessDebounce is the quiet period of the rebuilders the tests start, and
// harnessStopBeforeBuild whether they stop the application before building,
// as on Windows.
var (
	harnessDebounce        = 150 * time.Millisecond
	harnessStopBeforeBuild = false
)

type rebuildHarness struct {
	t       *testing.T
	dir     string
	changes chan string
	log     *syncBuffer
	cancel  context.CancelFunc
	done    chan struct{}
}

func startRebuilder(t *testing.T, duration string, readyAddr string, app ...func(dir string, env []string) *exec.Cmd) *rebuildHarness {
	return startRebuilderWith(t, duration, readyAddr, nil, app...)
}

func startRebuilderWith(t *testing.T, duration string, readyAddr string, proxy *devProxy, app ...func(dir string, env []string) *exec.Cmd) *rebuildHarness {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("build.sh", fakeBuild)
	write("duration", duration)
	h := &rebuildHarness{t: t, dir: dir, changes: make(chan string, 16), log: &syncBuffer{}, done: make(chan struct{})}
	r := &devRebuilder{
		buildCommand: func() *exec.Cmd {
			cmd := exec.Command("sh", "build.sh")
			cmd.Dir = dir
			return cmd
		},
		appCommand: func(env []string) *exec.Cmd {
			if len(app) > 0 {
				return app[0](dir, env)
			}
			cmd := exec.Command("sh", "-c", "echo $$ >> apps; exec sleep 600")
			cmd.Dir = dir
			return cmd
		},
		debounce:     harnessDebounce,
		stopGrace:    5 * time.Second,
		restartGrace: time.Second,
		log:          h.log,
		readyAddr:    readyAddr, readyURL: "http://" + readyAddr,
		proxy: proxy, overlap: proxy != nil,
		stopBeforeBuild: harnessStopBeforeBuild,
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { defer close(h.done); r.Run(ctx, h.changes) }()
	t.Cleanup(h.stop)
	return h
}

func (h *rebuildHarness) stop() {
	h.cancel()
	<-h.done
}

func (h *rebuildHarness) lines(name string) []string {
	data, _ := os.ReadFile(filepath.Join(h.dir, name))
	return strings.Fields(string(data))
}

func (h *rebuildHarness) set(name, body string) {
	if err := os.WriteFile(filepath.Join(h.dir, name), []byte(body), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *rebuildHarness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s; log:\n%s", what, h.log.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func pidIn(t *testing.T, h *rebuildHarness, name string) int {
	t.Helper()
	lines := h.lines(name)
	if len(lines) == 0 {
		t.Fatalf("no pid in %s", name)
	}
	pid, err := strconv.Atoi(lines[len(lines)-1])
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// A burst of saves is one build, the application starts only after it, and
// the output says what is happening: building, how long it took, ready.
func TestDevRebuilderCoalescesABurstOfChangesIntoOneBuild(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h := startRebuilder(t, "0.1", ln.Addr().String())
	h.waitFor("the first build and the application", func() bool { return len(h.lines("apps")) == 1 })

	for i := 0; i < 6; i++ {
		h.changes <- "internal/handlers/post.go"
		time.Sleep(30 * time.Millisecond)
	}
	h.waitFor("the application from the second build", func() bool { return len(h.lines("apps")) == 2 })
	time.Sleep(400 * time.Millisecond)
	if builds := len(h.lines("builds")); builds != 2 {
		t.Fatalf("the first build and a burst of six changes ran %d builds, want 2\n%s", builds, h.log.String())
	}
	out := h.log.String()
	for _, want := range []string{"Building…", "Rebuilding… (change in internal/handlers/post.go)", "Built in ", "Ready at http://" + ln.Addr().String()} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not say %q:\n%s", want, out)
		}
	}
}

// A change during a build cancels it — the build and the compiler process it
// started — and the fresh build that follows is the only one running.
func TestDevRebuilderCancelsABuildAndItsChildrenOnAChange(t *testing.T) {
	h := startRebuilder(t, "30", "")
	h.waitFor("the build's child process", func() bool { return len(h.lines("child.pid")) == 1 })
	child := pidIn(t, h, "child.pid")
	if !alive(child) {
		t.Fatal("the build's child is not running")
	}

	h.set("duration", "0.1")
	h.changes <- "main.go"
	h.waitFor("the cancelled build's child to die", func() bool { return !alive(child) })
	h.waitFor("the application from the fresh build", func() bool { return len(h.lines("apps")) == 1 })
	if builds := len(h.lines("builds")); builds != 2 {
		t.Fatalf("%d builds started, want the cancelled one and one fresh one", builds)
	}
}

// A failed build prints its error and leaves the previous binary serving.
func TestDevRebuilderKeepsThePreviousAppWhenABuildFails(t *testing.T) {
	h := startRebuilder(t, "0.1", "")
	h.waitFor("the first application", func() bool { return len(h.lines("apps")) == 1 })
	app := pidIn(t, h, "apps")

	h.set("fail", "")
	h.changes <- "main.go"
	h.waitFor("the failed build", func() bool { return strings.Contains(h.log.String(), "Build failed") })
	time.Sleep(300 * time.Millisecond)
	if apps := len(h.lines("apps")); apps != 1 || !alive(app) {
		t.Fatalf("after a failed build %d applications were started and the first is alive: %v", apps, alive(app))
	}
	out := h.log.String()
	if !strings.Contains(out, "boom: syntax error at main.go:3") || !strings.Contains(out, "The previous build is still serving.") {
		t.Fatalf("the failure was not reported:\n%s", out)
	}

	// Fixed, the next build replaces it.
	if err := os.Remove(filepath.Join(h.dir, "fail")); err != nil {
		t.Fatal(err)
	}
	h.changes <- "main.go"
	h.waitFor("the replacement application", func() bool { return len(h.lines("apps")) == 2 })
	h.waitFor("the previous application to stop", func() bool { return !alive(app) })
}

// When dev stops, the build and the application stop with it.
func TestDevRebuilderStopsTheApplicationWhenDevStops(t *testing.T) {
	h := startRebuilder(t, "0.1", "")
	h.waitFor("the application", func() bool { return len(h.lines("apps")) == 1 })
	app := pidIn(t, h, "apps")
	h.stop()
	h.waitFor("the application to stop", func() bool { return !alive(app) })
}

func TestReadDevBuildConfigReadsTheAirKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".air.toml")
	body := `root = "."
[build]
  bin = "./tmp/app" # the binary
  cmd = "go build -tags 'prod dev' -o ./tmp/app ./cmd/app"
  args_bin = ["serve", "--port=9"]
  exclude_dir = ["tmp", "node_modules",
                 "storage"]
  include_ext = ["go", "env"]
  exclude_regex = ["_test.go"]
[log]
  time = true
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := readDevBuildConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bin != "./tmp/app" || cfg.Cmd != "go build -tags 'prod dev' -o ./tmp/app ./cmd/app" ||
		strings.Join(cfg.ArgsBin, ",") != "serve,--port=9" ||
		strings.Join(cfg.ExcludeDir, ",") != "tmp,node_modules,storage" ||
		strings.Join(cfg.IncludeExt, ",") != "go,env" || strings.Join(cfg.ExcludeRegex, ",") != "_test.go" {
		t.Fatalf("read %+v", cfg)
	}
	missing, err := readDevBuildConfig(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil || missing.Cmd != defaultDevBuildConfig().Cmd {
		t.Fatalf("an absent file gave %+v, %v", missing, err)
	}
}

// The watcher reports a change to a watched file by name, and ignores the
// excluded directories, tests and generated templ files.
func TestDevWatcherReportsChangedFiles(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"main.go", "node_modules/x.go", "tmp/main.go", "a_test.go", "page_templ.go", ".env"} {
		path := filepath.Join(root, f)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w, err := newDevWatcher(root, defaultDevBuildConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := w.Watch(ctx, 20*time.Millisecond)
	time.Sleep(60 * time.Millisecond)

	expectQuiet := func(after string) {
		select {
		case path := <-changes:
			t.Fatalf("after %s the watcher reported %s", after, path)
		case <-time.After(150 * time.Millisecond):
		}
	}
	for _, ignored := range []string{"node_modules/x.go", "tmp/main.go", "a_test.go", "page_templ.go"} {
		_ = os.WriteFile(filepath.Join(root, ignored), []byte("changed"), 0o644)
		expectQuiet("a change to " + ignored)
	}
	for _, watched := range []string{"main.go", ".env"} {
		_ = os.WriteFile(filepath.Join(root, watched), []byte("changed"), 0o644)
		select {
		case path := <-changes:
			if path != watched {
				t.Fatalf("a change to %s was reported as %s", watched, path)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("a change to %s was not reported", watched)
		}
		drainChanges(changes, watched)
	}
}

// drainChanges discards further reports of path for 100ms: a write that
// truncates the file first is told about twice, at the truncation and at the
// write, and the rebuilder's quiet period makes the two one build.
func drainChanges(changes <-chan string, path string) {
	for {
		select {
		case got := <-changes:
			if got != path {
				panic("drainChanges: " + got + " reported while draining " + path)
			}
		case <-time.After(100 * time.Millisecond):
			return
		}
	}
}

// frameworkAppEnv makes the test binary stand in for a Lemmego application's
// signal handling (app.HandleSignals): told to stop, it waits half a second
// for a second signal; with one it exits at once, as a watcher restart, and
// without one it takes two seconds, as a Ctrl+C with an event stream open.
// Which way it stopped, and how long after the first signal, goes in "stops".
const frameworkAppEnv = "LEMMEGO_DEVBUILD_FRAMEWORK_APP"

func TestDevBuildFrameworkAppHelper(t *testing.T) {
	dir := os.Getenv(frameworkAppEnv)
	if dir == "" {
		t.Skip("run as the application by the rebuilder tests")
	}
	record := func(name, line string) {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			f.WriteString(line + "\n")
			f.Close()
		}
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	record("apps", strconv.Itoa(os.Getpid()))
	if os.Getenv(lockAppEnv) != "" {
		lock := filepath.Join(dir, "lock")
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			os.Exit(3) // held by the build still serving
		}
		f.Close()
		defer os.Remove(lock)
	}
	if delay := os.Getenv(listenAppEnv); delay != "" {
		ms, _ := strconv.Atoi(delay)
		time.Sleep(time.Duration(ms) * time.Millisecond)
		ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("APP_PORT"))
		if err != nil {
			os.Exit(4)
		}
		pid := strconv.Itoa(os.Getpid())
		firstDelay, _ := strconv.Atoi(os.Getenv(slowFirstRequestEnv))
		var once sync.Once
		go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			once.Do(func() { time.Sleep(time.Duration(firstDelay) * time.Millisecond) })
			w.Write([]byte(pid))
		}))
	}
	<-signals
	stopping := time.Now()
	followUp := make(chan os.Signal, 1)
	signal.Notify(followUp, syscall.SIGTERM)
	select {
	case <-followUp:
		record("stops", "replaced "+strconv.FormatInt(time.Since(stopping).Milliseconds(), 10))
	case <-time.After(500 * time.Millisecond):
		time.Sleep(1500 * time.Millisecond)
		record("stops", "graceful "+strconv.FormatInt(time.Since(stopping).Milliseconds(), 10))
	}
	os.Remove(filepath.Join(dir, "lock"))
	os.Exit(0)
}

// listenAppEnv makes the helper listen on APP_PORT, after the number of
// milliseconds it holds, answering every request with its pid; lockAppEnv
// makes it exit at once if another instance is running, as an application
// holding a lock file or a second port would.
// slowFirstRequestEnv makes its first request take that many milliseconds,
// as a freshly linked binary's does while its code is paged in.
const (
	listenAppEnv        = "LEMMEGO_DEVBUILD_LISTEN_AFTER_MS"
	lockAppEnv          = "LEMMEGO_DEVBUILD_EXCLUSIVE"
	slowFirstRequestEnv = "LEMMEGO_DEVBUILD_FIRST_REQUEST_MS"
)

func frameworkApp(dir string, env []string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestDevBuildFrameworkAppHelper$")
	cmd.Env = append(append(os.Environ(), frameworkAppEnv+"="+dir), env...)
	cmd.Dir = dir
	return cmd
}

func listeningApp(bootMS int, extra ...string) func(dir string, env []string) *exec.Cmd {
	return func(dir string, env []string) *exec.Cmd {
		return frameworkApp(dir, append(append(env, listenAppEnv+"="+strconv.Itoa(bootMS)), extra...))
	}
}

// A new build replaces a Lemmego application the way a watcher restart is
// meant to: it takes the quick path, not the two seconds and the provider
// shutdown that Ctrl+C gets.
func TestDevRebuilderReplacesAnApplicationWithoutItsCtrlCShutdown(t *testing.T) {
	h := startRebuilder(t, "0.1", "", frameworkApp)
	h.waitFor("the first application", func() bool { return len(h.lines("apps")) == 1 })
	h.changes <- "main.go"
	h.waitFor("the replacement application", func() bool { return len(h.lines("apps")) == 2 })
	stops := h.lines("stops")
	if len(stops) != 2 || stops[0] != "replaced" {
		t.Fatalf("the replaced application stopped as %v, want the watcher-restart path", stops)
	}
	if ms, _ := strconv.Atoi(stops[1]); ms > 250 {
		t.Fatalf("the replaced application took %dms to stop", ms)
	}
}

// When dev itself stops, the application gets its whole shutdown.
func TestDevRebuilderGivesTheApplicationItsWholeShutdownWhenDevStops(t *testing.T) {
	h := startRebuilder(t, "0.1", "", frameworkApp)
	h.waitFor("the application", func() bool { return len(h.lines("apps")) == 1 })
	h.stop()
	if stops := h.lines("stops"); len(stops) != 2 || stops[0] != "graceful" {
		t.Fatalf("the application stopped as %v when dev stopped, want its whole shutdown", stops)
	}
}

// The watcher hears about a save when it happens, not on its next look at
// the tree: with an hour between looks, a change is still reported at once.
// A file in a directory made after it started is reported too, and a change
// to a file's attributes alone is not.
func TestDevWatcherIsToldAboutChangesAsTheyHappen(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := newDevWatcher(root, defaultDevBuildConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changes := w.Watch(ctx, time.Hour)
	if w.polling {
		t.Fatal("the watcher fell back to polling")
	}
	expect := func(what, want string) {
		t.Helper()
		select {
		case path := <-changes:
			if path != want {
				t.Fatalf("%s was reported as %s", what, path)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s was not reported within a second", what)
		}
		drainChanges(changes, want)
	}
	started := time.Now()
	_ = os.WriteFile(filepath.Join(root, "main.go"), []byte("changed"), 0o644)
	expect("a save", "main.go")
	if took := time.Since(started); took > 200*time.Millisecond {
		t.Errorf("a save took %s to be reported", took)
	}

	dir := filepath.Join(root, "internal", "posts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "post.go"), []byte("x"), 0o644)
	expect("a file in a new directory", filepath.Join("internal", "posts", "post.go"))
	time.Sleep(50 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(dir, "post.go"), []byte("edited"), 0o644)
	expect("a save in the new directory", filepath.Join("internal", "posts", "post.go"))

	if err := os.Chmod(filepath.Join(root, "main.go"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-changes:
		t.Fatalf("a change of permissions alone was reported as %s", path)
	case <-time.After(300 * time.Millisecond):
	}
	_ = os.Remove(filepath.Join(root, "main.go"))
	expect("a removal", "main.go")
}

// A build starts as soon as a save lands: the quiet period that gathers one
// save's writes is a few tens of milliseconds, and the files an editor writes
// together are still one build.
func TestDevRebuilderStartsBuildingSoonAfterASave(t *testing.T) {
	r := newDevRebuilder(defaultDevBuildConfig(), nil, "", io.Discard)
	if r.debounce > 50*time.Millisecond {
		t.Fatalf("a build starts %s after the last save", r.debounce)
	}
	harnessDebounce = r.debounce
	defer func() { harnessDebounce = 150 * time.Millisecond }()
	h := startRebuilder(t, "0.1", "")
	h.waitFor("the first build and the application", func() bool { return len(h.lines("apps")) == 1 })
	for i := 0; i < 5; i++ {
		h.changes <- "internal/handlers/post.go"
		time.Sleep(time.Millisecond)
	}
	h.waitFor("the application from the second build", func() bool { return len(h.lines("apps")) == 2 })
	time.Sleep(300 * time.Millisecond)
	if builds := len(h.lines("builds")); builds != 2 {
		t.Fatalf("five files saved together ran %d builds, want one", builds-1)
	}
}

// startProxy serves a dev proxy on a loopback port for the test.
func startProxy(t *testing.T) (*devProxy, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy := newDevProxy()
	ctx, cancel := context.WithCancel(context.Background())
	go proxy.serve(ctx, ln)
	t.Cleanup(cancel)
	return proxy, "http://" + ln.Addr().String()
}

// get returns the body of a request through the proxy, or "" if it failed,
// and how long it took.
func get(url string) (string, time.Duration) {
	start := time.Now()
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(url)
	if err != nil {
		return "", time.Since(start)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", time.Since(start)
	}
	return string(body), time.Since(start)
}

// Behind the proxy a new build boots while the previous one goes on
// answering: through a rebuild no request fails, none waits for the new
// build's boot or its slow first request, and the proxy moves to the new
// build once it has answered one.
func TestDevRebuilderSwapsBuildsWithoutDowntime(t *testing.T) {
	proxy, url := startProxy(t)
	const boot = 400
	h := startRebuilderWith(t, "0.1", "", proxy, listeningApp(boot, slowFirstRequestEnv+"=300"))
	h.waitFor("the first application", func() bool { body, _ := get(url); return body != "" })
	first := pidIn(t, h, "apps")

	stop := make(chan struct{})
	type sample struct {
		body string
		took time.Duration
	}
	samples := make(chan sample, 10000)
	go func() {
		defer close(samples)
		for {
			select {
			case <-stop:
				return
			default:
			}
			body, took := get(url)
			samples <- sample{body, took}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	h.changes <- "main.go"
	h.waitFor("the second build to answer", func() bool {
		body, _ := get(url)
		return body != "" && body != strconv.Itoa(first)
	})
	close(stop)
	failed, slowest := 0, time.Duration(0)
	for s := range samples {
		if s.body == "" {
			failed++
		}
		slowest = max(slowest, s.took)
	}
	if failed > 0 || slowest > boot*time.Millisecond/2 {
		t.Fatalf("during the rebuild %d requests failed and the slowest took %s (the new build boots in %dms)\n%s", failed, slowest, boot, h.log.String())
	}
	h.waitFor("the previous build to stop", func() bool { return !alive(first) })
}

// An application that cannot run beside its previous build — it holds a
// lock file, a second port, a database that admits one process — still
// restarts: the new build is started again once the previous one has
// stopped, and every later rebuild works that way.
func TestDevRebuilderRunsBuildsOneAtATimeWhenTheyCannotOverlap(t *testing.T) {
	proxy, url := startProxy(t)
	h := startRebuilderWith(t, "0.1", "", proxy, listeningApp(50, lockAppEnv+"=1"))
	h.waitFor("the first application", func() bool { body, _ := get(url); return body != "" })
	first := pidIn(t, h, "apps")
	h.changes <- "main.go"
	h.waitFor("a build that answers in place of the first", func() bool {
		body, _ := get(url)
		return body != "" && body != strconv.Itoa(first)
	})
	if apps := len(h.lines("apps")); apps != 3 {
		t.Fatalf("%d applications were started, want the first, the one that could not start beside it, and its retry", apps)
	}
	if !strings.Contains(h.log.String(), "starting it again with the previous one stopped") {
		t.Fatalf("the fallback was not explained:\n%s", h.log.String())
	}
	second := pidIn(t, h, "apps")
	h.changes <- "main.go"
	h.waitFor("the next build", func() bool {
		body, _ := get(url)
		return body != "" && body != strconv.Itoa(second)
	})
	if apps := len(h.lines("apps")); apps != 4 {
		t.Fatalf("after the fallback a rebuild started %d applications, want one", apps-3)
	}
}

// A .templ file is compiled through the _templ.go that templ generate writes
// from it, so its build waits long enough for that to land.
func TestDevRebuilderWaitsForTemplToGenerate(t *testing.T) {
	harnessDebounce = 25 * time.Millisecond
	defer func() { harnessDebounce = 150 * time.Millisecond }()
	h := startRebuilder(t, "0.1", "")
	h.waitFor("the first build and the application", func() bool { return len(h.lines("apps")) == 1 })
	h.changes <- "views/home.templ"
	time.Sleep(200 * time.Millisecond)
	if builds := len(h.lines("builds")); builds != 1 {
		t.Fatalf("a build started within 200ms of a .templ change, before templ generate could write its Go")
	}
	h.waitFor("the build for the .templ change", func() bool { return len(h.lines("apps")) == 2 })
}

// Where the application has to stop before its binary can be rebuilt, as on
// Windows, a request during the build waits for the new build instead of
// reaching a process that has gone.
func TestDevRebuilderHoldsRequestsWhileItStopsToBuild(t *testing.T) {
	harnessStopBeforeBuild = true
	defer func() { harnessStopBeforeBuild = false }()
	proxy, url := startProxy(t)
	h := startRebuilderWith(t, "0.1", "", proxy, listeningApp(50))
	h.waitFor("the first application", func() bool { body, _ := get(url); return body != "" })
	first := pidIn(t, h, "apps")
	h.set("duration", "0.5")
	h.changes <- "main.go"
	h.waitFor("the first application to stop for the build", func() bool { return !alive(first) })
	body, _ := get(url)
	if body == "" || body == strconv.Itoa(first) {
		t.Fatalf("a request during the build got %q, want an answer from the new build\n%s", body, h.log.String())
	}
}
