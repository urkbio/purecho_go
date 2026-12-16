package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManagedControlStatusAndStop(t *testing.T) {
	dataDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	control, err := startManagedControl(dataDir, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer control.stopListener()
	defer control.removeState()

	response, err := managedRequest(dataDir, "/status", http.MethodGet)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status code = %d, want %d", response.StatusCode, http.StatusOK)
	}

	response, err = managedRequest(dataDir, "/stop", http.MethodPost)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("stop code = %d, want %d", response.StatusCode, http.StatusAccepted)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("stop request did not signal graceful shutdown")
	}
}

func TestManagedStateFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), managedStateFile)
	want := managedState{PID: 123, Port: 4567, Token: "0123456789012345678901234567890101234567890123456789012345678901"}
	if err := writeManagedState(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := readManagedState(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("state = %#v, want %#v", got, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidManagedStateIsRemovedOnlyWhenUnlocked(t *testing.T) {
	for command, run := range map[string]func(options) error{"status": showManagedStatus, "stop": stopManaged} {
		t.Run(command, func(t *testing.T) {
			dir := t.TempDir()
			path := managedStatePath(dir)
			if err := os.WriteFile(path, []byte("{broken"), 0600); err != nil {
				t.Fatal(err)
			}
			lock, err := acquireManagedLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if err := run(options{dataDir: dir}); err == nil {
				t.Fatal("command claimed nothing was running despite the active lock")
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("command modified the active directory's PID file: %v", err)
			}
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
			if err := run(options{dataDir: dir}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("invalid PID file was not removed: %v", err)
			}
		})
	}
}
