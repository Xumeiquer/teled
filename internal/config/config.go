package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

type Config struct {
	APIID       int32  `json:"api_id"`
	APIHash     string `json:"api_hash"`
	DatabaseDir string `json:"database_dir"`
	FilesDir    string `json:"files_dir"`
	DownloadDir string `json:"download_dir"`
	APIPort     int    `json:"api_port"`
	UseTestDC   bool   `json:"use_test_dc"`
	BotToken    string `json:"bot_token,omitempty"`
	LogLevel    int    `json:"log_level"`
	ConfigFile  string `json:"-"` // Not serialized, used to track config file path
}

// DefaultConfig returns a Config with default values
func DefaultConfig() *Config {
	return &Config{
		DatabaseDir: filepath.Join(".tdlib", "database"),
		FilesDir:    filepath.Join(".tdlib", "files"),
		DownloadDir: "downloads",
		APIPort:     8080,
		UseTestDC:   false,
		LogLevel:    1,
	}
}

// Load reads configuration from a JSON file.
// If configPath is empty, it tries "config.json" in the current directory.
// Environment variables can override config file values.
func Load(configPath string) (*Config, error) {
	cfg := DefaultConfig()

	// Determine config file path
	if configPath == "" {
		configPath = "config.json"
	}

	cfg.ConfigFile = configPath

	// Try to load from config file
	if _, err := os.Stat(configPath); err == nil {
		data, err := os.ReadFile(configPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read config file %s: %w", configPath, err)
		}

		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("failed to parse config file %s: %w", configPath, err)
		}
	} else if !os.IsNotExist(err) {
		// File exists but we can't read it
		return nil, fmt.Errorf("failed to access config file %s: %w", configPath, err)
	}
	// If file doesn't exist, we'll use defaults and environment variables

	// Environment variables can override config file values
	loadFromEnv(cfg)

	// Validate required fields
	if cfg.APIID == 0 || cfg.APIHash == "" {
		return nil, fmt.Errorf("api_id and api_hash must be set in config file or environment variables")
	}

	return cfg, nil
}

// loadFromEnv loads configuration from environment variables, overriding file values
func loadFromEnv(cfg *Config) {
	if apiIDStr := os.Getenv("TELEGRAM_API_ID"); apiIDStr != "" {
		if apiID, err := parseInt32(apiIDStr); err == nil {
			cfg.APIID = apiID
		}
	}

	if apiHash := os.Getenv("TELEGRAM_API_HASH"); apiHash != "" {
		cfg.APIHash = apiHash
	}

	if dbDir := os.Getenv("TELEGRAM_DB_DIR"); dbDir != "" {
		cfg.DatabaseDir = dbDir
	}

	if filesDir := os.Getenv("TELEGRAM_FILES_DIR"); filesDir != "" {
		cfg.FilesDir = filesDir
	}

	if downloadDir := os.Getenv("DOWNLOAD_DIR"); downloadDir != "" {
		cfg.DownloadDir = downloadDir
	}

	if portStr := os.Getenv("API_PORT"); portStr != "" {
		if port, err := parseInt(portStr); err == nil {
			cfg.APIPort = port
		}
	}

	if testDC := os.Getenv("USE_TEST_DC"); testDC == "true" {
		cfg.UseTestDC = true
	}

	if botToken := os.Getenv("TELEGRAM_BOT_TOKEN"); botToken != "" {
		cfg.BotToken = botToken
	}

	if logLevelStr := os.Getenv("LOG_LEVEL"); logLevelStr != "" {
		if level, err := parseInt(logLevelStr); err == nil {
			cfg.LogLevel = level
		}
	}
}

// Save writes the configuration to a JSON file
func (c *Config) Save(path string) error {
	if path == "" {
		path = c.ConfigFile
		if path == "" {
			path = "config.json"
		}
	}

	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("failed to write config file %s: %w", path, err)
	}

	return nil
}

// Helper functions
func parseInt(s string) (int, error) {
	return strconv.Atoi(s)
}

func parseInt32(s string) (int32, error) {
	result, err := strconv.ParseInt(s, 10, 32)
	return int32(result), err
}
