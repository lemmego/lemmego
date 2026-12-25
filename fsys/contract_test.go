package fsys_test

import (
	"testing"

	"lemmego.org/fsys"
	"lemmego.org/fsys/fsystest"
)

func TestLocalStorageKeepsTheDriverContract(t *testing.T) {
	fsystest.Driver(t, func(t *testing.T) fsys.Driver { return fsys.NewLocalStorage(t.TempDir()) })
}

func TestMemoryStorageKeepsTheDriverContract(t *testing.T) {
	fsystest.Driver(t, func(t *testing.T) fsys.Driver { return fsys.NewMemoryStorage() })
}
