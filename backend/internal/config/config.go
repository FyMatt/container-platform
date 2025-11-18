package config

import "github.com/spf13/viper"

type Config struct {
	DB   DBConfig `mapstructure:"db"`
	Server ServerConfig `mapstructure:"server"`
}

type DBConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
}

func Load() (*Config, error) {
	viper.SetConfigFile("configs/dev.yaml")
	if err := viper.ReadInConfig(); err != nil {
		return nil, err
	}
	var cfg Config
	return &cfg, viper.Unmarshal(&cfg)
}