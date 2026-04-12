# 🐳 容器云平台

一个轻量级的容器管理平台，支持 Docker 容器管理、Kubernetes 应用部署、镜像构建和文件管理，提供 Web 可视化界面。

![Go Version](https://img.shields.io/badge/Go-1.21+-blue)
![License](https://img.shields.io/badge/License-MIT-green)
![Platform](https://img.shields.io/badge/Platform-Linux-orange)

## ✨ 功能特性

### 🐋 Docker 管理
- 容器生命周期管理（创建、启动、停止、删除）
- 实时日志查看（WebSocket 流式传输）
- 交互式终端（Web Terminal）
- 资源监控（CPU、内存、网络）
- 镜像管理（拉取、删除、构建）
- Dockerfile 构建（支持多阶段构建）

### ☸️ Kubernetes 支持
- Deployment 部署与管理
- 滚动更新（Rolling Update）
- 服务暴露（NodePort）
- Pod 管理与日志查看
- 集群事件监控
- 网络拓扑可视化

### 📁 文件管理
- 挂载卷文件浏览器
- 支持 Docker 和 K8s 卷管理
- 文件上传/下载（支持压缩包自动解压）
- 在线阅览文件

### 📊 监控面板
- 系统资源监控（CPU、内存、磁盘）
- 负载均衡监控
- 网络 I/O 统计
- 运行时间显示
- 历史趋势图表

## 🛠️ 技术栈

- **后端**: Go + Gin 框架
- **前端**: HTML5 + JavaScript (原生) + Chart.js
- **容器**: Docker SDK (client-go)
- **编排**: Kubernetes client-go
- **数据库**: SQLite3
- **认证**: JWT + 内存黑名单
- **终端**: Xterm.js + WebSocket

## 🚀 快速开始

### 环境要求

- Linux 操作系统（推荐 Ubuntu 20.04+ / CentOS 7+）
- Go 1.21+
- Docker 20.10+
- Minikube v1.30+ (可选，用于 K8s 功能)
- kubectl (可选)

### 安装步骤

#### 方式一：使用一键脚本（推荐）

```bash
# 克隆项目
git clone https://github.com/yourusername/container-platform.git
cd container-platform

# 赋予执行权限并运行
chmod +x install.sh
./install.sh