package fs

import (
	"sync"
	"testing"

	"lemmego.org/fsys"
)

func TestDiskConcurrentCacheAccess(t *testing.T) {
	fm := NewFileSystem(&Config{Default: "local", Disks: map[string]fsys.Disk{"local": fsys.LocalDisk(t.TempDir())}})

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				disk, err := fm.Disk("local")
				if err != nil || disk == nil {
					t.Errorf("Disk() = %v, %v", disk, err)
				}
			}
		}()
	}
	wg.Wait()
}
