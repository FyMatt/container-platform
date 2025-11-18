package model

import (
	"gorm.io/gorm"
	"time"
) 

type ServiceInstance struct {
	ID				string 				`gorm:"primaryKey" json:"id"`
	ServiceName		string 				`json:"service_name"`	//服务名称
	Type			string 				`json:"type"`         //服务类型
	Cpu				string 				`json:"cpu"`          //CPU配置
	Memory			string 				`json:"memory"`       //内存配置
	CreatedAt   	time.Time 			`json:"created_at"`
	DeletedAt	    gorm.DeletedAt 		`gorm:"index"`
}