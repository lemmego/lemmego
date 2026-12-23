// Package gparedis provides a Redis adapter for the Go Persistence API (GPA)
//
// Import it by name, gparedis "lemmego.org/gpa/adapters/redis", since its name is not
// its path's last element: goimports leaves a named import alone, and
// beside an unnamed one it adds a second.
package gparedis

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
	"lemmego.org/gpa"
)

// =====================================
// Provider Implementation
// =====================================

// Provider implements gpa.Provider and gpa.KeyValueProvider using Redis
type Provider struct {
	client              *redis.Client
	config              gpa.Config
	repositoryKeyPrefix string
}

// DefaultRepositoryKeyPrefix is used by repositories created through a
// Provider when no prefix is configured.
const DefaultRepositoryKeyPrefix = "gparedis:"

// Repository creates a type-safe repository from this provider instance.
func (p *Provider) Repository[T any]() gpa.BasicKeyValueRepository[T] {
	return NewRepository[T](p, p.client, p.repositoryKeyPrefix)
}

// NewProvider creates a new Redis provider instance
func NewProvider(config gpa.Config) (*Provider, error) {
	keyPrefix, err := repositoryKeyPrefix(config)
	if err != nil {
		return nil, err
	}
	provider := &Provider{config: config, repositoryKeyPrefix: keyPrefix}

	// Build Redis connection options
	opts, err := buildRedisOptions(config)
	if err != nil {
		return nil, err
	}

	// Apply Redis-specific options
	if options, ok := config.Options["redis"]; ok {
		if redisOptions, ok := options.(map[string]interface{}); ok {
			applyRedisOptions(opts, redisOptions)
		}
	}

	// Create Redis client
	client := redis.NewClient(opts)

	// Test the connection
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("failed to connect to Redis: %w", err)
	}

	provider.client = client
	return provider, nil
}

// Configure applies configuration to the provider
func (p *Provider) Configure(config gpa.Config) error {
	keyPrefix, err := repositoryKeyPrefix(config)
	if err != nil {
		return err
	}
	p.config = config
	p.repositoryKeyPrefix = keyPrefix
	return nil
}

// Health checks if the Redis connection is healthy
func (p *Provider) Health() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return p.client.Ping(ctx).Err()
}

// Close closes the Redis connection
func (p *Provider) Close() error {
	return p.client.Close()
}

// SupportedFeatures returns the features supported by Redis
func (p *Provider) SupportedFeatures() []gpa.Feature {
	return []gpa.Feature{
		gpa.FeatureTTL,
		gpa.FeatureAtomicOps,
		gpa.FeaturePubSub,
		gpa.FeatureStreaming,
		gpa.FeatureTransactions,
	}
}

// ProviderInfo returns information about the Redis provider
func (p *Provider) ProviderInfo() gpa.ProviderInfo {
	return gpa.ProviderInfo{
		Name:         "Redis",
		Version:      "1.0.0",
		DatabaseType: gpa.DatabaseTypeKV,
		Features:     p.SupportedFeatures(),
	}
}

// GetRepository returns a type-safe repository for any entity type T
// This enables the unified provider API: userRepo := gparedis.GetRepository[User](provider)
func GetRepository[T any](p *Provider) gpa.AdvancedKeyValueRepository[T] {
	return NewRepository[T](p, p.client, p.repositoryKeyPrefix)
}

func repositoryKeyPrefix(config gpa.Config) (string, error) {
	prefix := DefaultRepositoryKeyPrefix
	if options, ok := config.Options["redis"].(map[string]interface{}); ok {
		if configured, exists := options["key_prefix"]; exists {
			value, ok := configured.(string)
			if !ok {
				return "", fmt.Errorf("redis key_prefix must be a string")
			}
			if strings.TrimSpace(value) == "" {
				return "", fmt.Errorf("redis key_prefix must not be empty or whitespace")
			}
			prefix = value
		}
	}
	return prefix, nil
}

// =====================================
// KeyValueProvider Implementation
// =====================================

// Client returns the underlying Redis client instance
func (p *Provider) Client() interface{} {
	return p.client
}

// Set stores a key-value pair with optional TTL
func (p *Provider) Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	if ttl > 0 {
		return p.client.Set(ctx, key, value, ttl).Err()
	}
	return p.client.Set(ctx, key, value, 0).Err()
}

// Get retrieves a value by key
func (p *Provider) Get(ctx context.Context, key string) (interface{}, error) {
	return p.client.Get(ctx, key).Result()
}

// Delete removes a key
func (p *Provider) Delete(ctx context.Context, key string) error {
	return p.client.Del(ctx, key).Err()
}

// Exists checks if a key exists
func (p *Provider) Exists(ctx context.Context, key string) (bool, error) {
	count, err := p.client.Exists(ctx, key).Result()
	return count > 0, err
}

// Keys returns all keys matching a pattern
func (p *Provider) Keys(ctx context.Context, pattern string) ([]string, error) {
	return p.client.Keys(ctx, pattern).Result()
}

// Expire sets TTL for a key
func (p *Provider) Expire(ctx context.Context, key string, ttl time.Duration) error {
	return p.client.Expire(ctx, key, ttl).Err()
}

// TTL returns the remaining TTL for a key
func (p *Provider) TTL(ctx context.Context, key string) (time.Duration, error) {
	return p.client.TTL(ctx, key).Result()
}

// =====================================
// Helper Functions for Tests
// =====================================

// buildRedisOptions creates Redis connection options from GPA config
func buildRedisOptions(config gpa.Config) (*redis.Options, error) {
	opts := &redis.Options{
		Addr: "localhost:6379", // Default
		DB:   0,                // Default
	}

	// Parse connection URL if provided
	if config.ConnectionURL != "" {
		// Use net/url for proper URL parsing
		u, err := url.Parse(config.ConnectionURL)
		if err != nil {
			return nil, fmt.Errorf("invalid Redis URL: %w", err)
		}

		// Validate that the URL has a host or scheme
		// A valid Redis URL should have either:
		// 1. A scheme (redis://) and a host, or
		// 2. At least a host (for host:port format)
		if u.Scheme == "" && u.Host == "" && u.Path == config.ConnectionURL {
			// This looks like it was parsed as a path, not a proper URL
			return nil, fmt.Errorf("invalid Redis URL format: %s", config.ConnectionURL)
		}

		// Set host and port from URL
		if u.Host != "" {
			opts.Addr = u.Host
		}

		// Parse username and password from URL
		if u.User != nil {
			opts.Username = u.User.Username()
			if password, ok := u.User.Password(); ok {
				opts.Password = password
			}
		}

		// Parse database number from URL path
		// Path format: /db_number
		if u.Path != "" && u.Path != "/" {
			dbStr := strings.TrimPrefix(u.Path, "/")
			if db, err := strconv.Atoi(dbStr); err == nil {
				opts.DB = db
			}
			// If parsing fails, just use default (0) and ignore the error
			// The redis client will validate the connection anyway
		}
	} else {
		// Use individual parameters
		host := config.Host
		port := config.Port
		if host == "" {
			host = "localhost"
		}
		if port == 0 {
			port = 6379
		}
		opts.Addr = fmt.Sprintf("%s:%d", host, port)
		opts.Username = config.Username
		opts.Password = config.Password

		// Parse database number
		if config.Database != "" {
			if db, err := strconv.Atoi(config.Database); err == nil {
				opts.DB = db
			} else {
				return nil, fmt.Errorf("invalid database number: %s", config.Database)
			}
		}
	}

	// Apply connection pool settings
	if config.MaxOpenConns > 0 {
		opts.PoolSize = config.MaxOpenConns
	}
	if config.MaxIdleConns > 0 {
		opts.MinIdleConns = config.MaxIdleConns
	}

	return opts, nil
}

// applyRedisOptions applies Redis-specific options to the connection options
func applyRedisOptions(opts *redis.Options, redisOptions map[string]interface{}) {
	if maxRetries, ok := redisOptions["max_retries"]; ok {
		if retries, ok := maxRetries.(int); ok {
			opts.MaxRetries = retries
		}
	}

	if poolSize, ok := redisOptions["pool_size"]; ok {
		if size, ok := poolSize.(int); ok && size > 0 {
			opts.PoolSize = size
		}
	}

	if minIdleConns, ok := redisOptions["min_idle_conns"]; ok {
		if conns, ok := minIdleConns.(int); ok && conns >= 0 {
			opts.MinIdleConns = conns
		}
	}

	if dialTimeout, ok := redisOptions["dial_timeout"]; ok {
		if timeout, ok := dialTimeout.(time.Duration); ok {
			opts.DialTimeout = timeout
		} else if timeoutStr, ok := dialTimeout.(string); ok {
			if timeout, err := time.ParseDuration(timeoutStr); err == nil {
				opts.DialTimeout = timeout
			}
		}
	}

	if readTimeout, ok := redisOptions["read_timeout"]; ok {
		if timeout, ok := readTimeout.(time.Duration); ok {
			opts.ReadTimeout = timeout
		} else if timeoutStr, ok := readTimeout.(string); ok {
			if timeout, err := time.ParseDuration(timeoutStr); err == nil {
				opts.ReadTimeout = timeout
			}
		}
	}

	if writeTimeout, ok := redisOptions["write_timeout"]; ok {
		if timeout, ok := writeTimeout.(time.Duration); ok {
			opts.WriteTimeout = timeout
		} else if timeoutStr, ok := writeTimeout.(string); ok {
			if timeout, err := time.ParseDuration(timeoutStr); err == nil {
				opts.WriteTimeout = timeout
			}
		}
	}

	if poolTimeout, ok := redisOptions["pool_timeout"]; ok {
		if timeout, ok := poolTimeout.(time.Duration); ok {
			opts.PoolTimeout = timeout
		} else if timeoutStr, ok := poolTimeout.(string); ok {
			if timeout, err := time.ParseDuration(timeoutStr); err == nil {
				opts.PoolTimeout = timeout
			}
		}
	}
}
