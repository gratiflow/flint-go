package laravelmodel_test

import (
	"testing"
)

func TestBackgroundImportCompletionAndReadOnlyReport(t *testing.T) {
	resourceDatabases(t, checkBackgroundImport)
}
