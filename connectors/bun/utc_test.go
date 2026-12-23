package bunconnector

import (
	"testing"
	"time"

	"lemmego.org/gpa"
)

// Bun's MySQL dialect writes a time.Time into its SQL as the wall clock the
// value carries, and the driver reads a DATETIME back as being in the DSN's
// loc — UTC unless the URL says otherwise. A local time was stored as the
// local wall clock and read back as UTC, off by the machine's zone offset.
// The dialect now writes in the zone the driver reads in.
func TestBunWritesMySQLTimesInTheZoneTheDriverReads(t *testing.T) {
	at := time.Date(2026, 12, 23, 19, 54, 17, 500_000_000, time.FixedZone("UTC+6", 6*60*60))
	for _, tc := range []struct {
		name string
		cfg  gpa.Config
		want string
	}{
		{"from the configuration's fields", gpa.Config{Driver: "mysql", Host: "127.0.0.1", Port: 1, Username: "app", Database: "app"}, "'2026-12-23 13:54:17.5'"},
		{"from a URL without loc", gpa.Config{Driver: "mysql", ConnectionURL: "app@tcp(127.0.0.1:1)/app?parseTime=true"}, "'2026-12-23 13:54:17.5'"},
		{"from a URL with loc", gpa.Config{Driver: "mysql", ConnectionURL: "app@tcp(127.0.0.1:1)/app?loc=Asia%2FDhaka"}, "'2026-12-23 19:54:17.5'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection, err := NewBunConnection(tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.DB.Close()
			if got := string(connection.Dialect().AppendTime(nil, at)); got != tc.want {
				t.Fatalf("Bun writes %s as %s, want %s", at, got, tc.want)
			}
		})
	}
}
