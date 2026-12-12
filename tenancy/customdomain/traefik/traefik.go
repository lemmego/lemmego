// Package traefik routes custom hostnames at the origin through Traefik's
// file provider: one dynamic configuration file per hostname, holding a
// router for that Host and a service pointing at the application.
//
// It is the origin's half of a custom domain. An edge such as Cloudflare for
// SaaS (see customdomain.Edge) terminates TLS in front, and still forwards the
// customer's hostname to the origin, where Traefik needs a router for it or
// the request matches nothing. Write a hostname's route when the domain is
// verified, remove it when the domain goes, and Reconcile on a timer so the
// directory converges on the verified domains whatever was missed.
//
// File and router names follow the convention custom-<host, dots as hyphens>,
// so a directory written by an earlier deployment of the same application is
// read and managed as it is. The hostname of a file is read back from its
// Host() rule rather than guessed from that name, which is ambiguous.
package traefik

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Config says where the files go and where they send traffic.
type Config struct {
	// Dir is the directory Traefik's file provider watches.
	Dir string

	// ServiceURL is where a custom hostname's requests are sent, such as
	// "http://app:8080".
	ServiceURL string

	// EntryPoints the routers listen on. Empty means "websecure".
	EntryPoints []string

	// CertResolver names the resolver that obtains each hostname's
	// certificate. Empty writes "tls: {}", which serves the default
	// certificate or one the entry point's own configuration resolves.
	CertResolver string
}

// Routes reads and writes the route files in one directory.
type Routes struct{ cfg Config }

// New checks the configuration. Dir and ServiceURL are required: a route
// with nowhere to send traffic would answer every request with a 502.
func New(cfg Config) (*Routes, error) {
	if strings.TrimSpace(cfg.Dir) == "" {
		return nil, errors.New("traefik: Dir is required")
	}
	if strings.TrimSpace(cfg.ServiceURL) == "" {
		return nil, errors.New("traefik: ServiceURL is required")
	}
	if len(cfg.EntryPoints) == 0 {
		cfg.EntryPoints = []string{"websecure"}
	}
	return &Routes{cfg: cfg}, nil
}

// Write routes host to the application. The file is written beside its final
// name and renamed into place, so Traefik never reads half of one.
func (r *Routes) Write(host string) error {
	host, err := normalise(host)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.cfg.Dir, 0o755); err != nil {
		return fmt.Errorf("traefik: create %s: %w", r.cfg.Dir, err)
	}
	final := r.path(host)
	temporary := final + ".tmp"
	if err := os.WriteFile(temporary, []byte(r.yaml(host)), 0o644); err != nil {
		return fmt.Errorf("traefik: write %s: %w", temporary, err)
	}
	if err := os.Rename(temporary, final); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("traefik: rename %s: %w", final, err)
	}
	return nil
}

// Remove stops routing host. A host with no file is already removed.
func (r *Routes) Remove(host string) error {
	host, err := normalise(host)
	if err != nil {
		return err
	}
	if err := os.Remove(r.path(host)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("traefik: remove route for %s: %w", host, err)
	}
	return nil
}

// Exists reports whether host has a route file.
func (r *Routes) Exists(host string) bool {
	host, err := normalise(host)
	if err != nil {
		return false
	}
	_, err = os.Stat(r.path(host))
	return err == nil
}

// List returns the hostnames routed, read from each file's Host() rule, and
// the names of route files it could not read a hostname from.
func (r *Routes) List() (hosts []string, unreadable []string, err error) {
	files, err := filepath.Glob(filepath.Join(r.cfg.Dir, "custom-*.yml"))
	if err != nil {
		return nil, nil, err
	}
	for _, file := range files {
		body, readErr := os.ReadFile(file)
		match := hostRule.FindSubmatch(body)
		if readErr != nil || match == nil {
			unreadable = append(unreadable, filepath.Base(file))
			continue
		}
		hosts = append(hosts, string(match[1]))
	}
	sort.Strings(hosts)
	return hosts, unreadable, nil
}

// Reconcile makes the directory route exactly hosts: it writes a route for
// each, and removes every other route file, including ones it cannot read.
// It returns how many it wrote and removed.
func (r *Routes) Reconcile(hosts []string) (written, removed int, err error) {
	want := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		host, normErr := normalise(host)
		if normErr != nil {
			return written, removed, normErr
		}
		want[host] = true
		if !r.Exists(host) {
			if err := r.Write(host); err != nil {
				return written, removed, err
			}
			written++
		}
	}
	routed, unreadable, err := r.List()
	if err != nil {
		return written, removed, err
	}
	for _, host := range routed {
		if !want[host] {
			if err := r.Remove(host); err != nil {
				return written, removed, err
			}
			removed++
		}
	}
	for _, name := range unreadable {
		if err := os.Remove(filepath.Join(r.cfg.Dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return written, removed, fmt.Errorf("traefik: remove %s: %w", name, err)
		}
		removed++
	}
	return written, removed, nil
}

var hostRule = regexp.MustCompile("rule:\\s*\"Host\\(`([^`]+)`\\)\"")

// RouterName is the router a hostname's file defines.
func RouterName(host string) string {
	return "custom-" + strings.ReplaceAll(strings.ToLower(strings.TrimSpace(host)), ".", "-")
}

func (r *Routes) path(host string) string {
	return filepath.Join(r.cfg.Dir, RouterName(host)+".yml")
}

func (r *Routes) yaml(host string) string {
	router := RouterName(host)
	service := router + "-service"
	var b strings.Builder
	b.WriteString("http:\n  routers:\n")
	fmt.Fprintf(&b, "    %s:\n      rule: \"Host(`%s`)\"\n      entryPoints:\n", router, host)
	for _, entryPoint := range r.cfg.EntryPoints {
		fmt.Fprintf(&b, "        - %s\n", entryPoint)
	}
	if r.cfg.CertResolver != "" {
		fmt.Fprintf(&b, "      tls:\n        certResolver: %s\n", r.cfg.CertResolver)
	} else {
		b.WriteString("      tls: {}\n")
	}
	fmt.Fprintf(&b, "      service: %s\n  services:\n    %s:\n      loadBalancer:\n        servers:\n          - url: %q\n", service, service, r.cfg.ServiceURL)
	return b.String()
}

// normalise lowercases a hostname and refuses one that could not be a
// hostname, so nothing a customer typed can escape the directory or the rule.
func normalise(host string) (string, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || len(host) > 253 || !validHost.MatchString(host) {
		return "", fmt.Errorf("traefik: %q is not a hostname", host)
	}
	return host, nil
}

var validHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
