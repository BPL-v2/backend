// Package testdb starts a throwaway Postgres in Docker for tests that need a
// real database. Only test code imports it.
package testdb

import (
	"context"
	"fmt"
	"log"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// Start runs a Postgres container and returns a connection to it with the
// bpl2 schema created and the naming the app uses. Call stop when done; the
// container is also removed if the test process dies.
func Start(ctx context.Context) (db *gorm.DB, stop func(), err error) {
	container, err := tcpostgres.Run(ctx, "postgres:17.2-alpine",
		tcpostgres.WithDatabase("postgres"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	stop = func() {
		if err := testcontainers.TerminateContainer(container); err != nil {
			log.Printf("could not remove the test database container: %v", err)
		}
	}
	if err != nil {
		stop()
		return nil, nil, fmt.Errorf("could not start the test database: %w", err)
	}
	dsn, err := container.ConnectionString(ctx, "sslmode=disable", "search_path=bpl2")
	if err != nil {
		stop()
		return nil, nil, err
	}
	db, err = gorm.Open(postgres.Open(dsn), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{
			TablePrefix:   "bpl2.",
			SingularTable: false,
		},
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		stop()
		return nil, nil, fmt.Errorf("could not connect to the test database: %w", err)
	}
	if err := db.Exec(`CREATE SCHEMA IF NOT EXISTS bpl2`).Error; err != nil {
		stop()
		return nil, nil, err
	}
	return db, stop, nil
}
