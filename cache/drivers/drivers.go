// Package drivers registers every built-in cache store.
//
// Import it for its side effects when an application wants all of them
// available to configuration:
//
//	import _ "lemmego.org/cache/drivers"
//
// To keep a Redis client out of a binary that will never use one, import only
// the stores you need instead:
//
//	import _ "lemmego.org/cache/store/memory"
//	import _ "lemmego.org/cache/store/file"
package drivers

import (
	_ "lemmego.org/cache/store/file"
	_ "lemmego.org/cache/store/memory"
	_ "lemmego.org/cache/store/null"
	_ "lemmego.org/cache/store/redis"
)
