package configs

import "lemmego.org/config"

// App is the configuration All puts under "app".
func App() config.M {
	return config.M{
		"name":            config.MustEnv("APP_NAME", "Lemmego"),
		"host":            config.MustEnv("APP_HOST", ""),
		"port":            config.MustEnv("APP_PORT", 1490),
		"env":             config.MustEnv("APP_ENV", "development"),
		"debug":           config.MustEnv("APP_DEBUG", false),
		"config_path":     config.MustEnv("CONFIG_PATH", "./internal/configs"),
		"command_path":    config.MustEnv("COMMAND_PATH", "./internal/commands"),
		"handler_path":    config.MustEnv("HANDLER_PATH", "./internal/handlers"),
		"input_path":      config.MustEnv("INPUT_PATH", "./internal/inputs"),
		"service_path":    config.MustEnv("SERVICE_PATH", "./internal/services"),
		"middleware_path": config.MustEnv("MIDDLEWARE_PATH", "./internal/middleware"),
		"migration_path":  config.MustEnv("MIGRATION_PATH", "./internal/migrations"),
		"model_path":      config.MustEnv("MODEL_PATH", "./internal/models"),
		"route_path":      config.MustEnv("ROUTE_PATH", "./internal/routes"),
		"ai_agent_path":   config.MustEnv("AI_AGENT_PATH", "./internal/ai/agents"),
	}
}
