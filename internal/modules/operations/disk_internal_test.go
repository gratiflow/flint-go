package operations

import (
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestOperationDiskRejectsPublicStorage(t *testing.T) {
	const publicURL = "https://public.example.test"
	var cfg config.Config
	cfg.Filesystems.Disks = map[string]config.Disk{
		"local": config.LocalDisk{Public: true},
		"cloud": config.CloudDisk{URL: publicURL, Bucket: "files", Endpoint: "https://example.test"},
		"s3":    config.S3Disk{URL: publicURL, Bucket: "files", Region: "us-west-2"},
	}
	for name := range cfg.Filesystems.Disks {
		t.Run(name, func(t *testing.T) {
			if err := validateOperationDisk(&cfg, name); err == nil || !strings.Contains(err.Error(), "require private storage") {
				t.Fatalf("public disk should fail validation: %v", err)
			}
		})
	}
}
