package cache

import "sync"

var (
	globalMu sync.RWMutex
	global   *Cache
)

// SetGlobal installs the process-wide cache the package-level functions fall
// back to when their context carries no application. The Provider calls it at
// boot; tests call it with nil to tear it down.
func SetGlobal(c *Cache) {
	globalMu.Lock()
	global = c
	globalMu.Unlock()
}

// Global returns the installed cache, or nil.
func Global() *Cache {
	globalMu.RLock()
	defer globalMu.RUnlock()
	return global
}

// swapGlobal installs c only if the installed cache is old, reporting whether
// it did.
func swapGlobal(old, c *Cache) bool {
	globalMu.Lock()
	defer globalMu.Unlock()
	if global != old {
		return false
	}
	global = c
	return true
}
