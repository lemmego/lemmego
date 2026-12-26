package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

type devProcess struct {
	name string
	cmd  *exec.Cmd
}

// ssrBundlePath is where `vite build --ssr` puts the renderer, following the
// @lemmego/vite ssrOutputDirectory used by the scaffold.
const ssrBundlePath = "bootstrap/ssr/ssr.js"

const defaultStandaloneRendererPort = 13714

func standaloneRendererPort() (int, error) {
	value := strings.TrimSpace(os.Getenv("INERTIA_SSR_PORT"))
	if value == "" {
		return defaultStandaloneRendererPort, nil
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("INERTIA_SSR_PORT must be a port from 1 to 65535, got %q", value)
	}
	return port, nil
}

// ssrWatchCommand rebuilds the standalone renderer's bundle on every change,
// through the project's own package manager. The output directory is left
// as it is: emptied, the bundle would be missing for the moment of each
// rebuild, and the renderer, restarting then, would fail to start.
func ssrWatchCommand(manager string) (string, []string) {
	args := []string{"vite", "build", "--ssr", "--watch", "--emptyOutDir", "false"}
	if manager == "npm" {
		return "npx", args
	}
	return manager, append([]string{"exec"}, args...)
}

// ssrRendererArgs runs the renderer, under node --watch when its bundle is
// being rebuilt, so that each rebuild is the one rendering.
func ssrRendererArgs(watching bool) []string {
	if watching {
		return []string{"--watch", ssrBundlePath}
	}
	return []string{ssrBundlePath}
}

func devSSRDisabled() bool {
	raw := strings.TrimSpace(os.Getenv("INERTIA_SSR"))
	enabled, err := strconv.ParseBool(raw)
	return err == nil && !enabled
}

var devCmd = &cobra.Command{
	Use:   "dev",
	Short: "Start the development server with hot reload",
	RunE: func(cmd *cobra.Command, args []string) error {
		devEnv, templProxy, err := devServerOverrides(cmd)
		if err != nil {
			return err
		}
		ssrPort, err := standaloneRendererPort()
		if err != nil {
			return err
		}
		if !isLemmegoProject() {
			fmt.Println("Error: This does not appear to be a Lemmego project directory.")
			return nil
		}
		if proxy, parseErr := url.Parse(templProxy); parseErr == nil && proxy.Host != "" && listening(proxy.Host) {
			return fmt.Errorf("application address %s is already in use; stop the running server or choose another port with --port", proxy.Host)
		}
		syncFrontendIfProject()

		var processes []devProcess

		// Vite first, and then wait for it, so ./public/hot is ready before
		// the Go app starts. Without it, the app may resolve a stale or
		// missing renderer URL, and strict SSR turns the first render into a
		// 500 rather than quietly falling back.
		//
		// lemmego/inertia re-resolves the address per render now, so this is
		// no longer the difference between working and not. It is the
		// difference between a clean start and a few seconds of errors on the
		// first page somebody opens, which is the first thing they see.
		// The standalone renderer is started first when a built bundle exists,
		// because that keeps server rendering out of Vite's reload loop.
		//
		// Rendering through the Vite dev server means Vite transforms the SSR
		// module graph on demand: measured on a real application, the first
		// render after Vite starts took the better part of a minute, which is
		// long enough that strict SSR reports it as a broken renderer rather
		// than a slow one. This process serves a bundle finished before it
		// started, so there is no warm-up and rebuilding the Go binary does
		// not touch it.
		//
		// The bundle is kept current beside it: `vite build --ssr --watch`
		// rebuilds it on every component change, and the renderer runs under
		// `node --watch`, which restarts it when the bundle changes. It used
		// to be only as current as the last manual `build:ssr`, so the server
		// drew one version of a page and the browser another: React threw
		// the server's markup away on every page changed since, and printed
		// a hydration error for each.
		appEnv := append([]string(nil), devEnv...)
		ssrDisabled := devSSRDisabled()
		if ssrDisabled {
			appEnv = append(appEnv, "INERTIA_SSR="+strings.TrimSpace(os.Getenv("INERTIA_SSR")))
		}
		if fileExists(ssrBundlePath) && !ssrDisabled {
			standaloneRendererURL := fmt.Sprintf("http://127.0.0.1:%d", ssrPort)
			watching := hasInertiaSSREntry() && fileExists("package.json")
			if watching {
				command, args := ssrWatchCommand(npmBinary())
				processes = append(processes, startDevProcess("ssr-build", ".", command, args...))
			}
			processes = append(processes, startDevProcess("ssr", ".", "node", ssrRendererArgs(watching)...))
			appEnv = append(appEnv, "INERTIA_SSR_URL="+standaloneRendererURL)
			fmt.Printf("Server rendering through %s (%s).\n", standaloneRendererURL, ssrBundlePath)
			if watching {
				fmt.Println("  The bundle rebuilds on each component change and the renderer restarts with it.")
			}
		}

		// vite gets the same variable, and not only for symmetry: when
		// something else is rendering, @inertiajs/vite's dev endpoint is dead
		// weight that is not free — it pulls every page component through
		// ssrLoadModule the moment the dev server starts listening, on the one
		// event loop that is also serving the client bundle. Measured on a real
		// application, a first page load spent nine seconds waiting for its
		// stylesheet behind that warm-up. The generated vite config reads this
		// variable and turns the endpoint off, so the renderer that is actually
		// being used is the only one doing the work.
		if fileExists("package.json") {
			processes = append(processes, startDevProcessWithEnv("vite", ".", appEnv, npmBinary(), "run", "dev"))
			waitForViteHotFile()
			if len(appEnv) == 0 && !ssrDisabled && fileExists("resources/js/ssr.tsx") {
				fmt.Println("Server rendering through the Vite dev server, so the first render " +
					"after startup is slow while it transforms the module graph.")
				fmt.Println("  Run `" + npmBinary() + " run build:ssr` once to render through the standalone server instead.")
			}
		}

		// The libSQL server before the Go app, for the reason vite comes first:
		// the Go process cannot boot without its database. The queue migrates
		// at startup, so a missing server is not a degraded start, it is a
		// panic -- and the client reports it as `failed to execute SQL:` with
		// an empty message, which says nothing about a server not being there.
		addr, dbPath, note, fatal := libsqlDevTarget()
		if note != "" {
			fmt.Println(note)
		}
		// A database that is known to be unusable stops `dev` here. Starting
		// the app anyway produces a panic and a stack trace that scroll the
		// explanation off the screen, which is how this was reported in the
		// first place.
		if fatal {
			return nil
		}
		if addr != "" {
			processes = append(processes, startDevProcess("libsql", ".", "sqld",
				"--db-path", dbPath, "--http-listen-addr", addr))
			waitForListener(addr, 15*time.Second)
			fmt.Printf("libSQL on http://%s, data in %s\n", addr, dbPath)
		}

		// The Go application: one build at a time, a change cancelling the
		// build in flight, the running binary replaced only by a build that
		// succeeded. See devbuild.go.
		buildCfg, err := readDevBuildConfig(".air.toml")
		if err != nil {
			return err
		}
		watcher, err := newDevWatcher(".", buildCfg)
		if err != nil {
			return fmt.Errorf(".air.toml: %w", err)
		}
		buildCtx, stopBuilds := context.WithCancel(context.Background())
		useProxy, _ := cmd.Flags().GetBool("proxy")
		if useProxy && strings.TrimSpace(os.Getenv("APP_URL")) == "" {
			// Behind the proxy the application listens on a port of its own,
			// and would otherwise build its URLs from that.
			appEnv = append(appEnv, "APP_URL="+templProxy)
		}
		rebuilder := newDevRebuilder(buildCfg, appEnv, templProxy, os.Stdout)
		if useProxy {
			ln, err := net.Listen("tcp", devListenAddress(cmd, templProxy))
			if err != nil {
				stopBuilds()
				return fmt.Errorf("listening for the application: %w", err)
			}
			rebuilder.proxy = newDevProxy()
			rebuilder.overlap = true
			go rebuilder.proxy.serve(buildCtx, ln)
		}
		watcher.log = rebuilder.log
		changes := watcher.Watch(buildCtx, 300*time.Millisecond)
		if watcher.polling {
			// A poll sees a save up to an interval late and may see half of
			// a burst; the longer quiet period gathers the rest.
			rebuilder.debounce = 200 * time.Millisecond
		}
		rebuilderDone := make(chan struct{})
		go func() {
			defer close(rebuilderDone)
			rebuilder.Run(buildCtx, changes)
		}()
		defer func() {
			stopBuilds()
			<-rebuilderDone
		}()

		// If templ files exist: templ generate --watch
		if hasTemplFiles() {
			EnsureBinary("templ")
			processes = append(processes, startDevProcess("templ", ".", "templ", "generate", "--watch", "--proxy", templProxy))
		}

		fmt.Println("Watching for changes; the Go server says Ready when it is listening. Press Ctrl+C to stop.")

		return waitForShutdown(processes)
	},
}

func addDevFlags(cmd *cobra.Command) {
	cmd.Flags().String("host", "", "Host address for the application server")
	cmd.Flags().Int("port", 0, "Port for the application server")
	cmd.Flags().Bool("proxy", true, "Serve the application through a proxy, so a rebuild replaces it without downtime; --proxy=false lets the application listen on the address itself")
}

// devListenAddress is the address the application would listen on itself:
// APP_HOST, or --host, and the port of url. An empty host is every
// interface, as it is for the application.
func devListenAddress(cmd *cobra.Command, url string) string {
	host := strings.TrimSpace(os.Getenv("APP_HOST"))
	if cmd.Flags().Changed("host") {
		host, _ = cmd.Flags().GetString("host")
		host = strings.TrimSpace(host)
	}
	port := "1490"
	if _, p, err := net.SplitHostPort(strings.TrimPrefix(url, "http://")); err == nil {
		port = p
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), port)
}

func devServerOverrides(cmd *cobra.Command) ([]string, string, error) {
	var env []string
	host := strings.TrimSpace(os.Getenv("APP_HOST"))
	port := 1490
	if value := strings.TrimSpace(os.Getenv("APP_PORT")); value != "" {
		parsed, err := strconv.Atoi(value)
		if err == nil && parsed >= 1 && parsed <= 65535 {
			port = parsed
		}
	}
	if cmd.Flags().Changed("host") {
		hostValue, _ := cmd.Flags().GetString("host")
		host = strings.TrimSpace(hostValue)
		if host == "" {
			return nil, "", fmt.Errorf("--host must not be empty")
		}
		env = append(env, "APP_HOST="+hostValue)
	}
	if cmd.Flags().Changed("port") {
		portValue, _ := cmd.Flags().GetInt("port")
		if portValue < 1 || portValue > 65535 {
			return nil, "", fmt.Errorf("--port must be from 1 to 65535, got %d", portValue)
		}
		port = portValue
		env = append(env, "APP_PORT="+strconv.Itoa(portValue))
	}

	proxyHost := host
	if proxyHost == "" || proxyHost == "0.0.0.0" || proxyHost == "::" {
		proxyHost = "localhost"
	} else {
		proxyHost = strings.Trim(proxyHost, "[]")
	}
	return env, "http://" + net.JoinHostPort(proxyHost, strconv.Itoa(port)), nil
}

func startDevProcess(name string, dir string, command string, args ...string) devProcess {
	return startDevProcessWithEnv(name, dir, nil, command, args...)
}

// startDevProcessWithEnv is startDevProcess with extra variables for the
// child, which is how the renderer's address reaches Vite.
func startDevProcessWithEnv(name string, dir string, env []string, command string, args ...string) devProcess {
	cmd := exec.Command(command, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}

	prefix := processPrefix(name)

	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()

	var wg sync.WaitGroup

	drain := func(r io.Reader) {
		defer wg.Done()
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				for _, line := range strings.Split(strings.TrimRight(string(buf[:n]), "\n"), "\n") {
					if line != "" {
						fmt.Printf("%s %s\n", prefix, line)
					}
				}
			}
			if err != nil {
				return
			}
		}
	}

	wg.Add(2)
	go drain(stdout)
	go drain(stderr)

	if err := cmd.Start(); err != nil {
		log.Fatalf("Failed to start %s: %v", name, err)
	}

	go wg.Wait()

	return devProcess{name: name, cmd: cmd}
}

func waitForShutdown(processes []devProcess) error {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	type processExit struct {
		process devProcess
		err     error
	}
	done := make(chan processExit, len(processes))
	for _, p := range processes {
		go func(proc devProcess) {
			done <- processExit{process: proc, err: proc.cmd.Wait()}
		}(p)
	}

	select {
	case sig := <-sigChan:
		fmt.Printf("\nReceived %s, shutting down...\n", sig)
		killAll(processes)
		return nil
	case exited := <-done:
		killAll(processes)
		if exited.err != nil {
			return fmt.Errorf("%s process exited unexpectedly: %w", exited.process.name, exited.err)
		}
		return fmt.Errorf("%s process exited unexpectedly", exited.process.name)
	}
}

func killAll(processes []devProcess) {
	for _, p := range processes {
		if p.cmd.Process != nil {
			p.cmd.Process.Signal(syscall.SIGTERM)
		}
	}
	for _, p := range processes {
		if p.cmd.Process != nil {
			p.cmd.Process.Wait()
		}
	}
}

func hasTemplFiles() bool {
	found := false
	_ = filepath.WalkDir(".", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && filepath.Ext(path) == ".templ" {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func fileExists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

func processPrefix(name string) string {
	colors := map[string]string{
		"go":    "\033[36m", // cyan
		"app":   "\033[34m", // blue
		"templ": "\033[32m", // green
		"vite":  "\033[35m", // magenta
	}
	reset := "\033[0m"
	c, ok := colors[name]
	if !ok {
		c = "\033[33m" // yellow default
	}
	return fmt.Sprintf("%s[%s]%s", c, name, reset)
}

// viteHotPath mirrors lemmego/inertia's ViteHotPath. It is duplicated rather
// than imported because the CLI must build without the framework in its
// dependency graph.
const viteHotPath = "public/hot"

// viteStartupBudget bounds the wait for the dev server. It is generous
// because a cold Vite with a large dependency graph is slow, and cheap to
// overrun because exceeding it only means proceeding anyway.
const viteStartupBudget = 20 * time.Second

// waitForViteHotFile blocks until Vite publishes its address, or the budget
// expires.
//
// Not fatal on timeout: a project may have a package.json and no Vite, or a
// dev server that fails for reasons of its own, and in both cases the right
// answer is to start the Go server and let its own errors say so rather than
// to refuse to run.
func waitForViteHotFile() {
	// A stale hot file from a previous run would be believed instantly and
	// point at a dev server that is gone. Vite rewrites it on boot, so the
	// wait is for a file newer than this moment.
	started := time.Now()
	if info, err := os.Stat(viteHotPath); err == nil && info.ModTime().Before(started) {
		_ = os.Remove(viteHotPath)
	}

	fmt.Print("> Waiting for the Vite dev server")
	deadline := started.Add(viteStartupBudget)
	for ticks := 0; time.Now().Before(deadline); ticks++ {
		if fileExists(viteHotPath) {
			fmt.Println(" ready")
			return
		}
		if ticks > 0 && ticks%10 == 0 {
			fmt.Print(".")
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Println(" not yet; starting the server anyway")
}

// libsqlDevTarget decides whether `dev` should start a libSQL server, and
// where it should keep its data.
//
// The data directory is a property of the server, not of the application: a
// project configured for libSQL knows only DB_URL. So this is the one place
// that decides where a local database lives, and `lemmego dev` is the right
// place for it -- the alternative is every developer remembering to start a
// server by hand, which is what made a generated libsql project fail to boot
// with no hint as to why.
//
// Four conditions, each one a case that would otherwise be wrong:
//
//   - DB_DRIVER must be libsql. Nothing else wants a libSQL server.
//   - the URL must be loopback. A project pointed at a hosted libSQL already
//     has a database; starting a local one would at best be ignored and at
//     worst answer on a port the application prefers.
//   - nothing may be listening already. Somebody running sqld themselves, by
//     hand or in Docker, must not get a second one fighting for the port.
//   - sqld must be installed, and missing is a note rather than a fatal:
//     `dev` starting nothing is better than `dev` refusing to run, and the
//     note says what to do.
func libsqlDevTarget() (addr, dbPath, note string, fatal bool) {
	if envValue("DB_DRIVER") != "libsql" {
		return "", "", "", false
	}
	raw := envValue("DB_URL")
	if raw == "" {
		return "", "", "note: DB_DRIVER is libsql but DB_URL is unset, so no database server was started.", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return "", "", fmt.Sprintf("note: DB_URL (%s) is not a URL, so no database server was started.", raw), false
	}
	if !isLoopbackHost(parsed.Hostname()) {
		// A hosted database. Nothing to start, and nothing worth saying.
		return "", "", "", false
	}
	host := parsed.Host
	if parsed.Port() == "" {
		host = net.JoinHostPort(parsed.Hostname(), "8080")
	}
	if listening(host) {
		if why := notServing(host); why != "" {
			return "", "", fmt.Sprintf(
				"error: something is listening on %s but cannot serve a query: %s\n"+
					"       That is usually a server left over from a previous project, or one\n"+
					"       whose data directory was removed under it -- it keeps its HTTP\n"+
					"       listener and fails every statement, so the application would panic\n"+
					"       against it. Stop it and run `lemmego dev` again.", host, why), true
		}
		return "", "", fmt.Sprintf("libSQL is already listening on http://%s, so `dev` left it alone.", host), false
	}
	if !HasBinary("sqld") {
		return "", "", "note: DB_DRIVER is libsql and nothing is listening on " + host + ", " +
			"so the application will not boot.\n      Install sqld (brew install libsql) or start one yourself.", false
	}
	root, err := os.Getwd()
	if err != nil {
		return "", "", "", false
	}
	// Absolute on purpose: --db-path is relative to sqld's working directory,
	// so a relative one silently creates a second, empty database whenever
	// sqld is started from anywhere else, and every table then looks as though
	// it was never migrated.
	return host, filepath.Join(root, "storage", "data", "libsql"), "", false
}

// envValue reads one key out of the project's .env.
//
// `dev` needs two values before the application has read anything, and it is
// not the application: loading a whole configuration system to find a port
// would mean `dev` failing for the same reasons the application fails, which
// is the opposite of useful.
func envValue(key string) string {
	raw, err := os.ReadFile(".env")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(name) != key {
			continue
		}
		return strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return ""
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func listening(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func waitForListener(addr string, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if listening(addr) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// notServing returns why a libSQL server cannot answer a query, or "" when it
// can. Something being bound to the port is not the same thing, and the
// difference is a real failure rather than a hypothetical one.
//
// A sqld whose --db-path has been deleted under it -- a project regenerated
// while a server from the previous one was still running -- keeps its HTTP
// listener up and fails every statement with
// `error code 500: unable to open database file`. A TCP dial cannot tell that
// apart from a healthy server, so `dev` left the dead one alone and the
// application panicked against it, reporting a message that names no server
// and reads like a framework bug.
func notServing(addr string) string {
	body := `{"requests":[{"type":"execute","stmt":{"sql":"SELECT 1"}},{"type":"close"}]}`
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post("http://"+addr+"/v2/pipeline",
		"application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return err.Error()
	}
	if resp.StatusCode != http.StatusOK {
		// The status code alone is the least useful thing available. sqld puts
		// the reason in the body -- "unable to open database file: <path>" is
		// the one that matters, because it names the directory that went away.
		if detail := firstLine(string(raw)); detail != "" {
			return fmt.Sprintf("HTTP %d: %s", resp.StatusCode, detail)
		}
		return fmt.Sprintf("HTTP %d", resp.StatusCode)
	}

	// The Hrana pipeline answers 200 with a per-request error inside, so the
	// status code alone says nothing.
	var answer struct {
		Results []struct {
			Type  string `json:"type"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		// Not a libSQL server at all. Something else owns this port.
		return "the response is not a libSQL pipeline reply"
	}
	if len(answer.Results) == 0 {
		return "the server answered with no result"
	}
	if first := answer.Results[0]; first.Type == "error" {
		message := strings.TrimSpace(first.Error.Message)
		if message == "" {
			message = "an error with no message"
		}
		return firstLine(message)
	}
	return ""
}

// firstLine is the readable part of a server's complaint: the rest is a path
// repeated, or a stack of wrapped errors that does not help somebody reading
// one line in a terminal.
func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	if len(line) > 200 {
		line = line[:200] + "..."
	}
	return line
}
