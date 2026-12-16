package config

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Title, Description, SiteURL, FaviconURL, Secret string
	ListenAddr                                      string
	Production                                      bool
}

const DefaultListenAddr = "0.0.0.0:5000"

// Load reads a project-root .env file without replacing variables supplied by
// the process environment. The secret.key file is a development fallback only.
func Load(projectDir, dataDir string) (Config, error) {
	dotenv, err := readDotEnv(filepath.Join(projectDir, ".env"))
	if err != nil {
		return Config{}, err
	}
	get := func(key, fallback string) string {
		if value, ok := os.LookupEnv(key); ok {
			return value
		}
		if value, ok := dotenv[key]; ok {
			return value
		}
		return fallback
	}
	production := strings.EqualFold(get("APP_ENV", get("FLASK_ENV", "")), "production")
	debug := strings.ToLower(strings.TrimSpace(get("FLASK_DEBUG", "")))
	if debug == "0" || debug == "false" {
		production = true
	}

	secret := strings.TrimSpace(get("SECRET_KEY", ""))
	if production && (secret == "" || secret == "your-secret-key-here" || secret == "dev-key-please-change-in-production") {
		return Config{}, fmt.Errorf("production mode requires a real SECRET_KEY in .env or the process environment")
	}
	if secret == "" {
		secret, err = loadOrCreateDevelopmentSecret(dataDir)
		if err != nil {
			return Config{}, err
		}
	}

	listenAddr := strings.TrimSpace(get("LISTEN_ADDR", ""))
	if listenAddr == "" {
		listenAddr = DefaultListenAddr
	}

	return Config{
		Title:       get("SITE_TITLE", "PurEcho"),
		Description: get("SITE_DESCRIPTION", "A simple blog powered by Flask"),
		SiteURL:     get("SITE_URL", "http://localhost:5000"),
		FaviconURL:  get("FAVICON_URL", "https://media.235421.xyz/favicon.ico"),
		Secret:      secret,
		ListenAddr:  listenAddr,
		Production:  production,
	}, nil
}

func loadOrCreateDevelopmentSecret(dataDir string) (string, error) {
	secretPath := filepath.Join(dataDir, "secret.key")
	if secret, err := os.ReadFile(secretPath); err == nil {
		if value := strings.TrimSpace(string(secret)); value != "" {
			return value, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(b)
	if err := os.WriteFile(secretPath, []byte(secret), 0600); err != nil {
		return "", err
	}
	return secret, nil
}

func readDotEnv(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf(".env line %d: expected KEY=VALUE", lineNumber)
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf(".env line %d: empty key", lineNumber)
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			if value[0] == '"' {
				unquoted, err := strconv.Unquote(value)
				if err != nil {
					return nil, fmt.Errorf(".env line %d: %w", lineNumber, err)
				}
				value = unquoted
			} else {
				value = value[1 : len(value)-1]
			}
		} else if comment := strings.Index(value, "#"); comment >= 0 {
			value = strings.TrimSpace(value[:comment])
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}
