//go:build integration

package outbox_test

import (
	"os"
	"testing"

	// The throughput test boots Postgres through internal/testing/pgtest and
	// Kafka through internal/testing/kafkatest; these imports are the anchors
	// for the testcontainers architecture sensors.
	_ "github.com/testcontainers/testcontainers-go/modules/kafka"
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/claudioed/last-mile-delivery/internal/testing/kafkatest"
	"github.com/claudioed/last-mile-delivery/internal/testing/pgtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	kafkatest.Shutdown()
	pgtest.Shutdown()
	os.Exit(code)
}
