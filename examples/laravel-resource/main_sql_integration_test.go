package main

import (
	"os"
	"testing"

	"github.com/gratiflow/flint-go"
)

func TestResourceNameSearchDatabases(t *testing.T) {
	for _, engine := range []string{"POSTGRES", "MYSQL"} {
		t.Run(engine, func(t *testing.T) {
			dsn := os.Getenv("FLINT_TEST_RESOURCE_EXAMPLE_" + engine + "_URL")
			if dsn == "" {
				t.Skip("requires a disposable database")
			}
			checkResourceExample(t, flint.React, dsn)
		})
	}
}
