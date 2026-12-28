package laravelmodel_test

import (
	"testing"
)

func TestFieldMapWriters(t *testing.T) {
	resourceDatabases(t, checkFieldWriters)
}
