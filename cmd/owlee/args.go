package main

import (
	"fmt"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strings"
)

// The command line below defines the commands, help text, usage lines, and
// error texts that users and scripts see.

type option struct {
	long string
	// value is the value name, as `<VALUE>`. A switch has none.
	value      string
	help       string
	required   bool
	positional bool
	// emptyOK allows an empty value. Without it an empty value is a usage error.
	emptyOK bool
	env     string
	hideEnv bool
}

func (o option) isSwitch() bool { return o.value == "" }

// usage is the option as a usage line shows it.
func (o option) usage() string {
	switch {
	case o.positional && o.required:
		return "<" + o.value + ">"
	case o.positional:
		return "[" + o.value + "]"
	case o.isSwitch():
		return "--" + o.long
	}
	return "--" + o.long + " <" + o.value + ">"
}

type command struct {
	name, about string
	options     []option
	subcommands []*command
	parent      *command
}

func (c *command) path() string {
	if c.parent == nil {
		return c.name
	}
	return c.parent.path() + " " + c.name
}

func (c *command) subcommand(name string) *command {
	for _, sub := range c.subcommands {
		if sub.name == name {
			return sub
		}
	}
	return nil
}

func (c *command) option(long string) (option, bool) {
	for _, o := range c.options {
		if !o.positional && o.long == long {
			return o, true
		}
	}
	return option{}, false
}

func (c *command) positional() (option, bool) {
	for _, o := range c.options {
		if o.positional {
			return o, true
		}
	}
	return option{}, false
}

// longs are the long flags in declaration order, then `help`, and `version`
// on the root command.
func (c *command) longs() []string {
	var out []string
	for _, o := range c.options {
		if !o.positional {
			out = append(out, o.long)
		}
	}
	out = append(out, "help")
	if c.parent == nil {
		out = append(out, "version")
	}
	return out
}

func databaseOption(help string) option {
	return option{long: "database", value: "DATABASE", help: help}
}

const ignoredWithPostgres = "SQLite database file. Ignored when a Postgres URL is configured"

var cli = buildCLI()

func buildCLI() *command {
	origin := option{long: "origin", value: "ORIGIN", help: "Public origin to put in the URL. Defaults to OWLEE_PUBLIC_ORIGIN", emptyOK: true}
	email := option{long: "email", value: "EMAIL", required: true, emptyOK: true}
	passwordStdin := option{long: "password-stdin", help: "Read the password from the first line of standard input"}
	root := &command{name: "owlee", about: "Owlee status pages, incidents, and uptime monitoring", subcommands: []*command{
		{name: "serve", about: "Start the HTTP server and the check scheduler", options: []option{
			{long: "listen", value: "LISTEN", help: "Listen address, for example 127.0.0.1:43123", emptyOK: true},
			databaseOption(ignoredWithPostgres),
		}},
		{name: "migrate", about: "Apply migrations and exit", options: []option{databaseOption("")}},
		{name: "seed", about: "Create the demo account, monitors, status page, and incident history", options: []option{databaseOption("")}},
		{name: "backup", about: "Copy the SQLite database to a new file. Safe while Owlee is running. Keep OWLEE_APP_KEY with the copy: saved SMTP and channel secrets need it", options: []option{
			databaseOption("SQLite database file. Defaults to OWLEE_DATABASE_PATH"),
			{long: "path", value: "PATH", help: "File to write. Must not exist yet", required: true, positional: true},
		}},
		{name: "db", about: "Open an interactive SQL shell on the database: `psql` for Postgres, `sqlite3` for SQLite. Changes made in the shell skip every Owlee check. Make a backup first", options: []option{databaseOption(ignoredWithPostgres)}},
		{name: "healthcheck", about: "Exit successfully when /api/health/ready answers on the configured port"},
		{name: "setup-token", about: "One-time setup URL for the first owner account", options: []option{databaseOption(ignoredWithPostgres)}, subcommands: []*command{
			{name: "init", about: "Print a setup URL when setup is unfinished and no unused token is stored", options: []option{origin}},
			{name: "rotate", about: "Replace the unused setup token. Refuses after setup is complete. On SQLite, stop Owlee first. On Postgres, this can run while Owlee is up", options: []option{origin}},
		}},
		{name: "user", about: "Create an account, disable or enable it, or set its password. On SQLite, stop Owlee first. On Postgres, this can run while Owlee is up", options: []option{databaseOption(ignoredWithPostgres)}, subcommands: []*command{
			{name: "create", about: "Create a member account. Asks for the password unless --password-stdin is set", options: []option{
				email,
				{long: "name", value: "NAME", help: "Display name. Defaults to the part of the email before the @", emptyOK: true},
				passwordStdin,
			}},
			{name: "disable", about: "Block sign-in and end every session. The account's data stays", options: []option{email}},
			{name: "enable", about: "Allow a disabled account to sign in again", options: []option{email}},
			{name: "set-password", about: "Replace the password and end every session. Works for the root account too", options: []option{email, passwordStdin}},
		}},
		{name: "agent", about: "Run checks from this network and report them to a Owlee server. Checks come from a config file, OWLEE_AGENT_CHECK_<n>_<KEY> environment variables, or both", options: []option{
			{long: "server", value: "SERVER", help: "Owlee server URL, for example https://status.example.com", required: true, emptyOK: true, env: "OWLEE_AGENT_SERVER"},
			{long: "token", value: "TOKEN", help: "Token shown once when the agent was created", required: true, emptyOK: true, env: "OWLEE_AGENT_TOKEN", hideEnv: true},
			{long: "config", value: "CONFIG", help: "TOML file with [[check]] entries. Optional when the checks are in environment variables", env: "OWLEE_AGENT_CONFIG"},
		}},
	}}
	var link func(*command)
	link = func(c *command) {
		for _, sub := range c.subcommands {
			sub.parent = c
			link(sub)
		}
	}
	link(root)
	return root
}

// invocation is a parsed command line: the chosen command and its values,
// those of its parents included.
type invocation struct {
	command  *command
	values   map[string]string
	switches map[string]bool
}

func (in invocation) optional(name string) (string, bool) {
	value, ok := in.values[name]
	return value, ok
}

// outcome is a command line that ends the process before any command runs:
// help or the version on stdout (exit 0), or an error on stderr (exit 2).
type outcome struct {
	text   string
	stderr bool
}

func (o *outcome) Error() string { return o.text }

func helpOutcome(c *command) *outcome { return &outcome{text: helpText(c)} }

type cliErrorText struct {
	message, tip, usage string
}

func failure(e cliErrorText) *outcome {
	var b strings.Builder
	b.WriteString("error: " + e.message + "\n\n")
	if e.tip != "" {
		b.WriteString("  tip: " + e.tip + "\n\n")
	}
	if e.usage != "" {
		b.WriteString("Usage: " + e.usage + "\n\n")
	}
	b.WriteString("For more information, try '--help'.\n")
	return &outcome{text: b.String(), stderr: true}
}

// parseCLI reads the arguments. With no command it chooses `serve`.
func parseCLI(args []string) (invocation, *outcome) {
	in := invocation{command: cli, values: map[string]string{}, switches: map[string]bool{}}
	current := cli
	var used []string
	sawArgument := false
	trailing := false
	var pending *option
	finishPending := func() *outcome {
		if pending == nil {
			return nil
		}
		return failure(cliErrorText{message: fmt.Sprintf("a value is required for '%s' but none was supplied", pending.usage())})
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		isFlag := !trailing && strings.HasPrefix(arg, "-") && len(arg) > 1
		if pending != nil && !isFlag {
			if err := setValue(in, *pending, arg); err != nil {
				return in, err
			}
			used = append(used, pending.long)
			pending = nil
			continue
		}
		if !trailing && arg == "--" {
			if err := finishPending(); err != nil {
				return in, err
			}
			trailing = true
			continue
		}
		if isFlag && strings.HasPrefix(arg, "--") {
			name, value, hasValue := strings.Cut(arg[2:], "=")
			if name == "help" || (name == "version" && current == cli) {
				if hasValue {
					return in, failure(cliErrorText{
						message: fmt.Sprintf("unexpected value '%s' for '--%s' found; no more were expected", value, name),
						usage:   current.path() + " --" + name,
					})
				}
				if err := finishPending(); err != nil {
					return in, err
				}
				if name == "version" {
					return in, versionOutcome()
				}
				return in, helpOutcome(current)
			}
			spec, known := current.option(name)
			if !known {
				return in, unknownFlag(current, name, used, args[i+1:])
			}
			if err := finishPending(); err != nil {
				return in, err
			}
			sawArgument = true
			if spec.isSwitch() {
				if hasValue {
					return in, failure(cliErrorText{
						message: fmt.Sprintf("unexpected value '%s' for '--%s' found; no more were expected", value, name),
						usage:   current.path() + " " + groupUsage(current),
					})
				}
				if in.switches[name] {
					return in, failure(cliErrorText{message: fmt.Sprintf("the argument '--%s' cannot be used multiple times", name), usage: fullUsage(current)})
				}
				in.switches[name] = true
				used = append(used, name)
				continue
			}
			if _, repeated := in.values[name]; repeated {
				return in, failure(cliErrorText{message: fmt.Sprintf("the argument '%s' cannot be used multiple times", spec.usage()), usage: fullUsage(current)})
			}
			if !hasValue {
				pending = &spec
				continue
			}
			if err := setValue(in, spec, value); err != nil {
				return in, err
			}
			used = append(used, name)
			continue
		}
		if isFlag {
			for _, short := range arg[1:] {
				switch {
				case short == 'h':
					if err := finishPending(); err != nil {
						return in, err
					}
					return in, helpOutcome(current)
				case short == 'V' && current == cli:
					return in, versionOutcome()
				}
				return in, failure(cliErrorText{
					message: fmt.Sprintf("unexpected argument '-%c' found", short),
					tip:     trailingTip(current, "-"+string(short)),
					usage:   fullUsage(current),
				})
			}
		}
		sawArgument = true
		if len(current.subcommands) > 0 && !trailing {
			if arg == "help" {
				return in, helpCommand(current, args[i+1:])
			}
			sub := current.subcommand(arg)
			if sub == nil {
				return in, unknownSubcommand(current, arg)
			}
			if err := missingRequired(in, current, used); err != nil {
				return in, err
			}
			current, used, sawArgument = sub, nil, false
			in.command = sub
			continue
		}
		spec, ok := current.positional()
		if !ok || in.values[spec.long] != "" {
			return in, failure(cliErrorText{message: fmt.Sprintf("unexpected argument '%s' found", arg), usage: fullUsage(current)})
		}
		if err := setValue(in, spec, arg); err != nil {
			return in, err
		}
		used = append(used, spec.long)
	}
	if err := finishPending(); err != nil {
		return in, err
	}
	if current != cli && len(current.subcommands) > 0 {
		if !sawArgument {
			return in, &outcome{text: helpText(current), stderr: true}
		}
		names := make([]string, 0, len(current.subcommands)+1)
		for _, sub := range current.subcommands {
			names = append(names, sub.name)
		}
		return in, failure(cliErrorText{
			message: fmt.Sprintf("'%s' requires a subcommand but one was not provided\n  [subcommands: %s]", current.path(), strings.Join(append(names, "help"), ", ")),
			usage:   fullUsage(current),
		})
	}
	if err := missingRequired(in, current, used); err != nil {
		return in, err
	}
	if current == cli {
		in.command = cli.subcommand("serve")
	}
	return in, nil
}

func versionOutcome() *outcome {
	return &outcome{text: "owlee " + version() + "\n"}
}

func setValue(in invocation, spec option, value string) *outcome {
	if value == "" && !spec.emptyOK {
		return failure(cliErrorText{message: fmt.Sprintf("a value is required for '%s' but none was supplied", spec.usage())})
	}
	if spec.long == "listen" {
		if parsed, err := netip.ParseAddrPort(value); err != nil || parsed.Addr().Zone() != "" {
			return failure(cliErrorText{message: fmt.Sprintf("invalid value '%s' for '--listen <LISTEN>': invalid socket address syntax", value)})
		}
	}
	in.values[spec.long] = value
	return nil
}

// missingRequired fills required options from their environment variables
// and reports the ones still missing.
func missingRequired(in invocation, c *command, used []string) *outcome {
	var missing []string
	for _, o := range c.options {
		if !o.required {
			continue
		}
		if _, ok := in.values[o.long]; ok {
			continue
		}
		if o.env != "" {
			if value, ok := os.LookupEnv(o.env); ok {
				in.values[o.long] = value
				continue
			}
		}
		missing = append(missing, o.usage())
	}
	if len(missing) == 0 {
		return nil
	}
	return failure(cliErrorText{
		message: "the following required arguments were not provided:\n  " + strings.Join(missing, "\n  "),
		usage:   smartUsage(c, used),
	})
}

func unknownFlag(c *command, name string, used, remaining []string) *outcome {
	e := cliErrorText{message: fmt.Sprintf("unexpected argument '--%s' found", name)}
	if candidates := similar(name, c.longs()); len(candidates) > 0 {
		suggestion := candidates[len(candidates)-1]
		e.tip = fmt.Sprintf("a similar argument exists: '--%s'", suggestion)
		used = append(slices.Clone(used), suggestion)
	} else if sub, flag := subcommandFlag(c, name, remaining); sub != "" {
		e.tip = fmt.Sprintf("'%s --%s' exists", sub, flag)
	} else {
		e.tip = trailingTip(c, "--"+name)
	}
	if len(used) == 0 {
		e.usage = fullUsage(c)
	} else {
		e.usage = smartUsage(c, used)
	}
	return failure(e)
}

// subcommandFlag finds a flag like name on a subcommand named later on the line.
func subcommandFlag(c *command, name string, remaining []string) (string, string) {
	best, bestSub, bestFlag := -1, "", ""
	for _, sub := range c.subcommands {
		candidates := similar(name, sub.longs())
		position := slices.Index(remaining, sub.name)
		if len(candidates) == 0 || position < 0 {
			continue
		}
		if best < 0 || position < best {
			best, bestSub, bestFlag = position, sub.name, candidates[len(candidates)-1]
		}
	}
	return bestSub, bestFlag
}

func trailingTip(c *command, arg string) string {
	if _, ok := c.positional(); ok {
		return fmt.Sprintf("to pass '%s' as a value, use '-- %s'", arg, arg)
	}
	return ""
}

func unknownSubcommand(c *command, name string) *outcome {
	names := make([]string, 0, len(c.subcommands)+1)
	for _, sub := range c.subcommands {
		names = append(names, sub.name)
	}
	e := cliErrorText{message: fmt.Sprintf("unrecognized subcommand '%s'", name), usage: fullUsage(c)}
	switch candidates := similar(name, append(names, "help")); len(candidates) {
	case 0:
	case 1:
		e.tip = fmt.Sprintf("a similar subcommand exists: '%s'", candidates[0])
	default:
		e.tip = "some similar subcommands exist: '" + strings.Join(candidates, "', '") + "'"
	}
	return failure(e)
}

// helpCommand is `help [COMMAND]...` under c.
func helpCommand(c *command, names []string) *outcome {
	for _, name := range names {
		if name == "help" && len(c.subcommands) > 0 {
			return &outcome{text: "Print this message or the help of the given subcommand(s)\n\nUsage: " +
				c.path() + " help [COMMAND]...\n\nArguments:\n  [COMMAND]...  Print help for the subcommand(s)\n"}
		}
		sub := c.subcommand(name)
		if sub == nil {
			return failure(cliErrorText{message: fmt.Sprintf("unrecognized subcommand '%s'", name), usage: fullUsage(c)})
		}
		c = sub
	}
	return helpOutcome(c)
}

// similar is the did-you-mean list: the candidates with a Jaro similarity above
// 0.7, least similar first.
func similar(word string, candidates []string) []string {
	type scored struct {
		score float64
		name  string
	}
	var found []scored
	for _, candidate := range candidates {
		if score := jaro(word, candidate); score > 0.7 {
			found = append(found, scored{score, candidate})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].score < found[j].score })
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = f.name
	}
	return out
}

// jaro is the Jaro similarity of a and b, from 0 to 1.
func jaro(a, b string) float64 {
	ar, br := []rune(a), []rune(b)
	if len(ar) == 0 && len(br) == 0 {
		return 1
	}
	if len(ar) == 0 || len(br) == 0 {
		return 0
	}
	if len(ar) == 1 && len(br) == 1 {
		if ar[0] == br[0] {
			return 1
		}
		return 0
	}
	searchRange := max(max(len(ar), len(br))/2-1, 0)
	aFlags, bFlags := make([]bool, len(ar)), make([]bool, len(br))
	matches := 0
	for i, ac := range ar {
		low := max(i-searchRange, 0)
		high := min(len(br), i+searchRange+1)
		for j := low; j < high; j++ {
			if ac == br[j] && !bFlags[j] {
				aFlags[i], bFlags[j] = true, true
				matches++
				break
			}
		}
	}
	if matches == 0 {
		return 0
	}
	transpositions, j := 0, 0
	for i, ac := range ar {
		if !aFlags[i] {
			continue
		}
		for !bFlags[j] {
			j++
		}
		if ac != br[j] {
			transpositions++
		}
		j++
	}
	m := float64(matches)
	return (m/float64(len(ar)) + m/float64(len(br)) + (m-float64(transpositions/2))/m) / 3
}

// fullUsage is the usage line of the help: `[OPTIONS]` for the optional flags.
func fullUsage(c *command) string {
	var b strings.Builder
	b.WriteString(c.path())
	for _, o := range c.options {
		if !o.positional && !o.required {
			b.WriteString(" [OPTIONS]")
			break
		}
	}
	return b.String() + usageTail(c, nil)
}

// smartUsage names the required options and the used ones instead of `[OPTIONS]`.
func smartUsage(c *command, used []string) string {
	return c.path() + usageTail(c, used)
}

func usageTail(c *command, used []string) string {
	var b strings.Builder
	for _, o := range c.options {
		if !o.positional && (o.required || slices.Contains(used, o.long)) {
			b.WriteString(" " + o.usage())
		}
	}
	for _, o := range c.options {
		if o.positional {
			b.WriteString(" " + o.usage())
		}
	}
	switch {
	case c == cli:
		b.WriteString(" [COMMAND]")
	case len(c.subcommands) > 0:
		b.WriteString(" <COMMAND>")
	}
	return b.String()
}

// groupUsage shows a subcommand's flags as one group, as `<--a|--b>`.
func groupUsage(c *command) string {
	parts := make([]string, 0, len(c.options))
	for _, o := range c.options {
		parts = append(parts, o.usage())
	}
	return "<" + strings.Join(parts, "|") + ">"
}

func helpText(c *command) string {
	var b strings.Builder
	b.WriteString(c.about + "\n\nUsage: " + fullUsage(c) + "\n")
	if len(c.subcommands) > 0 {
		rows := make([][2]string, 0, len(c.subcommands)+1)
		for _, sub := range c.subcommands {
			rows = append(rows, [2]string{sub.name, sub.about})
		}
		rows = append(rows, [2]string{"help", "Print this message or the help of the given subcommand(s)"})
		writeSection(&b, "Commands", rows)
	}
	var arguments, options [][2]string
	for _, o := range c.options {
		help := o.help
		if o.env != "" {
			annotation := "[env: " + o.env
			if !o.hideEnv {
				annotation += "=" + os.Getenv(o.env)
			}
			help = strings.TrimSpace(help + " " + annotation + "]")
		}
		if o.positional {
			arguments = append(arguments, [2]string{o.usage(), help})
		} else {
			options = append(options, [2]string{"    " + o.usage(), help})
		}
	}
	options = append(options, [2]string{"-h, --help", "Print help"})
	if c == cli {
		options = append(options, [2]string{"-V, --version", "Print version"})
	}
	writeSection(&b, "Arguments", arguments)
	writeSection(&b, "Options", options)
	return b.String()
}

func writeSection(b *strings.Builder, title string, rows [][2]string) {
	if len(rows) == 0 {
		return
	}
	width := 0
	for _, row := range rows {
		width = max(width, len(row[0]))
	}
	b.WriteString("\n" + title + ":\n")
	for _, row := range rows {
		fmt.Fprintf(b, "  %-*s  %s\n", width, row[0], row[1])
	}
}
