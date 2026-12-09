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

// The paths below say where generated code goes. They are read from the
// application's config, which a project may not have loaded — the generators
// run outside a project too — so each falls back to the conventional location
// rather than asserting, so a missing app section or key yields the
// convention instead of a panic.
func projectPath(key, fallback string) string {
	if value, ok := config.Get("app." + key).(string); ok && value != "" {
		return value
	}
	return fallback
}

func ConfigPath() string     { return projectPath("config_path", "./internal/configs") }
func CommandPath() string    { return projectPath("command_path", "./internal/commands") }
func HandlerPath() string    { return projectPath("handler_path", "./internal/handlers") }
func InputPath() string      { return projectPath("input_path", "./internal/inputs") }
func ServicePath() string    { return projectPath("service_path", "./internal/services") }
func MiddlewarePath() string { return projectPath("middleware_path", "./internal/middleware") }
func MigrationPath() string  { return projectPath("migration_path", "./internal/migrations") }
func ModelPath() string      { return projectPath("model_path", "./internal/models") }
func RoutePath() string      { return projectPath("route_path", "./internal/routes") }
func AIAgentPath() string    { return projectPath("ai_agent_path", "./internal/ai/agents") }

func GenerateKey() ([]byte, error) {
	key := make([]byte, 32)
	_, err := rand.Read(key)
	return key, err
}

func EncodeToBase64(data []byte) string {
	return base64.StdEncoding.EncodeToString(data)
}
