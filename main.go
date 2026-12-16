package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"purecho-go/internal/auth"
	"purecho-go/internal/config"
	"purecho-go/internal/store"
	"purecho-go/internal/web"
)

type options struct {
	command, addr, dataDir, templateDir, staticDir string
	resetPassword, internalRun                     bool
	baseDir                                        string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(args []string) error {
	opts, err := parseOptions(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if err := resolvePaths(&opts); err != nil {
		return err
	}
	switch opts.command {
	case "start":
		return startManaged(opts)
	case "stop":
		return stopManaged(opts)
	case "status":
		return showManagedStatus(opts)
	}
	if opts.resetPassword {
		return runPasswordReset(opts.dataDir)
	}
	return runServer(opts)
}

func parseOptions(args []string) (options, error) {
	opts := options{command: "run", addr: "0.0.0.0:5000", dataDir: "./data", templateDir: "./templates", staticDir: "./static"}
	if len(args) > 0 && (args[0] == "start" || args[0] == "stop" || args[0] == "status") {
		opts.command, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("purecho-go", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&opts.addr, "addr", opts.addr, "HTTP listen address")
	fs.StringVar(&opts.dataDir, "data", opts.dataDir, "database, backups and process files directory")
	fs.StringVar(&opts.templateDir, "templates", opts.templateDir, "Go HTML template directory")
	fs.StringVar(&opts.staticDir, "static", opts.staticDir, "static asset directory")
	fs.BoolVar(&opts.resetPassword, "reset-admin-password", false, "reset the administrator password interactively")
	fs.BoolVar(&opts.internalRun, "internal-run", false, flagNoOpDescription)
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if fs.NArg() != 0 {
		return opts, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	return opts, nil
}

const flagNoOpDescription = "internal process manager option"

func resolvePaths(opts *options) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	opts.baseDir = filepath.Dir(exe)
	if cwd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(cwd, "templates")); err == nil {
			opts.baseDir = cwd
		}
	}
	opts.baseDir, err = filepath.Abs(opts.baseDir)
	if err != nil {
		return err
	}
	if opts.dataDir == "./data" {
		opts.dataDir = filepath.Join(opts.baseDir, "data")
	}
	if opts.templateDir == "./templates" {
		opts.templateDir = filepath.Join(opts.baseDir, "templates")
	}
	if opts.staticDir == "./static" {
		opts.staticDir = filepath.Join(opts.baseDir, "static")
	}
	for _, path := range []*string{&opts.dataDir, &opts.templateDir, &opts.staticDir} {
		*path, err = filepath.Abs(*path)
		if err != nil {
			return err
		}
	}
	return nil
}

func runServer(opts options) error {
	if err := os.MkdirAll(filepath.Join(opts.dataDir, "backups"), 0755); err != nil {
		return err
	}
	if opts.internalRun {
		lock, err := acquireManagedLock(opts.dataDir)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	db, err := store.Open(filepath.Join(opts.dataDir, "blog.db"))
	if err != nil {
		return err
	}
	var control *managedControl
	defer func() {
		if err := db.Close(); err != nil {
			log.Printf("close SQLite: %v", err)
		}
		if control != nil {
			control.stopListener()
			control.removeState()
		}
	}()
	if err := db.EnsureAdmin(); err != nil {
		return err
	}
	cfg, err := config.Load(opts.baseDir, opts.dataDir)
	if err != nil {
		return err
	}
	password, err := db.CreateInitialAdminIfNeeded()
	if err != nil {
		return err
	}
	if password != "" {
		log.Printf("首次启动管理员密码（请登录后修改）：%s", password)
	}
	manager, err := web.New(db, cfg, opts.templateDir, opts.staticDir, filepath.Join(opts.dataDir, "backups"), auth.Manager{Secret: cfg.Secret})
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: opts.addr, Handler: manager.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       60 * time.Second,
	}
	listener, err := net.Listen("tcp", opts.addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	if opts.internalRun {
		control, err = startManagedControl(opts.dataDir, cancel)
		if err != nil {
			return err
		}
	}
	log.Printf("Purecho Go listening on http://%s", opts.addr)
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	log.Print("Purecho Go is waiting for active HTTP requests to finish")
	shutdownCtx, finishShutdown := context.WithTimeout(context.Background(), serverShutdownTimeout)
	defer finishShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		log.Printf("HTTP shutdown exceeded %s; closing remaining connections", serverShutdownTimeout)
		return server.Close()
	}
	return nil
}

func runPasswordReset(dataDir string) error {
	if err := os.MkdirAll(filepath.Join(dataDir, "backups"), 0755); err != nil {
		return err
	}
	db, err := store.Open(filepath.Join(dataDir, "blog.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.EnsureAdmin(); err != nil {
		return err
	}
	if err := resetPassword(db); err != nil {
		return err
	}
	return nil
}

func resetPassword(db *store.Store) error {
	if !isTerminal(os.Stdin) {
		return fmt.Errorf("password reset requires an interactive terminal")
	}
	first, err := readHidden("新管理员密码（至少 8 个字符）: ")
	if err != nil {
		return err
	}
	if len([]rune(first)) < 8 {
		return fmt.Errorf("密码至少需要 8 个字符")
	}
	second, err := readHidden("再次输入新密码: ")
	if err != nil {
		return err
	}
	if first != second {
		return fmt.Errorf("两次输入的密码不一致")
	}
	if err := db.SetPassword(first); err != nil {
		return err
	}
	fmt.Println("管理员密码已重置。现在可以正常启动 Purecho Go 并使用新密码登录。")
	return nil
}

func readHidden(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	var value string
	var err error
	if isWindows() {
		value, err = readHiddenWindows()
	} else {
		value, err = readHiddenUnix()
	}
	fmt.Fprintln(os.Stderr)
	return value, err
}

func readHiddenUnix() (string, error) {
	if err := runTerminalCommand("stty", "-echo"); err != nil {
		return "", fmt.Errorf("无法关闭终端回显：%w", err)
	}
	defer func() { _ = runTerminalCommand("stty", "echo") }()
	return readLine()
}

func readHiddenWindows() (string, error) { return readHiddenWindowsConsole() }
