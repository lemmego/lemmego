package utils

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"math/big"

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

// Bcrypt hashes a string
func Bcrypt(password string, rounds ...int) (string, error) {
	bcryptRounds := 10
	if len(rounds) > 0 {
		bcryptRounds = rounds[0]
	}
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), bcryptRounds)
	return string(bytes), err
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
