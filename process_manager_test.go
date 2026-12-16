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
