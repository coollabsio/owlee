package main

import (
	"reflect"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
)

func TestDatabaseShellKeepsThePostgresPasswordOutOfTheArguments(t *testing.T) {
	config := platform.DevelopmentConfig()
	config.DatabaseURL = "postgres://owlee:p%40ss@db:5432/owlee?sslmode=require"
	program, args, env, err := databaseShellCommand(&config)
	if err != nil {
		t.Fatal(err)
	}
	if program != "psql" || !reflect.DeepEqual(args, []string{"postgres://owlee@db:5432/owlee?sslmode=require"}) || !reflect.DeepEqual(env, []string{"PGPASSWORD=p@ss"}) {
		t.Fatalf("got %s %q %q", program, args, env)
	}
	config = platform.DevelopmentConfig()
	program, args, env, _ = databaseShellCommand(&config)
	if program != "sqlite3" || !reflect.DeepEqual(args, []string{"data/owlee.sqlite"}) || env != nil {
		t.Fatalf("got %s %q %q", program, args, env)
	}
}

func TestParsesNestedSubcommandFlags(t *testing.T) {
	in, done := parseCLI([]string{"user", "--database", "x.sqlite", "set-password", "--email=a@example.com", "--password-stdin"})
	if done != nil {
		t.Fatal(done.text)
	}
	if in.command.path() != "owlee user set-password" || in.values["database"] != "x.sqlite" ||
		in.values["email"] != "a@example.com" || !in.switches["password-stdin"] {
		t.Fatalf("got %+v", in)
	}
	if _, done := parseCLI([]string{"user", "create", "--email", "a", "--name", "--password-stdin"}); done == nil ||
		done.text != "error: a value is required for '--name <NAME>' but none was supplied\n\nFor more information, try '--help'.\n" {
		t.Fatalf("got %+v", done)
	}
}
