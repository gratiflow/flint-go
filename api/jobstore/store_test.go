package jobstore_test

import (
	"strings"
	"testing"

	"github.com/gratiflow/flint-go/api/jobstore"
)

func TestTableName(t *testing.T) {
	for _, name := range []string{"", "Jobs", "my.jobs", "1jobs", "jobs where true", strings.Repeat("a", 52)} {
		if _, err := jobstore.New(name); err == nil {
			t.Errorf("accepted table name %q", name)
		}
	}
	for _, name := range []string{"flint_jobs2", strings.Repeat("a", 51)} {
		if _, err := jobstore.New(name); err != nil {
			t.Errorf("rejected table name %q: %v", name, err)
		}
	}
}
