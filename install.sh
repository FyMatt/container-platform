#!/bin/bash

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

# 项目名称
APP_NAME="container-platform"
APP_VERSION="1.0.0"

# 检查是否为 root 用户
check_root() {
    if [ "$EUID" -ne 0 ]; then 
        echo -e "${YELLOW}⚠️  建议使用 root 用户运行，部分功能可能需要提权${NC}"
        echo ""
    fi
}

# 检查依赖
check_dependencies() {
    echo -e "${BLUE}🔍 检查依赖环境...${NC}"
    
    # 检查 Go
    if ! command -v go &> /dev/null; then
        echo -e "${RED}❌ Go 未安装，请先安装 Go 1.21+${NC}"
        echo -e "   安装指南: https://golang.org/doc/install"
        exit 1
    fi
    
    GO_VERSION=$(go version | grep -o 'go[0-9.]*' | head -1 | sed 's/go//')
    echo -e "${GREEN}✅ Go 版本: $GO_VERSION${NC}"
    
    # 检查 Docker
    if ! command -v docker &> /dev/null; then
        echo -e "${RED}❌ Docker 未安装${NC}"
        echo -e "   安装命令: curl -fsSL https://get.docker.com | sh"
        exit 1
    fi
    
    if ! docker info &> /dev/null; then
        echo -e "${YELLOW}⚠️  Docker 服务未启动，尝试启动...${NC}"
        sudo systemctl start docker || {
            echo -e "${RED}❌ Docker 启动失败${NC}"
            exit 1
        }
    fi
    echo -e "${GREEN}✅ Docker 运行正常${NC}"
    
    # 检查 Minikube（可选）
    if command -v minikube &> /dev/null; then
        echo -e "${GREEN}✅ Minikube 已安装${NC}"
        if minikube status | grep -q "Running"; then
            echo -e "${GREEN}✅ Minikube 运行中${NC}"
        else
            echo -e "${YELLOW}⚠️  Minikube 未启动，K8s 功能将不可用${NC}"
            echo -e "   如需 K8s 功能，请运行: minikube start --driver=docker"
        fi
    else
        echo -e "${YELLOW}⚠️  Minikube 未安装，K8s 功能将不可用${NC}"
        echo -e "   安装命令: curl -LO https://storage.googleapis.com/minikube/releases/latest/minikube-linux-amd64 && sudo install minikube-linux-amd64 /usr/local/bin/minikube"
    fi
    
    echo ""
}

# 创建目录结构
setup_directories() {
    echo -e "${BLUE}📁 创建项目目录...${NC}"
    
    mkdir -p uploads
    
    echo -e "${GREEN}✅ 目录创建完成${NC}"
    echo ""
}

# 下载依赖
install_dependencies() {
    echo -e "${BLUE}📦 下载 Go 依赖...${NC}"
    
    if [ -f "go.mod" ]; then
        go mod tidy
        if [ $? -eq 0 ]; then
            echo -e "${GREEN}✅ 依赖下载完成${NC}"
        else
            echo -e "${RED}❌ 依赖下载失败${NC}"
            exit 1
        fi
    else
        echo -e "${YELLOW}⚠️  未找到 go.mod，初始化模块...${NC}"
        go mod init container-platform
        go get github.com/gin-gonic/gin
        go get github.com/docker/docker/client
        go get k8s.io/client-go@v0.28.0
        go get github.com/golang-jwt/jwt/v5
        go get github.com/gorilla/websocket
        go get github.com/shirou/gopsutil/v3
        go get github.com/mattn/go-sqlite3
        go get golang.org/x/time/rate
    fi
    echo ""
}

# 构建项目
build_project() {
    echo -e "${BLUE}🔨 构建项目...${NC}"
    
    # 设置编译参数
    CGO_ENABLED=1 GOOS=linux go build -ldflags="-s -w" -o $APP_NAME main.go
    
    if [ $? -eq 0 ]; then
        echo -e "${GREEN}✅ 构建成功: ./$APP_NAME${NC}"
        chmod +x $APP_NAME
    else
        echo -e "${RED}❌ 构建失败${NC}"
        exit 1
    fi
    echo ""
}

# 创建 systemd 服务（可选）
create_service() {
    echo -e "${BLUE}📝 创建系统服务（可选）...${NC}"
    read -p "是否创建 systemd 服务？(y/n) " -n 1 -r
    echo ""
    
    if [[ $REPLY =~ ^[Yy]$ ]]; then
        SERVICE_FILE="/etc/systemd/system/${APP_NAME}.service"
        
        sudo tee $SERVICE_FILE > /dev/null <<EOF
[Unit]
Description=Container Platform
After=network.target docker.service
Requires=docker.service

[Service]
Type=simple
User=root
WorkingDirectory=$(pwd)
ExecStart=$(pwd)/$APP_NAME
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
EOF
        # 👆 关键修复：EOF 必须顶格，无任何缩进
        
        sudo systemctl daemon-reload
        echo -e "${GREEN}✅ 服务已创建${NC}"
        echo -e "   启动: sudo systemctl start $APP_NAME"
        echo -e "   停止: sudo systemctl stop $APP_NAME"
        echo -e "   查看状态: sudo systemctl status $APP_NAME"
        echo -e "   开机自启: sudo systemctl enable $APP_NAME"
    fi
    echo ""
}

# 启动项目
start_project() {
    echo -e "${BLUE}🚀 启动项目...${NC}"
    echo -e "   访问地址: ${GREEN}http://localhost:8080/static/${NC}"
    echo -e "   默认账号: ${GREEN}admin${NC}"
    echo -e "   默认密码: ${GREEN}admin123${NC}"
    echo ""
    echo -e "${YELLOW}按 Ctrl+C 停止运行${NC}"
    echo "=================================="
    echo ""
    
    ./$APP_NAME
}

# 主函数
main() {
    echo -e "${GREEN}"
    echo "╔════════════════════════════════════╗"
    echo "║      容器云平台安装脚本            ║"
    echo "║      Container Platform v${APP_VERSION}     ║"
    echo "╚════════════════════════════════════╝"
    echo -e "${NC}"
    echo ""
    
    check_root
    check_dependencies
    setup_directories
    install_dependencies
    build_project
    create_service
    
    echo -e "${GREEN}🎉 安装完成！${NC}"
    echo ""
    
    read -p "是否立即启动？(y/n) " -n 1 -r
    echo ""
    if [[ $REPLY =~ ^[Yy]$ ]]; then
        start_project
    else
        echo -e "   手动启动: ${GREEN}./$APP_NAME${NC}"
    fi
}

# 运行主函数
main
