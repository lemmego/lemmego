package provider

import (
	"strconv"

	"lemmego.org/config"
	"lemmego.org/media"
)

// Config is where renditions go and the limits an upload is held to. The
// provider resolves it in the configure phase from MEDIA_* and publishes it
// as *provider.Config.
type Config struct {
	// Disk names the filesystem renditions are written to: MEDIA_DISK.
	// Empty, the default, takes the application's default disk.
	Disk string

	// MaxPixels refuses a source declaring more pixels than this:
	// MEDIA_MAX_PIXELS, default media.DefaultMaxPixels. Negative means no
	// limit, which is a choice to make knowingly.
	MaxPixels int
	// MaxBytes refuses a source longer than this: MEDIA_MAX_BYTES, default
	// media.DefaultMaxBytes. Negative means no limit.
	MaxBytes int64
	// Quality is the JPEG quality for conversions that do not set their own:
	// MEDIA_QUALITY, 1 to 100, default media.DefaultQuality.
	Quality int
}

// DefaultConfig is the application's default disk and the media package's
// limits.
func DefaultConfig() Config {
	return Config{
		MaxPixels: media.DefaultMaxPixels,
		MaxBytes:  media.DefaultMaxBytes,
		Quality:   media.DefaultQuality,
	}
}

// ConfigFromEnv reads MEDIA_DISK, MEDIA_MAX_PIXELS, MEDIA_MAX_BYTES and
// MEDIA_QUALITY, starting from DefaultConfig.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Disk = env.String("MEDIA_DISK", cfg.Disk)
	cfg.MaxPixels = env.Int("MEDIA_MAX_PIXELS", cfg.MaxPixels)
	cfg.MaxBytes = env.Int64("MEDIA_MAX_BYTES", cfg.MaxBytes)
	cfg.Quality = env.Int("MEDIA_QUALITY", cfg.Quality)
	return cfg
}

// Validate reports a quality the encoder would refuse.
func (c *Config) Validate() error {
	if c.Quality < 1 || c.Quality > 100 {
		return config.Problem{Key: "MEDIA_QUALITY", Value: strconv.Itoa(c.Quality), Reason: "not a JPEG quality; use 1 to 100"}
	}
	return nil
}
