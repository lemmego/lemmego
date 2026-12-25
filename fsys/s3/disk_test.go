package s3

import (
	"testing"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// The prefix names the bucket's variables, so a second bucket — or a second
// provider such as R2 — is a second prefix rather than a second reader.
func TestDiskFromEnvReadsItsPrefix(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"AWS_ACCESS_KEY_ID": "aws-key", "AWS_BUCKET": "aws-bucket",
		"R2_ACCESS_KEY_ID":     "r2-key",
		"R2_SECRET_ACCESS_KEY": "r2-secret",
		"R2_REGION":            "auto",
		"R2_BUCKET":            "uploads",
		"R2_ENDPOINT":          "https://acct.r2.cloudflarestorage.com",
		"R2_URL":               "https://media.example.com",
	})
	disk := DiskFromEnv(env, "R2")
	want := fsys.Settings{
		"key": "r2-key", "secret": "r2-secret", "region": "auto", "bucket": "uploads",
		"endpoint": "https://acct.r2.cloudflarestorage.com", "url": "https://media.example.com",
	}
	if disk.Driver != fsys.DRIVER_S3 || len(disk.Settings) != len(want) {
		t.Fatalf("disk = %+v", disk)
	}
	for key, value := range want {
		if disk.Settings[key] != value {
			t.Errorf("%s = %q, want %q", key, disk.Settings[key], value)
		}
	}

	aws := DiskFromEnv(env, "AWS")
	if aws.Settings["bucket"] != "aws-bucket" || aws.Settings["region"] != "us-east-1" || aws.Settings["key"] != "aws-key" {
		t.Errorf("AWS disk = %+v, want its own bucket and the default region", aws.Settings)
	}
	// And the disk opens with the registered driver.
	if _, err := disk.Open(); err != nil {
		t.Errorf("Open() = %v", err)
	}
}
