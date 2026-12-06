//go:build darwin || freebsd || openbsd || netbsd || dragonfly

package fsnotify

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// awaitEvent reads events until one names name with op, or d passes.
func awaitEvent(t *testing.T, w *Watcher, name string, op Op, d time.Duration) bool {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case e := <-w.Events:
			if e.Name == name && e.Has(op) {
				return true
			}
		case err := <-w.Errors:
			t.Fatal(err)
		case <-deadline:
			return false
		}
	}
}

// descriptorsOn counts this process's descriptors on the inode of path.
func descriptorsOn(path string) int {
	var want syscall.Stat_t
	if syscall.Stat(path, &want) != nil {
		return 0
	}
	n := 0
	for fd := 0; fd < 1024; fd++ {
		var st syscall.Stat_t
		if syscall.Fstat(fd, &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino {
			n++
		}
	}
	return n
}

// A directory that the application adds as soon as its Create arrives is registered once: the reader and Add must not both
// open it (github.com/fsnotify/fsnotify/issues/783, the second race).
func TestKqueueAddOfANewDirectoryRegistersItOnce(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Add(dir); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	for i := 0; i < 200; i++ {
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if !awaitEvent(t, w, sub, Create, 5*time.Second) {
			t.Fatalf("round %d: no Create for %s", i, sub)
		}
		if err := w.Add(sub); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		if n := descriptorsOn(sub); n != 1 {
			t.Fatalf("round %d: %d descriptors on %s, want 1", i, n, sub)
		}
		if err := w.Remove(sub); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(sub); err != nil {
			t.Fatal(err)
		}
		awaitEvent(t, w, sub, Remove, 200*time.Millisecond)
	}
}

// A file that is removed as soon as its Create arrives does not keep the name from being reported later: a file of the same name
// created afterwards gets its Create (github.com/fsnotify/fsnotify/issues/783, the first race).
func TestKqueueFileCreatedAgainAfterAnImmediateRemoveIsReported(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Add(dir); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "f")
	for i := 0; i < 200; i++ {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if !awaitEvent(t, w, f, Create, 5*time.Second) {
			t.Fatalf("round %d: no Create for %s", i, f)
		}
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
		awaitEvent(t, w, f, Remove, 200*time.Millisecond)
	}
}

// Adding a folder that already holds files registers each file once and returns; the registration of the files does not wait for
// the registration of the folder (github.com/fsnotify/fsnotify/issues/783, the second race, with a non-empty folder).
func TestKqueueAddOfAFolderWithFilesReturns(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	done := make(chan error, 1)
	go func() { done <- w.Add(dir) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Add of a folder with files did not return")
	}
	k := w.b.(*kqueue)
	k.watches.mu.RLock()
	n := len(k.watches.wd)
	k.watches.mu.RUnlock()
	if n != 4 {
		t.Fatalf("%d descriptors registered, want 4 (the folder and its three files)", n)
	}
}

// A write made as soon as the Create of a new file arrives gives a Write: the file is registered before its Create is sent, so
// the write cannot land between the Create and the registration.
func TestKqueueAWriteAtTheCreateOfAFileGivesAWrite(t *testing.T) {
	for i := 0; i < 200; i++ {
		dir := t.TempDir()
		w, err := NewWatcher()
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Add(dir); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if !awaitEvent(t, w, file, Create, 5*time.Second) {
			t.Fatalf("round %d: no Create for %s", i, file)
		}
		if err := os.WriteFile(file, []byte("written at the create"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !awaitEvent(t, w, file, Write, 2*time.Second) {
			t.Fatalf("round %d: no Write for %s after a write at its Create", i, file)
		}
		w.Close()
	}
}
