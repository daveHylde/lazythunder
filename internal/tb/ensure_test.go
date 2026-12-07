package tb

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Two CLI runs at once must not both start Thunderbird: the second sees the
// first one's process once it holds the start lock.
func TestEnsureStartsThunderbirdOnce(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var started atomic.Int32
	newClient := func() *Client {
		return &Client{
			Socket:  filepath.Join(t.TempDir(), "none.sock"),
			running: func() bool { return started.Load() > 0 },
			launch: func() error {
				time.Sleep(100 * time.Millisecond) // the gap between checking and the process showing up
				started.Add(1)
				return nil
			},
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { newClient().Ensure(ctx, func(string) {}) })
	}
	wg.Wait()
	if n := started.Load(); n != 1 {
		t.Errorf("started Thunderbird %d times, want 1", n)
	}
}

func TestDownloadLeavesNoPartialFile(t *testing.T) {
	c := fakeHub(t, func(op string, _ json.RawMessage) (any, *Error) {
		return map[string]string{"data": base64.StdEncoding.EncodeToString([]byte("PDF!"))}, nil
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "a.pdf")
	if err := c.Download(context.Background(), 5, "1.2", path); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 || fi.Size() != 4 {
		t.Fatalf("stat %v %v, want 4 bytes, mode 0600", fi, err)
	}
	// a symlink is written through, not replaced
	target := filepath.Join(t.TempDir(), "real.pdf")
	link := filepath.Join(dir, "link.pdf")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := c.Download(context.Background(), 5, "1.2", link); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "PDF!" {
		t.Errorf("symlink target holds %q", b)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink was replaced")
	}
	os.Remove(link)
	if err := c.Download(context.Background(), 5, "1.2", dir); err == nil {
		t.Fatal("download onto a directory succeeded")
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("left %d entries in the directory, want only a.pdf", len(es))
	}
}
