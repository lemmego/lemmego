package utils

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"strings"

	_ "github.com/joho/godotenv/autoload"
	"golang.org/x/crypto/bcrypt"
	"lemmego.org/config"
)

// GenerateRandomString generates a random string of a given length using the characters provided.
func GenerateRandomString(length int) string {
	characters := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	if length <= 0 {
		return ""
	}
	max := big.NewInt(int64(len(characters)))

	result := make([]byte, length)
	for i := 0; i < length; i++ {
		index, err := rand.Int(rand.Reader, max)
		if err != nil {
			return ""
		}
		result[i] = characters[index.Int64()]
	}

	return string(result)
}

// PrettyPrint converts a map to a pretty-printed JSON string
func PrettyPrint(data map[string]interface{}) (string, error) {
	// Marshal the map to JSON
	jsonData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return "", err
	}

	// Convert the JSON byte slice to a string
	return string(jsonData), nil
}

// BcryptRoundsEnv names the environment variable that sets the bcrypt cost
// Bcrypt uses when it is not given one, as Laravel's BCRYPT_ROUNDS does.
const BcryptRoundsEnv = "BCRYPT_ROUNDS"

// DefaultBcryptRounds is the cost used when BCRYPT_ROUNDS is not set.
const DefaultBcryptRounds = 10

// Bcrypt hashes a password.
//
// The cost is rounds when given. Otherwise it is BCRYPT_ROUNDS, read from the
// environment on every call, or 10 when that is absent. A test environment
// sets it to 4 — apptest does when nothing else has — because a hash at cost
// 10 takes tens of milliseconds and a suite that signs a user up in every test
// spends most of its time here. A value outside bcrypt's 4 to 31 is clamped
// into it; one that is not a whole number is an error rather than a silent
// fallback, the same as config.MustEnv would refuse it.
//
// Verifying is unaffected: a hash records its own cost, so hashes made at any
// cost keep matching in BcryptMatches whatever BCRYPT_ROUNDS says now.
func Bcrypt(password string, rounds ...int) (string, error) {
	var cost int
	if len(rounds) > 0 {
		cost = rounds[0]
	} else {
		var err error
		if cost, err = BcryptRounds(); err != nil {
			return "", err
		}
	}
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	return string(bytes), err
}

// BcryptRounds returns the cost Bcrypt uses when it is not given one:
// BCRYPT_ROUNDS clamped to bcrypt.MinCost..bcrypt.MaxCost, or
// DefaultBcryptRounds when the variable is absent.
func BcryptRounds() (int, error) {
	value, ok := os.LookupEnv(BcryptRoundsEnv)
	if !ok {
		return DefaultBcryptRounds, nil
	}
	rounds, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("utils: %s is set to %q, which is not a whole number; use a cost from %d to %d, or remove the line for %d",
			BcryptRoundsEnv, value, bcrypt.MinCost, bcrypt.MaxCost, DefaultBcryptRounds)
	}
	return min(max(rounds, bcrypt.MinCost), bcrypt.MaxCost), nil
}

// BcryptMatches reports whether password is the one hash was made from. It
// accepts the $2y$ hashes PHP writes as well as Go's own, so passwords set
// by a Laravel application keep working.
func BcryptMatches(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// StructToMap converts any struct to map[string]interface{}
func StructToMap(obj interface{}) (map[string]interface{}, error) {
	data, err := json.Marshal(obj) // Convert to JSON
	if err != nil {
		return nil, err
	}
	var ret map[string]interface{}
	err = json.Unmarshal(data, &ret) // Convert back to map
	if err != nil {
		return nil, err
	}
	return ret, nil
}

// The paths below say where generated code goes. They are read from an
// application's config, which may be nil or lack the keys — the generators
// run outside a project too — so each falls back to the conventional location
// rather than asserting, so a missing app section or key yields the
// convention instead of a panic.
func projectPath(cfg config.Configuration, key, fallback string) string {
	if cfg == nil {
		return fallback
	}
	if value := cfg.String("app." + key); value != "" {
		return value
	}
	return fallback
}

func ConfigPath(cfg config.Configuration) string {
	return projectPath(cfg, "config_path", "./internal/configs")
}
func CommandPath(cfg config.Configuration) string {
	return projectPath(cfg, "command_path", "./internal/commands")
}
func HandlerPath(cfg config.Configuration) string {
	return projectPath(cfg, "handler_path", "./internal/handlers")
}
func InputPath(cfg config.Configuration) string {
	return projectPath(cfg, "input_path", "./internal/inputs")
}
func ServicePath(cfg config.Configuration) string {
	return projectPath(cfg, "service_path", "./internal/services")
}
func MiddlewarePath(cfg config.Configuration) string {
	return projectPath(cfg, "middleware_path", "./internal/middleware")
}
func MigrationPath(cfg config.Configuration) string {
	return projectPath(cfg, "migration_path", "./internal/migrations")
}
func ModelPath(cfg config.Configuration) string {
	return projectPath(cfg, "model_path", "./internal/models")
}
func RoutePath(cfg config.Configuration) string {
	return projectPath(cfg, "route_path", "./internal/routes")
}
func AIAgentPath(cfg config.Configuration) string {
	return projectPath(cfg, "ai_agent_path", "./internal/ai/agents")
}

func GenerateKey() ([]byte, error) {
	key := make([]byte, 32)
	_, err := rand.Read(key)
	return key, err
}

func EncodeToBase64(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}
