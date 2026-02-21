package database

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type txKey struct{}

// DBTX is an interface that matches both *pgxpool.Pool and pgx.Tx
type DBTX interface {
	Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error)
	Query(context.Context, string, ...interface{}) (pgx.Rows, error)
	QueryRow(context.Context, string, ...interface{}) pgx.Row
}

// TxManager handles database transactions
type TxManager interface {
	// Run executes the given function within a transaction.
	// If the function returns an error, the transaction is rolled back.
	// If the function returns nil, the transaction is committed.
	Run(ctx context.Context, fn func(ctx context.Context) error) error
}

type txManager struct {
	pool *pgxpool.Pool
}

func NewTxManager(pool *pgxpool.Pool) TxManager {
	return &txManager{pool: pool}
}

// Run executes the function in a transaction
func (tm *txManager) Run(ctx context.Context, fn func(ctx context.Context) error) error {
	// If a transaction is already in progress, just run the function with the existing context
	if _, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return fn(ctx)
	}

	// Start a new transaction with default isolation level (Read Committed usually)
	// But requirements say: SERIALIZABLE or REPEATABLE READ for critical transactions.
	// We can set this in the options.
	txOptions := pgx.TxOptions{
		IsoLevel: pgx.RepeatableRead, // Defaulting to RepeatableRead for safety
	}

	tx, err := tm.pool.BeginTx(ctx, txOptions)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	// Inject the transaction into the context
	ctxWithTx := context.WithValue(ctx, txKey{}, tx)

	// Execute the function
	if err := fn(ctxWithTx); err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return fmt.Errorf("tx err: %v, rb err: %v", err, rbErr)
		}
		return err
	}

	// Commit the transaction
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// GetDB returns the transaction from the context if it exists, otherwise returns the pool.
// This function should be used by repositories to get the correct DB connection.
func GetDB(ctx context.Context, pool *pgxpool.Pool) DBTX {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return pool
}
