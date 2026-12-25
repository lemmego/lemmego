package gcs

import (
	"testing"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

func TestDiskFromEnvReadsItsPrefix(t *testing.T) {
	disk := DiskFromEnv(config.MapEnv(map[string]string{
		"GCS_PROJECT_ID": "acme", "GCS_BUCKET": "uploads", "GCS_KEY_FILE": "/secrets/key.json", "GCS_URL": "https://cdn.example.com",
	}), "GCS")
	if disk.Driver != fsys.DRIVER_GCS || disk.Settings["project_id"] != "acme" ||
		disk.Settings["bucket"] != "uploads" || disk.Settings["service_account_key"] != "/secrets/key.json" || disk.Settings["url"] != "https://cdn.example.com" {
		t.Errorf("disk = %+v", disk)
	}
}
