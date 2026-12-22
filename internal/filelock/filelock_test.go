package filelock

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestCrossProcessLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slot.lock")
	lock, err := Lock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	other, err := Lock(context.Background(), filepath.Join(filepath.Dir(path), "other.lock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=TestLockHelper$")
	cmd.Env = append(os.Environ(), "FILELOCK_LOCK="+path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("other process: %s: %v", output, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(exe, "-test.run=TestLockHelper$")
	cmd.Env = append(os.Environ(), "FILELOCK_LOCK="+path, "FILELOCK_UNLOCKED=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("released: %s: %v", output, err)
	}
}

func TestLockHelper(t *testing.T) {
	path := os.Getenv("FILELOCK_LOCK")
	if path == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	f, err := Lock(ctx, path)
	if os.Getenv("FILELOCK_UNLOCKED") == "1" {
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	} else if err == nil {
		_ = f.Close()
		t.Fatal("lock acquired while held in another process")
	}
}
