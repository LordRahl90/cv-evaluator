package db

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var refused = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}

// opener returns the given errors in turn, then succeeds.
func opener(errs ...error) (func() (*gorm.DB, error), *int) {
	calls := 0
	return func() (*gorm.DB, error) {
		calls++
		if calls <= len(errs) {
			return nil, errs[calls-1]
		}
		return &gorm.DB{}, nil
	}, &calls
}

func TestOpenWithRetry(t *testing.T) {
	delays := []time.Duration{time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond}
	wrongPassword := &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}

	tests := []struct {
		name      string
		errs      []error
		wantErr   error
		wantCalls int
		wantSlept []time.Duration
	}{
		{name: "first try", wantCalls: 1},
		{name: "network error then up", errs: []error{refused, refused}, wantCalls: 3, wantSlept: delays[:2]},
		{name: "starting up then up", errs: []error{&pgconn.PgError{Code: "57P03"}}, wantCalls: 2, wantSlept: delays[:1]},
		{name: "wrong password fails at once", errs: []error{wrongPassword}, wantErr: wrongPassword, wantCalls: 1},
		{name: "gives up after the last delay", errs: []error{refused, refused, refused, refused, refused}, wantErr: refused, wantCalls: 4, wantSlept: delays},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			open, calls := opener(tt.errs...)
			var slept []time.Duration
			db, err := openWithRetry(open, delays, func(d time.Duration) { slept = append(slept, d) })

			assert.Equal(t, tt.wantCalls, *calls)
			assert.Equal(t, tt.wantSlept, slept)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.NotNil(t, db)
		})
	}
}

func TestRetryable(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "dial error", err: refused, want: true},
		{name: "wrapped dial error", err: fmt.Errorf("failed to connect: %w", refused), want: true},
		{name: "dns error", err: &net.DNSError{Err: "no such host", Name: "db", IsNotFound: true}, want: true},
		{name: "starting up", err: &pgconn.PgError{Code: "57P03"}, want: true},
		{name: "wrong password", err: &pgconn.PgError{Code: "28P01"}, want: false},
		{name: "unknown database", err: &pgconn.PgError{Code: "3D000"}, want: false},
		{name: "other error", err: errors.New("cannot parse DSN"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, retryable(tt.err))
		})
	}
}

// The error the pods actually saw: pgx dialing a port nobody listens on.
func TestRetryableRealRefusedConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().(*net.TCPAddr)
	require.NoError(t, l.Close())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = pgconn.Connect(ctx, fmt.Sprintf("postgres://u:p@127.0.0.1:%d/db?sslmode=disable", addr.Port))
	require.Error(t, err)
	assert.True(t, retryable(err), "pgx refused-connection error should be retryable: %v", err)
}
