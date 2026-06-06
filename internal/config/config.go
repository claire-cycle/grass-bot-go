package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

type UserConfig struct {
	UserID     string `json:"userId"`
	ProxyCount int    `json:"proxyCount"`
	Enabled    bool   `json:"enabled"`
}

type AppConfig struct {
	UserConfigs []UserConfig `json:"userConfigs"`
	Proxies     []string     `json:"proxies"`
	AutoStart   bool         `json:"autoStart"`
}

type ProxyInfo struct {
	ID        int
	Host      string
	Port      int
	Username  string
	Password  string
	BrowserID string
}

func GetConfigPath() string {
	exePath, err := os.Executable()
	if err != nil {
		return "config.json"
	}
	return filepath.Join(filepath.Dir(exePath), "config.json")
}

func LoadConfig(path string) (*AppConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &AppConfig{
				UserConfigs: []UserConfig{},
				Proxies:     []string{},
				AutoStart:   false,
			}, nil
		}
		return nil, err
	}
	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.UserConfigs == nil {
		cfg.UserConfigs = []UserConfig{}
	}
	if cfg.Proxies == nil {
		cfg.Proxies = []string{}
	}
	return &cfg, nil
}

func SaveConfig(path string, cfg *AppConfig) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

func ParseProxyLines(lines []string) []ProxyInfo {
	var proxies []ProxyInfo
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 4)
		if len(parts) < 4 {
			continue
		}
		port, err := strconv.Atoi(parts[1])
		if err != nil {
			continue
		}
		proxies = append(proxies, ProxyInfo{
			ID:        i + 1,
			Host:      parts[0],
			Port:      port,
			Username:  parts[2],
			Password:  parts[3],
			BrowserID: uuid.New().String(),
		})
	}
	return proxies
}

func (p *ProxyInfo) Address() string {
	return fmt.Sprintf("%s:%d", p.Host, p.Port)
}
