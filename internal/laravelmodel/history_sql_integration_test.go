package laravelmodel_test

import (
	"testing"
)

func TestHistoryCreateTrashRestoreAndScopeMove(t *testing.T) {
	resourceDatabases(t, checkHistoryTransitions)
}
