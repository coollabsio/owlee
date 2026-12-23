// Command samples adds recent activity to the local Owlee demo.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/coollabsio/owlee/internal/ops"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/server"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	config, err := platform.ConfigFromEnv()
	if err != nil {
		return err
	}
	if config.Environment != platform.Development {
		return fmt.Errorf("samples requires OWLEE_ENV=development")
	}
	a, err := server.Boot(ctx, config)
	if err != nil {
		return err
	}
	defer a.DB.Close()
	if err := ops.SampleActivity(ctx, a); err != nil {
		return err
	}
	fmt.Println("Demo activity is ready in coolLabs. Select All projects.")
	return nil
}
