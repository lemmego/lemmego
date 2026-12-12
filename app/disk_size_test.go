package app

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
)

// readOnlyDisk serves one file's bytes and is not a Sizer. Embedding the
// interface leaves every method it does not override nil, which is fine: the
// tests call only Read.
type readOnlyDisk struct {
	Disk
	contents []byte
	reads    int
}

func (d *readOnlyDisk) Read(string) (io.ReadCloser, error) {
	d.reads++
	return io.NopCloser(bytes.NewReader(d.contents)), nil
}

// sizedDisk is a Sizer whose Read must not be reached.
type sizedDisk struct {
	readOnlyDisk
	size int64
}

func (d *sizedDisk) Size(string) (int64, error) { return d.size, nil }

func TestFileSizeAsksASizerRatherThanReading(t *testing.T) {
	disk := &sizedDisk{size: 1 << 30}
	size, err := FileSize(disk, "replays/a.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	if size != 1<<30 || disk.reads != 0 {
		t.Fatalf("size = %d after %d reads, want the Sizer's answer and no read", size, disk.reads)
	}
}

// A Disk written elsewhere, without Size, still gets an answer.
func TestFileSizeCountsTheBytesOfADiskWithoutSize(t *testing.T) {
	disk := &readOnlyDisk{contents: []byte("twelve bytes")}
	size, err := FileSize(disk, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if size != 12 {
		t.Fatalf("size = %d, want 12", size)
	}
}

type missingDisk struct{ Disk }

func (missingDisk) Read(string) (io.ReadCloser, error) { return nil, os.ErrNotExist }

func TestFileSizeReturnsTheReadError(t *testing.T) {
	if _, err := FileSize(missingDisk{}, "gone"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}
