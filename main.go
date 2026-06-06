package main

import (
	"log"

	"grass-go/internal/config"
	"grass-go/internal/gui"
	"grass-go/internal/manager"
)

func main() {
	configPath := config.GetConfigPath()
	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		log.Printf("加载配置失败: %v, 使用默认配置", err)
		cfg = &config.AppConfig{
			UserConfigs: []config.UserConfig{},
			Proxies:     []string{},
			AutoStart:   false,
		}
	}

	mgr := manager.NewManager()

	g := gui.NewGUI(cfg, mgr, configPath)

	if cfg.AutoStart && len(cfg.UserConfigs) > 0 {
		mgr.StartAll(cfg)
	}

	if err := g.Run(); err != nil {
		log.Fatal(err)
	}

	mgr.StopAll()
}
