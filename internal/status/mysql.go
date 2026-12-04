package status

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"

	"github.com/go-sql-driver/mysql"
)

// mysqlPing logs in and runs `SELECT 1`, as the Rust agent's sqlx connection
// with its defaults: user root, TLS when the server offers it without checking
// the certificate (`PREFERRED`), and the server's RSA key for
// caching_sha2_password without TLS.
func mysqlPing(ctx context.Context, host string, port uint16, credentials *login) error {
	config := mysql.NewConfig()
	config.Net = "tcp"
	config.Addr = net.JoinHostPort(host, strconv.Itoa(int(port)))
	config.User = "root"
	if credentials.User != nil {
		config.User = *credentials.User
	}
	if credentials.Password != nil {
		config.Passwd = *credentials.Password
	}
	if credentials.Database != nil {
		config.DBName = *credentials.Database
	}
	config.TLSConfig = "preferred"
	config.Logger = log.New(io.Discard, "", 0)
	connector, err := mysql.NewConnector(config)
	if err != nil {
		return err
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	var one int64
	return mysqlError(db.QueryRowContext(ctx, "SELECT 1").Scan(&one))
}

// mysqlError prints a server error as sqlx does: `error returned from
// database: 1045 (28000): Access denied …`.
func mysqlError(err error) error {
	var server *mysql.MySQLError
	if !errors.As(err, &server) {
		return err
	}
	if server.SQLState != [5]byte{} {
		return fmt.Errorf("error returned from database: %d (%s): %s", server.Number, server.SQLState, server.Message)
	}
	return fmt.Errorf("error returned from database: %d: %s", server.Number, server.Message)
}
