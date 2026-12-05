package db

import (
	"cmp"
	"errors"
	"log/slog"
	"net"
	"os"
	"time"

	"cv-evaluator/internal/config"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// connectRetryDelays are the waits between connection attempts in Open, about
// 16s in all. A pod that starts next to a database that is not reachable yet
// (k3s applies NetworkPolicies to a new pod's IP a moment after it starts, a
// database that is still starting or failing over) then waits instead of
// exiting and being restarted.
var connectRetryDelays = []time.Duration{
	250 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
}

// Open connects to Postgres with the given settings. Errors that can clear up
// on their own (network errors, a server that is still starting) are retried
// for a few seconds; anything else, such as a wrong password, fails at once.
func Open(cfg config.Database) (*gorm.DB, error) {
	return openWithRetry(func() (*gorm.DB, error) {
		return gorm.Open(postgres.Open(cfg.DSN()), &gorm.Config{})
	}, connectRetryDelays, time.Sleep)
}

func openWithRetry(open func() (*gorm.DB, error), delays []time.Duration, sleep func(time.Duration)) (*gorm.DB, error) {
	db, err := open()
	for attempt, delay := range delays {
		if err == nil || !retryable(err) {
			break
		}
		slog.Warn("database not reachable yet, retrying",
			"attempt", attempt+1, "of", len(delays), "in", delay, "error", err)
		sleep(delay)
		db, err = open()
	}
	return db, err
}

// retryable reports whether a connection error may go away by itself.
func retryable(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// The server answered: only "the database system is starting up" is worth waiting for.
		return pgErr.Code == "57P03"
	}
	var netErr net.Error
	return errors.As(err, &netErr) // refused, timeout, DNS
}

// SetupDatabase connects to Postgres using the DB_* environment variables.
func SetupDatabase() (*gorm.DB, error) {
	return Open(config.Database{
		Host:     os.Getenv("DB_HOST"),
		Port:     os.Getenv("DB_PORT"),
		Name:     os.Getenv("DB_NAME"),
		User:     os.Getenv("DB_USER"),
		Password: os.Getenv("DB_PASSWORD"),
		SSLMode:  cmp.Or(os.Getenv("DB_SSLMODE"), config.DefaultSSLMode(os.Getenv("ENVIRONMENT"))),
	})
}
