package main

import (
	"github.com/container-platform/backend/internal/api"
	"github.com/container-platform/backend/internal/config"
	"github.com/container-platform/backend/internal/model"
)

func main(){
	cfg, _ := config.Load()

	model.InitDB(cfg.DB)

	r := api.SetupRouter()
	r.Run(":8080")
}