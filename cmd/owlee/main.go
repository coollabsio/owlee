// Command owlee is the Owlee server and its command line.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/ops"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/server"
	"github.com/coollabsio/owlee/internal/status"
)

func main() {
	platform.InitLogging(os.Getenv("OWLEE_ENV") == "development")
	in, done := parseCLI(os.Args[1:])
	if done != nil {
		if done.stderr {
			fmt.Fprint(os.Stderr, done.text)
			os.Exit(2)
		}
		fmt.Print(done.text)
		return
	}
	if err := run(in); err != nil {
		fmt.Fprintf(os.Stderr, "owlee: %s\n", err)
		os.Exit(1)
	}
}

func version() string { return platform.Version }

func run(in invocation) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch in.command.path() {
	case "owlee serve":
		return serve(ctx, in)
	case "owlee migrate":
		config, err := load(in)
		if err != nil {
			return err
		}
		if _, err := server.Boot(ctx, config); err != nil {
			return err
		}
		fmt.Println("migrations applied")
		return nil
	case "owlee seed":
		return seed(ctx, in)
	case "owlee backup":
		return backup(ctx, in)
	case "owlee db":
		config, err := load(in)
		if err != nil {
			return err
		}
		return databaseShell(&config)
	case "owlee healthcheck":
		return healthcheck()
	case "owlee setup-token init", "owlee setup-token rotate":
		return setupToken(ctx, in)
	case "owlee agent":
		return agent(ctx, in)
	}
	return user(ctx, in)
}

func load(in invocation) (platform.Config, error) {
	config, err := platform.ConfigFromEnv()
	if err != nil {
		return platform.Config{}, err
	}
	if database, ok := in.optional("database"); ok {
		config.DatabasePath = database
	}
	return config, nil
}

// sqliteOwner takes the ownership lock on SQLite. Postgres stays unlocked, so
// `setup-token` can run while the server is up.
func sqliteOwner(config *platform.Config) (*server.SQLiteOwner, error) {
	if config.DatabaseURL != "" {
		return nil, nil
	}
	return server.LockSQLite(config.DatabasePath)
}

func serve(ctx context.Context, in invocation) error {
	config, err := load(in)
	if err != nil {
		return err
	}
	if value, ok := in.optional("listen"); ok {
		config.ApplyListen(netip.MustParseAddrPort(value))
	}
	if err := config.CheckServeOrigin(); err != nil {
		return err
	}
	owner, err := sqliteOwner(&config)
	if err != nil {
		return err
	}
	defer owner.Release()
	a, err := server.Boot(ctx, config)
	if err != nil {
		return err
	}
	defer a.DB.Close()
	token, issued, err := accounts.InitializeSetupToken(ctx, a.DB, platform.Now())
	if err != nil {
		return err
	}
	if issued {
		fmt.Fprintf(os.Stderr, "Initial setup URL: %s\n", accounts.SetupURL(a.Config.PublicOrigin, token))
	}
	return server.Serve(ctx, a)
}

func seed(ctx context.Context, in invocation) error {
	config, err := load(in)
	if err != nil {
		return err
	}
	if err := ops.RefuseSeedInProduction(&config); err != nil {
		return err
	}
	a, err := server.Boot(ctx, config)
	if err != nil {
		return err
	}
	defer a.DB.Close()
	seeded, err := ops.Seed(ctx, a)
	if err != nil {
		return err
	}
	if seeded {
		fmt.Printf("seeded %s\n", app.DemoEmail)
		fmt.Printf("password: %s\n", app.DemoPassword)
	} else {
		fmt.Println("database already has an account; left it unchanged")
	}
	return nil
}

// backup uses `VACUUM INTO`, which reads one consistent snapshot, WAL
// included, so the server keeps running and no ownership lock is taken.
func backup(ctx context.Context, in invocation) error {
	config, err := load(in)
	if err != nil {
		return err
	}
	target := in.values["path"]
	if config.DatabaseURL != "" {
		return errors.New("owlee backup copies SQLite only. For Postgres, use pg_dump, for example " +
			"`pg_dump --format=custom --file=owlee.dump \"$OWLEE_DATABASE_URL\"`")
	}
	source := config.DatabasePath
	if info, err := os.Stat(source); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("no SQLite database at %s", source)
	}
	// VACUUM INTO fills an empty file and keeps its mode. The copy holds
	// password hashes and sealed secrets, so only the owner may read it.
	file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s already exists; choose a new file", target)
	}
	if err != nil {
		return err
	}
	file.Close()
	database, err := platform.Connect(ctx, platform.DatabaseConfig{Path: source, MaxConnections: 1})
	if err == nil {
		_, err = database.ExecContext(ctx, "VACUUM INTO $1", target)
		database.Close()
	}
	if err != nil {
		os.Remove(target)
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	fmt.Printf("backed up %s to %s (%s)\n", source, target, humanSize(info.Size()))
	return nil
}

func humanSize(bytes int64) string {
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KiB", float64(bytes)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(bytes)/(1024*1024))
}

// databaseShell replaces this process, so Ctrl+C reaches only the shell (it
// cancels the query, not the session).
func databaseShell(config *platform.Config) error {
	program, args, env, err := databaseShellCommand(config)
	if err != nil {
		return err
	}
	path, err := exec.LookPath(program)
	if err == nil {
		err = syscall.Exec(path, append([]string{program}, args...), append(os.Environ(), env...))
	}
	return fmt.Errorf("could not start %s: %w. Is it installed?", program, err)
}

// The password goes in PGPASSWORD, not the arguments, so other users cannot
// read it from the process list.
func databaseShellCommand(config *platform.Config) (program string, args, env []string, err error) {
	if config.DatabaseURL == "" {
		return "sqlite3", []string{config.DatabasePath}, nil, nil
	}
	parsed, err := url.Parse(config.DatabaseURL)
	if err != nil {
		return "", nil, nil, err
	}
	if password, has := parsed.User.Password(); has {
		env = []string{"PGPASSWORD=" + password}
		parsed.User = url.User(parsed.User.Username())
	}
	return "psql", []string{parsed.String()}, env, nil
}

func healthcheck() error {
	config, err := platform.ConfigFromEnv()
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health/ready", config.Port))
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("health returned %s", response.Status)
	}
	return nil
}

func setupToken(ctx context.Context, in invocation) error {
	action := in.command.name
	config, err := load(in)
	if err != nil {
		return err
	}
	owner, err := sqliteOwner(&config)
	if err != nil {
		return err
	}
	defer owner.Release()
	a, err := server.Boot(ctx, config)
	if err != nil {
		return err
	}
	defer a.DB.Close()
	origin, ok := in.optional("origin")
	if !ok {
		origin = a.Config.PublicOrigin
	}
	now := platform.Now()
	if action == "rotate" {
		token, err := accounts.RotateSetupToken(ctx, a.DB, now)
		if err != nil {
			return err
		}
		fmt.Println(accounts.SetupURL(origin, token))
		return nil
	}
	token, issued, err := accounts.InitializeSetupToken(ctx, a.DB, now)
	if err != nil {
		return err
	}
	if issued {
		fmt.Println(accounts.SetupURL(origin, token))
	} else {
		fmt.Println("setup token already exists or setup is complete")
	}
	return nil
}

func user(ctx context.Context, in invocation) error {
	config, err := load(in)
	if err != nil {
		return err
	}
	owner, err := sqliteOwner(&config)
	if err != nil {
		return err
	}
	defer owner.Release()
	a, err := server.Boot(ctx, config)
	if err != nil {
		return err
	}
	defer a.DB.Close()
	message, err := userCommand(ctx, a, in.command.name, in.values["email"], in)
	if err != nil {
		return err
	}
	fmt.Println(message)
	return nil
}

func userCommand(ctx context.Context, a *app.App, action, email string, flags invocation) (string, error) {
	now := platform.Now()
	existing := func() (*app.User, error) {
		found, err := app.UserByEmail(ctx, a.DB, platform.NormalizeEmail(email))
		if err != nil {
			return nil, err
		}
		if found == nil {
			return nil, fmt.Errorf("no account for %s", email)
		}
		return found, nil
	}
	var auditAction, done string
	var target *app.User
	var err error
	switch action {
	case "create":
		var password string
		if password, err = readPassword(flags.switches["password-stdin"]); err != nil {
			return "", err
		}
		var name *string
		if value, ok := flags.optional("name"); ok {
			name = &value
		}
		if target, err = accounts.CreateAccount(ctx, a, email, name, password, now); err != nil {
			return "", cliError(err)
		}
		auditAction, done = "user.created", "created"
	case "disable":
		if target, err = existing(); err != nil {
			return "", err
		}
		root, err := app.RootUserID(ctx, a.DB)
		if err != nil {
			return "", err
		}
		if root != nil && *root == target.ID {
			return "", errors.New("the root account cannot be disabled")
		}
		if err := accounts.DisableAccount(ctx, a, target.ID, true, now); err != nil {
			return "", cliError(err)
		}
		auditAction, done = "user.disabled", "disabled"
	case "enable":
		if target, err = existing(); err != nil {
			return "", err
		}
		if err := accounts.DisableAccount(ctx, a, target.ID, false, now); err != nil {
			return "", cliError(err)
		}
		auditAction, done = "user.enabled", "enabled"
	case "set-password":
		if target, err = existing(); err != nil {
			return "", err
		}
		password, err := readPassword(flags.switches["password-stdin"])
		if err != nil {
			return "", err
		}
		if err := accounts.ResetPassword(ctx, a, target.ID, password, now); err != nil {
			return "", cliError(err)
		}
		auditAction, done = "user.password_set", "set the password of"
	}
	id := target.ID.String()
	_ = app.InsertAudit(ctx, a.DB, nil, auditAction, "user", &id, now)
	return done + " " + target.Email, nil
}

// cliError prints a validation error as its field messages, in field order.
func cliError(err error) error {
	var typed *app.Error
	if !errors.As(err, &typed) {
		return err
	}
	switch typed.Kind {
	case app.KindValidation:
		names := make([]string, 0, len(typed.Problem.Fields))
		for name := range typed.Problem.Fields {
			names = append(names, name)
		}
		sort.Strings(names)
		messages := make([]string, len(names))
		for i, name := range names {
			messages[i] = typed.Problem.Fields[name]
		}
		return errors.New(strings.Join(messages, " "))
	case app.KindConflict:
		return errors.New(typed.Problem.Detail)
	}
	return err
}

// readPassword returns the first line of stdin, or asks twice on a terminal with echo off.
func readPassword(fromStdin bool) (string, error) {
	reader := bufio.NewReader(os.Stdin)
	readLine := func() (string, error) {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	if fromStdin {
		return readLine()
	}
	if !isTerminal(os.Stdin) {
		return "", errors.New("no terminal to ask for the password; pass --password-stdin")
	}
	ask := func(prompt string) (string, error) {
		fmt.Fprint(os.Stderr, prompt)
		setEcho(false)
		line, err := readLine()
		setEcho(true)
		fmt.Fprintln(os.Stderr)
		return line, err
	}
	password, err := ask("Password: ")
	if err != nil {
		return "", err
	}
	repeated, err := ask("Repeat password: ")
	if err != nil {
		return "", err
	}
	if repeated != password {
		return "", errors.New("the passwords do not match")
	}
	return password, nil
}

func setEcho(on bool) {
	arg := "-echo"
	if on {
		arg = "echo"
	}
	command := exec.Command("stty", arg)
	command.Stdin = os.Stdin
	_ = command.Run()
}

func agent(ctx context.Context, in invocation) error {
	configPath, ok := in.optional("config")
	if !ok {
		configPath = os.Getenv("OWLEE_AGENT_CONFIG")
	}
	targets, set, err := platform.ConnectivityTargetsFromEnv()
	if err != nil {
		return err
	}
	if !set {
		targets = platform.DevelopmentConfig().ConnectivityTargets
	}
	return status.RunAgent(ctx, in.values["server"], in.values["token"], configPath, targets)
}
