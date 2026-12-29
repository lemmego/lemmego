package emailcheck

import "sync"

// resetBuiltin forgets the built list, so a test can watch it being built.
// Tests in this package do not run in parallel, so nothing reads the old
// value while it is replaced.
func resetBuiltin() { builtinOnce = sync.OnceValue(buildBuiltin) }
