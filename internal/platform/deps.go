//go:build owlee_deps

package platform

// Never compiled. `go mod tidy` reads every build tag, so these imports keep
// the modules the domain packages need in go.mod and go.sum. Domain workers do
// not edit either file. Delete a line once real code imports the module.
import (
	_ "github.com/BurntSushi/toml"
	_ "github.com/oschwald/maxminddb-golang/v2"
	_ "github.com/wneessen/go-mail"
	_ "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	_ "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	_ "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	_ "golang.org/x/net/dns/dnsmessage"
	_ "golang.org/x/net/publicsuffix"
	_ "golang.org/x/sync/errgroup"
	_ "golang.org/x/sync/semaphore"
	_ "golang.org/x/text/unicode/norm"
	_ "google.golang.org/protobuf/encoding/protojson"
	_ "google.golang.org/protobuf/proto"
)
