package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const managedStateFile = "purecho.pid"
const managedLockFile = "purecho.lock"
const serverShutdownTimeout = 20 * time.Second
const managedStopTimeout = serverShutdownTimeout + 10*time.Second
const managedStartupTimeout = 2 * time.Minute

var errInvalidManagedState = errors.New("invalid process metadata")
var errManagedLockHeld = errors.New("Purecho Go data directory is in use")

func acquireManagedLock(dataDir string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(dataDir, managedLockFile), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockProcessFile(file); err != nil {
		file.Close()
		if isProcessLockHeld(err) {
			return nil, errManagedLockHeld
		}
		return nil, fmt.Errorf("could not lock Purecho Go data directory: %w", err)
	}
	return file, nil
}

type managedState struct {
	PID   int    `json:"pid"`
	Port  int    `json:"port"`
	Token string `json:"token"`
}

type managedControl struct {
	server *http.Server
	path   string
	state  managedState
}

func managedStatePath(dataDir string) string { return filepath.Join(dataDir, managedStateFile) }

func startManagedControl(dataDir string, shutdown context.CancelFunc) (*managedControl, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("open local process control listener: %w", err)
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		listener.Close()
		return nil, err
	}
	state := managedState{PID: os.Getpid(), Port: listener.Addr().(*net.TCPAddr).Port, Token: hex.EncodeToString(secret)}
	path := managedStatePath(dataDir)
	if err := writeManagedState(path, state); err != nil {
		listener.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	control := &managedControl{path: path, state: state}
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !controlAuthorized(r, state.Token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "running\n")
	})
	mux.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !controlAuthorized(r, state.Token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, "stopping\n")
		go shutdown()
	})
	control.server = &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second, IdleTimeout: 3 * time.Second}
	go func() { _ = control.server.Serve(listener) }()
	return control, nil
}

func (control *managedControl) stopListener() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = control.server.Shutdown(ctx)
}

func (control *managedControl) removeState() {
	current, err := readManagedState(control.path)
	if err == nil && current.PID == control.state.PID && current.Token == control.state.Token {
		_ = os.Remove(control.path)
	}
}

func controlAuthorized(r *http.Request, token string) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return len(got) == len(token) && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func writeManagedState(path string, state managedState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".purecho-pid-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func readManagedState(path string) (managedState, error) {
	var state managedState
	data, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("%w in %s: %v", errInvalidManagedState, path, err)
	}
	token, err := hex.DecodeString(state.Token)
	if state.PID <= 0 || state.Port <= 0 || state.Port > 65535 || err != nil || len(token) != 32 {
		return state, fmt.Errorf("%w in %s", errInvalidManagedState, path)
	}
	return state, nil
}

func managedRequest(dataDir, endpoint, method string) (*http.Response, error) {
	state, err := readManagedState(managedStatePath(dataDir))
	if err != nil {
		return nil, err
	}
	return requestManagedState(state, endpoint, method)
}

func requestManagedState(state managedState, endpoint, method string) (*http.Response, error) {
	request, err := http.NewRequest(method, "http://127.0.0.1:"+strconv.Itoa(state.Port)+endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+state.Token)
	client := &http.Client{
		Timeout:       2 * time.Second,
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized {
		response.Body.Close()
		return nil, fmt.Errorf("process control authentication failed")
	}
	return response, nil
}

func showManagedStatus(opts options) error {
	response, err := managedRequest(opts.dataDir, "/status", http.MethodGet)
	if err != nil {
		if errors.Is(err, errInvalidManagedState) {
			return recoverInvalidManagedState(opts.dataDir)
		}
		if errors.Is(err, os.ErrNotExist) || isConnectionError(err) {
			return reportMissingProcess(opts.dataDir)
		}
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("status check failed: %s", response.Status)
	}
	state, _ := readManagedState(managedStatePath(opts.dataDir))
	fmt.Printf("Purecho Go is running (PID %d)\n", state.PID)
	return nil
}

func stopManaged(opts options) error {
	target, err := readManagedState(managedStatePath(opts.dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return reportMissingProcess(opts.dataDir)
	}
	if errors.Is(err, errInvalidManagedState) {
		return recoverInvalidManagedState(opts.dataDir)
	}
	if err != nil {
		return err
	}
	response, err := requestManagedState(target, "/stop", http.MethodPost)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || isConnectionError(err) {
			return reportMissingProcess(opts.dataDir)
		}
		return err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		return fmt.Errorf("stop request failed: %s", response.Status)
	}
	deadline := time.Now().Add(managedStopTimeout)
	for time.Now().Before(deadline) {
		current, err := readManagedState(managedStatePath(opts.dataDir))
		if errors.Is(err, os.ErrNotExist) || (err == nil && current != target) {
			fmt.Println("Purecho Go stopped")
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("shutdown is taking longer than expected; check %s", filepath.Join(opts.dataDir, "purecho.log"))
}

func reportMissingProcess(dataDir string) error {
	if _, err := os.Stat(filepath.Join(dataDir, managedLockFile)); err == nil {
		lock, err := acquireManagedLock(dataDir)
		if errors.Is(err, errManagedLockHeld) {
			return fmt.Errorf("Purecho Go data directory is in use, but the control endpoint is not ready")
		}
		if err != nil {
			return err
		}
		defer lock.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fmt.Println("Purecho Go is not running")
	return nil
}

func recoverInvalidManagedState(dataDir string) error {
	// The background process holds this lock until its database is closed.
	lock, err := acquireManagedLock(dataDir)
	if errors.Is(err, errManagedLockHeld) {
		return fmt.Errorf("Purecho Go may still be running: process metadata is invalid and the data directory is locked")
	}
	if err != nil {
		return err
	}
	defer lock.Close()

	path := managedStatePath(dataDir)
	_, err = readManagedState(path)
	switch {
	case errors.Is(err, errInvalidManagedState):
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Println("Purecho Go is not running; removed invalid process metadata")
	case errors.Is(err, os.ErrNotExist):
		fmt.Println("Purecho Go is not running")
	case err == nil:
		return fmt.Errorf("process metadata changed; retry the command")
	default:
		return err
	}
	return nil
}

func startManaged(opts options) error {
	if err := os.MkdirAll(opts.dataDir, 0755); err != nil {
		return err
	}
	if response, err := managedRequest(opts.dataDir, "/status", http.MethodGet); err == nil {
		response.Body.Close()
		if response.StatusCode == http.StatusOK {
			state, _ := readManagedState(managedStatePath(opts.dataDir))
			return fmt.Errorf("Purecho Go is already running (PID %d)", state.PID)
		}
		return fmt.Errorf("unexpected process status: %s", response.Status)
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errInvalidManagedState) && !isConnectionError(err) {
		return err
	} else if errors.Is(err, errInvalidManagedState) {
		log.Printf("%v; recovering process state if the data directory is unlocked", err)
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logFile, err := os.OpenFile(filepath.Join(opts.dataDir, "purecho.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		logFile.Close()
		return err
	}
	args := []string{"-data", opts.dataDir, "-templates", opts.templateDir, "-static", opts.staticDir}
	if opts.addr != "" {
		args = append(args, "-addr", opts.addr)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = opts.baseDir, devNull, logFile, logFile
	configureBackgroundProcess(cmd)
	if err := cmd.Start(); err != nil {
		devNull.Close()
		logFile.Close()
		return err
	}
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	_ = devNull.Close()
	_ = logFile.Close()
	deadline := time.Now().Add(managedStartupTimeout)
	for time.Now().Before(deadline) {
		state, err := readManagedState(managedStatePath(opts.dataDir))
		if err == nil && state.PID == pid {
			response, err := requestManagedState(state, "/status", http.MethodGet)
			if err == nil {
				response.Body.Close()
				if response.StatusCode == http.StatusOK {
					fmt.Printf("Purecho Go started in background (PID %d)\n", pid)
					fmt.Printf("Log: %s\n", filepath.Join(opts.dataDir, "purecho.log"))
					return nil
				}
			}
		}
		select {
		case <-exited:
			return fmt.Errorf("Purecho Go exited during startup; check %s", filepath.Join(opts.dataDir, "purecho.log"))
		case <-time.After(100 * time.Millisecond):
		}
	}
	// Do not report a failed start while leaving that new child running.
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("startup timed out and the child could not be stopped: %w", err)
	}
	<-exited
	return fmt.Errorf("Purecho Go did not become ready within %s; check %s", managedStartupTimeout, filepath.Join(opts.dataDir, "purecho.log"))
}

func isConnectionError(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061))
}
