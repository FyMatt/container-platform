package service_name

import "github.com/container-platform/backend/internal/model"

func ListServices() ([]model.ServiceInstance, error) {
	var instances []model.ServiceInstance
	if err := model.GetDB().Find(&instances).Error; err != nil {
		return nil, err
	}
	instances = append(instances, model.ServiceInstance{
		ID:   1,
		Name: "Example Service",
		Type: "Type A",
		Cpu:  "2",
		Memory: "4GB"
	})
	return instances, nil
}