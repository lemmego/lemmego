package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// The Go half of `lemmego dev`: watch the project, rebuild the binary, and
// run it.
//
// It replaces air, which started a new `go build` on each change without
// stopping the one in flight: on a large application four or five builds ran
// at once, each wanting several gigabytes, and a save took longer to reload
// the more often you saved. Here there is one build at a time. A change while
// one runs cancels it — the whole process group, so the compiler processes
// `go build` started die with it — and a single fresh build starts once the
// changes stop arriving. The running application is replaced only by a build
// that succeeded; a failed one prints its error and leaves the previous
// binary serving.
//
// The project's .air.toml is still its configuration: build.cmd, build.bin,
// build.args_bin, build.exclude_dir, build.include_ext and
// build.exclude_regex are read from it, so a project tuned for air behaves
// the same and air itself still works on it.

// devBuildConfig is what the rebuilder needs from .air.toml.
type devBuildConfig struct {
	Cmd          string
	Bin          string
	ArgsBin      []string
	ExcludeDir   []string
	IncludeExt   []string
	ExcludeRegex []string
}

func defaultDevBuildConfig() devBuildConfig {
	return devBuildConfig{
		Cmd: "CGO_ENABLED=0 go build -ldflags='-w -s' -o ./tmp/main ./cmd/app",
		Bin: "./tmp/main",
		ExcludeDir: []string{"assets", "tmp", "vendor", "node_modules", "testdata", "storage",
			"public", "static", "resources/js", "resources/css", "bootstrap/ssr"},
		IncludeExt:   []string{"go", "tpl", "tmpl", "gohtml", "templ", "html", "env"},
		ExcludeRegex: []string{"_test.go", ".*_templ.go"},
	}
}

// readDevBuildConfig reads the keys the rebuilder uses from the [build]
// table of an air configuration, over the defaults. It reads only those keys,
// as strings and arrays of strings, which is all they ever are; a file that
// is absent leaves the defaults.
func readDevBuildConfig(path string) (devBuildConfig, error) {
	cfg := defaultDevBuildConfig()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	values := buildTableValues(string(data))
	if v, ok := values["cmd"]; ok && len(v) == 1 {
		cfg.Cmd = v[0]
	}
	if v, ok := values["bin"]; ok && len(v) == 1 {
		cfg.Bin = v[0]
	}
	for key, target := range map[string]*[]string{
		"args_bin": &cfg.ArgsBin, "exclude_dir": &cfg.ExcludeDir,
		"include_ext": &cfg.IncludeExt, "exclude_regex": &cfg.ExcludeRegex,
	} {
		if v, ok := values[key]; ok {
			*target = v
		}
	}
	return cfg, nil
}

var tomlString = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"|'([^']*)'`)

// buildTableValues returns the string values of each key in the [build]
// table: one for a string, the elements for an array, which may span lines.
func buildTableValues(text string) map[string][]string {
	values := map[string][]string{}
	inBuild := false
	var key string
	var pending strings.Builder
	open := false
	for _, raw := range strings.Split(text, "\n") {
		line := stripTOMLComment(raw)
		trimmed := strings.TrimSpace(line)
		if !open && strings.HasPrefix(trimmed, "[") {
			inBuild = trimmed == "[build]"
			continue
		}
		if !inBuild {
			continue
		}
		if open {
			pending.WriteString(" " + trimmed)
		} else {
			name, value, ok := strings.Cut(trimmed, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(name)
			pending.Reset()
			pending.WriteString(strings.TrimSpace(value))
		}
		value := pending.String()
		open = strings.HasPrefix(value, "[") && !strings.Contains(value, "]")
		if open {
			continue
		}
		var out []string
		for _, m := range tomlString.FindAllStringSubmatch(value, -1) {
			if m[1] != "" || strings.HasPrefix(m[0], `"`) {
				out = append(out, strings.ReplaceAll(strings.ReplaceAll(m[1], `\"`, `"`), `\\`, `\`))
			} else {
				out = append(out, m[2])
			}
		}
		if strings.HasPrefix(value, "[") || len(out) > 0 {
			values[key] = out
		}
	}
	return values
}

// stripTOMLComment removes a # comment that is not inside a string.
func stripTOMLComment(line string) string {
	var quote rune
	for i, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '#':
			return line[:i]
		}
	}
	return line
}

// devWatcher reports changes to the files a rebuild depends on.
//
// It is told about them by the operating system (fsnotify: kqueue, inotify,
// ReadDirectoryChangesW), so a save is seen as it happens and an idle watcher
// costs nothing. It used to compare the tree's modification times every
// 300ms instead, which on a real application (2,900 files outside the
// excluded directories) cost a tenth of a core while nothing changed and
// added up to 300ms to every save. If notifications cannot be set up — a
// tree with more files than the process may open, on kqueue — it falls back
// to that polling, and says so.
//
// Either way a file counts as changed only when its modification time or
// size did, or it appeared or went: notifications are a prompt to look, not
// a verdict, so attribute changes from Spotlight or a backup tool rebuild
// nothing.
type devWatcher struct {
	root       string
	excludeDir map[string]bool
	includeExt map[string]bool
	exclude    []*regexp.Regexp
	// log, when set, is told about a fallback to polling.
	log io.Writer
	// polling is set by Watch when notifications were unavailable.
	polling bool
}

func newDevWatcher(root string, cfg devBuildConfig) (*devWatcher, error) {
	w := &devWatcher{root: root, excludeDir: map[string]bool{}, includeExt: map[string]bool{}}
	for _, dir := range cfg.ExcludeDir {
		w.excludeDir[filepath.Clean(dir)] = true
	}
	for _, ext := range cfg.IncludeExt {
		w.includeExt[strings.TrimPrefix(ext, ".")] = true
	}
	for _, expr := range cfg.ExcludeRegex {
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("exclude_regex %q: %w", expr, err)
		}
		w.exclude = append(w.exclude, re)
	}
	return w, nil
}

type fileStamp struct {
	mod  time.Time
	size int64
}

func (w *devWatcher) watched(rel string) bool {
	ext := strings.TrimPrefix(filepath.Ext(rel), ".")
	if ext == "" {
		// .env has no extension to match but is a dotfile named for one.
		ext = strings.TrimPrefix(filepath.Base(rel), ".")
	}
	if !w.includeExt[ext] {
		return false
	}
	for _, re := range w.exclude {
		if re.MatchString(rel) {
			return false
		}
	}
	return true
}

// skipDir reports whether the directory rel (relative to the root) and
// everything under it are left unwatched: an excluded directory, or a hidden
// one such as .git.
func (w *devWatcher) skipDir(rel string) bool {
	if rel == "." {
		return false
	}
	return w.excludeDir[rel] || strings.HasPrefix(filepath.Base(rel), ".")
}

// inSkippedDir reports whether the file rel lies under a skipped directory.
func (w *devWatcher) inSkippedDir(rel string) bool {
	for dir := filepath.Dir(rel); dir != "." && dir != "/" && dir != ""; dir = filepath.Dir(dir) {
		if w.skipDir(dir) {
			return true
		}
	}
	return false
}

// walk calls dir for each watched directory under start and file for each
// watched file.
func (w *devWatcher) walk(start string, dir func(path string) error, file func(rel string, d fs.DirEntry)) error {
	return filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(w.root, path)
		if relErr != nil {
			return nil
		}
		if d.IsDir() {
			if w.skipDir(rel) {
				return filepath.SkipDir
			}
			if dir != nil {
				return dir(path)
			}
			return nil
		}
		if file != nil && w.watched(rel) {
			file(rel, d)
		}
		return nil
	})
}

func (w *devWatcher) snapshot() map[string]fileStamp {
	stamps := map[string]fileStamp{}
	_ = w.walk(w.root, nil, func(rel string, d fs.DirEntry) {
		if info, err := d.Info(); err == nil {
			stamps[rel] = fileStamp{mod: info.ModTime(), size: info.Size()}
		}
	})
	return stamps
}

// Watch sends the path of a watched file that was added, changed or removed,
// until ctx ends. Sends do not block: a change already waiting to be read
// stands for any that follow it. interval is how often the tree is compared
// when notifications are unavailable.
func (w *devWatcher) Watch(ctx context.Context, interval time.Duration) <-chan string {
	changes := make(chan string, 1)
	send := func(path string) {
		select {
		case changes <- path:
		default:
		}
	}
	notify, err := fsnotify.NewWatcher()
	if err == nil {
		err = w.walk(w.root, notify.Add, nil)
		if err != nil {
			_ = notify.Close()
		}
	}
	if err != nil {
		w.polling = true
		if w.log != nil {
			fmt.Fprintf(w.log, "File notifications are unavailable (%v); checking for changes every %s instead.\n", err, interval)
		}
		go w.poll(ctx, interval, send)
		return changes
	}
	stamps := w.snapshot()
	dirs := map[string]bool{}
	_ = w.walk(w.root, func(path string) error { dirs[path] = true; return nil }, nil)
	go func() {
		defer notify.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-notify.Errors:
				if !ok {
					return
				}
				// An overflow loses events: compare the whole tree.
				current := w.snapshot()
				if path, changed := firstChange(stamps, current); changed {
					send(path)
				}
				stamps = current
			case event, ok := <-notify.Events:
				if !ok {
					return
				}
				for _, rel := range w.changed(notify, event.Name, stamps, dirs) {
					send(rel)
				}
			}
		}
	}()
	return changes
}

// changed looks at the path an event named and returns the watched files
// whose stamp it changed, updating stamps. A new directory is watched, and
// the files already in it count as added; a directory that went takes its
// files with it.
func (w *devWatcher) changed(notify *fsnotify.Watcher, path string, stamps map[string]fileStamp, dirs map[string]bool) []string {
	rel, err := filepath.Rel(w.root, path)
	if err != nil || rel == "." || w.inSkippedDir(rel) {
		return nil
	}
	info, statErr := os.Lstat(path)
	if statErr == nil && info.IsDir() {
		// kqueue also reports a directory whose entries changed; the files
		// themselves are reported on their own, so only a new one matters.
		if dirs[path] || w.skipDir(rel) {
			return nil
		}
		var added []string
		_ = w.walk(path, func(dir string) error {
			dirs[dir] = true
			return notify.Add(dir)
		}, func(rel string, d fs.DirEntry) {
			if info, err := d.Info(); err == nil {
				if _, seen := stamps[rel]; !seen {
					added = append(added, rel)
				}
				stamps[rel] = fileStamp{mod: info.ModTime(), size: info.Size()}
			}
		})
		return added
	}
	if statErr != nil && dirs[path] {
		delete(dirs, path)
		var gone []string
		prefix := rel + string(filepath.Separator)
		for name := range stamps {
			if strings.HasPrefix(name, prefix) {
				delete(stamps, name)
				gone = append(gone, name)
			}
		}
		for dir := range dirs {
			if strings.HasPrefix(dir, path+string(filepath.Separator)) {
				delete(dirs, dir)
			}
		}
		return gone
	}
	if !w.watched(rel) {
		return nil
	}
	old, had := stamps[rel]
	if statErr != nil {
		if !had {
			return nil
		}
		delete(stamps, rel)
		return []string{rel}
	}
	stamp := fileStamp{mod: info.ModTime(), size: info.Size()}
	if had && old == stamp {
		return nil
	}
	stamps[rel] = stamp
	return []string{rel}
}

// poll compares the tree every interval.
func (w *devWatcher) poll(ctx context.Context, interval time.Duration, send func(string)) {
	previous := w.snapshot()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		current := w.snapshot()
		if path, changed := firstChange(previous, current); changed {
			send(path)
		}
		previous = current
	}
}

// firstChange names a file that differs between two snapshots.
func firstChange(before, after map[string]fileStamp) (string, bool) {
	for path, stamp := range after {
		if old, ok := before[path]; !ok || old != stamp {
			return path, true
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			return path, true
		}
	}
	return "", false
}

// devRebuilder runs one build at a time and the application it produced.
type devRebuilder struct {
	// buildCommand makes the build process; it is run in a process group of
	// its own so that cancelling it reaches the compiler processes too.
	buildCommand func() *exec.Cmd
	// buildTemp is the directory a build's GOTMPDIR names: go build keeps
	// its work directory there — hundreds of megabytes of objects for a large
	// application — and removes it when it finishes, but not when it is
	// killed. Run makes it, empties it after each cancelled build, and
	// removes it when it returns.
	buildTemp string
	// buildGrace is how long a cancelled build has to stop after an
	// interrupt before it is killed. Zero means half a second.
	buildGrace time.Duration
	// appCommand makes the application process, with env added to its
	// environment.
	appCommand func(env []string) *exec.Cmd
	// debounce is how long the changes must stop for before a build starts.
	// Told about each save as it lands, 25ms gathers what one save writes —
	// an editor saving every open file, a formatter rewriting the file it
	// just saved — without making anybody wait for it; a save during the
	// build cancels it anyway.
	debounce time.Duration
	// stopGrace is how long a stopping application has to exit after an
	// interrupt before it is killed, when dev itself is stopping.
	stopGrace time.Duration
	// restartGrace is how long an application being replaced by a new build
	// has to exit before it is killed. Zero means stopGrace.
	restartGrace time.Duration
	// stopBeforeBuild stops the application before building rather than
	// after: Windows cannot replace a running executable.
	stopBeforeBuild bool
	log             io.Writer
	// readyAddr, when set, is the host:port the application listens on;
	// "Ready at readyURL" is printed once it accepts connections.
	readyAddr, readyURL string

	// proxy, when set, holds readyAddr, and each build of the application
	// listens on a loopback port of its own behind it.
	proxy *devProxy
	// overlap lets a new build boot while the previous one is still serving.
	// It is turned off for the rest of the session the first time a new build
	// cannot start beside the old one.
	overlap bool

	mu sync.Mutex
	// serving is the application answering requests.
	serving *devInstance
	// starting is a build that has been started and is not listening yet.
	// Only Run touches it.
	starting *devInstance
}

func (r *devRebuilder) logf(format string, args ...any) {
	if r.log != nil {
		fmt.Fprintf(r.log, format+"\n", args...)
	}
}

type buildResult struct {
	err    error
	output string
}

// templQuiet is how long a build waits after a change to a .templ file. The
// build compiles what templ generate --watch writes from it, the _templ.go
// beside it, which is excluded from watching so that one save is one build;
// built 25ms after the save, it would compile the previous version.
const templQuiet = 300 * time.Millisecond

// Run builds and starts the application, then rebuilds on every change until
// ctx ends, when it cancels any build and stops the application.
func (r *devRebuilder) Run(ctx context.Context, changes <-chan string) {
	var (
		cancelBuild context.CancelFunc
		buildDone   <-chan buildResult
		timer       = time.NewTimer(0) // the first build starts at once
		timerC      = timer.C
		changed     string // the file whose change the next build is for
		// templChanged is set when the next build is for a .templ file.
		templChanged bool
		started      time.Time // when the running build started
	)
	events := make(chan instanceEvent)
	if dir, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "lemmego-dev-build-"); err == nil {
		r.buildTemp = dir
	}
	defer func() {
		timer.Stop()
		if cancelBuild != nil {
			cancelBuild()
			<-buildDone
		}
		if r.buildTemp != "" {
			_ = os.RemoveAll(r.buildTemp)
		}
		if r.starting != nil {
			r.stopInstance(r.starting, true)
		}
		r.stopApp()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case path := <-changes:
			if cancelBuild != nil {
				cancelBuild()
				<-buildDone
				cancelBuild, buildDone = nil, nil
			}
			changed = path
			if strings.HasSuffix(path, ".templ") {
				templChanged = true
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			quiet := r.debounce
			if templChanged {
				quiet = max(quiet, templQuiet)
			}
			timer.Reset(quiet)
			timerC = timer.C
		case <-timerC:
			timerC = nil
			templChanged = false
			if r.stopBeforeBuild {
				if r.proxy != nil {
					// Requests wait for the new build rather than reach a
					// process that has gone.
					r.proxy.hold()
				}
				r.replaceApp()
			}
			if changed == "" {
				r.logf("Building…")
			} else {
				r.logf("Rebuilding… (change in %s)", changed)
			}
			changed = ""
			started = time.Now()
			buildCtx, cancel := context.WithCancel(ctx)
			cancelBuild = cancel
			buildDone = r.startBuild(buildCtx)
		case result := <-buildDone:
			cancelBuild()
			cancelBuild, buildDone = nil, nil
			if result.err != nil {
				r.logf("Build failed after %s: %v\n%s", time.Since(started).Round(100*time.Millisecond), result.err, strings.TrimRight(result.output, "\n"))
				if r.appRunning() {
					r.logf("The previous build is still serving.")
				} else if r.proxy != nil && r.starting == nil {
					r.proxy.fail("the build failed")
				}
				continue
			}
			r.logf("Built in %s", time.Since(started).Round(100*time.Millisecond))
			r.restartApp(ctx, events)
		case event := <-events:
			r.started(ctx, event, events)
		}
	}
}

// startBuild runs the build in its own process group and reports its result.
// Cancelling ctx kills the whole group.
func (r *devRebuilder) startBuild(ctx context.Context) <-chan buildResult {
	done := make(chan buildResult, 1)
	cmd := r.buildCommand()
	if r.buildTemp != "" {
		if cmd.Env == nil {
			cmd.Env = os.Environ()
		}
		cmd.Env = append(cmd.Env, "GOTMPDIR="+r.buildTemp)
	}
	setProcessGroup(cmd)
	var output strings.Builder
	var outMu sync.Mutex
	cmd.Stdout = lockedWriter{&outMu, &output}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		done <- buildResult{err: err}
		return done
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	go func() {
		select {
		case err := <-waited:
			outMu.Lock()
			defer outMu.Unlock()
			done <- buildResult{err: err, output: output.String()}
		case <-ctx.Done():
			// Interrupted, go build stops its compilers and removes its
			// work directory; killed, it leaves the directory behind. It
			// is killed only if it has not stopped within the grace, and
			// whatever it left in buildTemp is removed either way.
			interruptProcessGroup(cmd)
			grace := r.buildGrace
			if grace <= 0 {
				grace = 500 * time.Millisecond
			}
			select {
			case <-waited:
			case <-time.After(grace):
				killProcessGroup(cmd)
				<-waited
			}
			emptyDir(r.buildTemp)
			done <- buildResult{err: ctx.Err()}
		}
	}()
	return done
}

// emptyDir removes everything in dir, leaving dir itself.
func emptyDir(dir string) {
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// devInstance is one running build of the application.
type devInstance struct {
	cmd *exec.Cmd
	// exited is closed when the process has exited.
	exited chan struct{}
	// addr is where it listens, or "" when that is not known.
	addr string
}

func (i *devInstance) running() bool {
	if i == nil {
		return false
	}
	select {
	case <-i.exited:
		return false
	default:
		return true
	}
}

// instanceEvent says that a starting instance is listening, or that it
// exited before it was.
type instanceEvent struct {
	instance *devInstance
	ready    bool
}

func (r *devRebuilder) appRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.serving.running()
}

// restartApp starts the build that just succeeded. With the proxy, the
// application that is serving goes on serving until the new one is
// listening; without it, the address is the application's own, so the old
// one is stopped first.
func (r *devRebuilder) restartApp(ctx context.Context, events chan<- instanceEvent) {
	if r.starting != nil {
		// A build that has not finished booting is already out of date.
		r.stopInstance(r.starting, true)
		r.starting = nil
	}
	addr := r.readyAddr
	var env []string
	if r.proxy != nil {
		port, err := freeLoopbackPort()
		if err != nil {
			r.logf("choosing a port for the application: %v", err)
			return
		}
		addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		env = []string{"APP_HOST=127.0.0.1", "APP_PORT=" + strconv.Itoa(port)}
	}
	if r.proxy == nil || !r.overlap {
		if r.proxy != nil {
			r.proxy.hold()
		}
		r.replaceApp()
	}
	cmd := r.appCommand(env)
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		r.logf("starting the application: %v", err)
		if r.proxy != nil {
			r.proxy.fail("the application could not be started: " + err.Error())
		}
		return
	}
	instance := &devInstance{cmd: cmd, exited: make(chan struct{}), addr: addr}
	go func() {
		_ = cmd.Wait()
		if closer, ok := cmd.Stdout.(io.Closer); ok {
			_ = closer.Close()
		}
		close(instance.exited)
	}()
	if addr == "" {
		r.mu.Lock()
		r.serving = instance
		r.mu.Unlock()
		return
	}
	r.starting = instance
	go r.watchStart(ctx, instance, events)
}

// watchStart reports when instance accepts connections, or exits before it
// does.
func (r *devRebuilder) watchStart(ctx context.Context, instance *devInstance, events chan<- instanceEvent) {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	ready := false
wait:
	for {
		if listening(instance.addr) {
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-instance.exited:
			break wait
		case <-ticker.C:
		}
	}
	if ready && r.proxy != nil {
		r.warmUp(ctx, instance)
	}
	select {
	case events <- instanceEvent{instance: instance, ready: ready}:
	case <-ctx.Done():
	}
}

// devReadyPath is what a new build is asked for before it takes over. No
// application serves it; the 404 is the point.
const devReadyPath = "/__lemmego/dev/ready"

// warmUp sends a new build one request before the proxy hands it any. A
// process that has just accepted its first connection has not yet run its
// router, middleware or response writing, and on a binary linked a moment
// ago each page of that code is read and verified as it is first touched:
// on a large application the first request took about 600ms where the
// second took a few. Paid here, the previous build answers in the meantime.
// Any response will do, and so will none: the instance is listening.
func (r *devRebuilder) warmUp(ctx context.Context, instance *devInstance) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+instance.addr+devReadyPath, nil)
	if err != nil {
		return
	}
	if u, err := url.Parse(r.readyURL); err == nil && u.Host != "" {
		req.Host = u.Host
	}
	client := &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if resp, err := client.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

// started handles the outcome of starting an instance.
func (r *devRebuilder) started(ctx context.Context, event instanceEvent, events chan<- instanceEvent) {
	if event.instance != r.starting {
		return // superseded by a newer build, and already stopped
	}
	r.starting = nil
	if event.ready {
		r.mu.Lock()
		previous := r.serving
		r.serving = event.instance
		r.mu.Unlock()
		if r.proxy != nil {
			r.proxy.set(event.instance.addr)
		}
		r.logf("Ready at %s", r.readyURL)
		if previous != nil {
			r.stopInstance(previous, true)
		}
		return
	}
	if r.proxy != nil && r.overlap && r.appRunning() {
		// Something the application holds — a second port, a lock file, a
		// database that admits one process — could not be shared with the
		// build that is still serving. Run them one at a time instead.
		r.overlap = false
		r.logf("The new build exited before it was ready while the previous one was still running; starting it again with the previous one stopped, as each rebuild will from now on.")
		r.restartApp(ctx, events)
		return
	}
	r.logf("The application exited before it was ready.")
	if r.proxy != nil && !r.appRunning() {
		r.proxy.fail("the application exited before it was ready")
	}
}

// stopApp interrupts the running application and its children, and kills
// them if they have not exited within stopGrace. This is the stop for dev
// itself ending, so the application runs its whole shutdown.
func (r *devRebuilder) stopApp() { r.stopInstance(r.takeServing(), false) }

// replaceApp stops the running application to make way for a new build.
//
// A Lemmego application told to stop by an interrupt waits half a second for
// a second signal before it decides how to shut down: a second signal means
// a watcher is replacing it, and it gives open connections 100ms and skips
// closing its providers, which the replacement is about to open again; none
// means somebody pressed Ctrl+C, and it waits up to two seconds for open
// connections and then closes every provider. That half second, and the two
// seconds with an event stream or a WebSocket open, were spent on every save.
// So the interrupt is followed by a terminate, repeated until the process
// exits — the first may land before the application is listening for it —
// and a process that ignores them is killed after restartGrace.
func (r *devRebuilder) replaceApp() { r.stopInstance(r.takeServing(), true) }

// takeServing removes the serving instance from the rebuilder and returns it.
func (r *devRebuilder) takeServing() *devInstance {
	r.mu.Lock()
	defer r.mu.Unlock()
	instance := r.serving
	r.serving = nil
	return instance
}

func (r *devRebuilder) stopInstance(instance *devInstance, replacing bool) {
	if instance == nil {
		return
	}
	cmd, exited := instance.cmd, instance.exited
	select {
	case <-exited:
		return
	default:
	}
	interruptProcessGroup(cmd)
	grace := r.stopGrace
	if replacing && r.restartGrace > 0 {
		grace = r.restartGrace
	}
	deadline := time.NewTimer(grace)
	defer deadline.Stop()
	var again <-chan time.Time
	if replacing {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		again = ticker.C
	}
	for {
		select {
		case <-exited:
			return
		case <-again:
			terminateProcessGroup(cmd)
		case <-deadline.C:
			killProcessGroup(cmd)
			<-exited
			return
		}
	}
}

// newDevRebuilder is the rebuilder `lemmego dev` runs: the configured build
// command through the shell, and the configured binary with env added to the
// environment, their output prefixed.
func newDevRebuilder(cfg devBuildConfig, env []string, readyURL string, out io.Writer) *devRebuilder {
	prefix := processPrefix("go")
	readyAddr := ""
	if u, err := url.Parse(readyURL); err == nil {
		readyAddr = u.Host
	}
	return &devRebuilder{
		readyAddr: readyAddr, readyURL: readyURL,
		buildCommand: func() *exec.Cmd {
			cmd := shellCommand(cfg.Cmd)
			cmd.Env = append(os.Environ(), env...)
			return cmd
		},
		appCommand: func(extra []string) *exec.Cmd {
			cmd := exec.Command(cfg.Bin, cfg.ArgsBin...)
			cmd.Env = append(append(os.Environ(), env...), extra...)
			// Each process gets a writer of its own, closed when it exits, so
			// two builds running side by side during a swap cannot split each
			// other's lines.
			cmd.Stdout = prefixedWriter(out, processPrefix("app"))
			cmd.Stderr = cmd.Stdout
			return cmd
		},
		debounce:        25 * time.Millisecond,
		stopGrace:       5 * time.Second,
		restartGrace:    time.Second,
		stopBeforeBuild: runtime.GOOS == "windows",
		log:             prefixedWriter(out, prefix),
	}
}

// prefixedWriter writes each line to out behind prefix. Closing it ends the
// goroutine that does so.
func prefixedWriter(out io.Writer, prefix string) io.WriteCloser {
	pr, pw := io.Pipe()
	go func() {
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			if line := scanner.Text(); line != "" {
				fmt.Fprintf(out, "%s %s\n", prefix, line)
			}
		}
	}()
	return pw
}
