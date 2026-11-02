APP_NAME=ibpc-workbench
VERSION=1.0.0

.PHONY: all build run test clean build-all

all: build

build:
	@echo "🔨 正在编译 $(APP_NAME) (本地架构)..."
	go build -ldflags="-s -w" -o $(APP_NAME) .
	@echo "✅ 编译完成: ./$(APP_NAME)"

run:
	@echo "🚀 启动 $(APP_NAME)..."
	go run .

run-mock:
	@echo "🧪 启动 $(APP_NAME) (离线模拟模式)..."
	go run . -mock

test:
	@echo "🧪 运行自动化并发单元测试与竞态检测..."
	go test -race -v ./...

build-all:
	@echo "📦 开始多平台跨架构交叉编译..."
	@mkdir -p dist
	GOOS=darwin GOARCH=arm64 go build -ldflags="-s -w" -o dist/$(APP_NAME)-darwin-arm64 .
	GOOS=darwin GOARCH=amd64 go build -ldflags="-s -w" -o dist/$(APP_NAME)-darwin-amd64 .
	GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/$(APP_NAME)-linux-amd64 .
	GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o dist/$(APP_NAME)-windows-amd64.exe .
	@echo "✅ 跨平台构建成功，产物位于 ./dist/"

clean:
	rm -f $(APP_NAME)
	rm -rf dist
