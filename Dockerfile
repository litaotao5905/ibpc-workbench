FROM alpine:3.21

# 安装根证书与时区支持 (飞书 API HTTPS 通信与上海时区必需)
RUN apk --no-cache add ca-certificates tzdata

WORKDIR /app

# 从构建上下文复制预编译 Linux 二进制文件 (内嵌前端静态资源)
COPY ibpc-workbench-linux /app/ibpc-workbench
RUN chmod +x /app/ibpc-workbench

# 预创建持久化目录（配置目录由 compose 挂载 ./cfg）
RUN mkdir -p /app/data /app/cfg

# 默认时区设为中国标准时间 (Asia/Shanghai)
ENV TZ=Asia/Shanghai

# 暴露工作台服务端口
EXPOSE 8099

# 数据持久化挂载点
VOLUME ["/app/data", "/app/cfg"]

# 启动容器时运行服务 (容器内禁止自动调用 open 浏览器)
ENTRYPOINT ["/app/ibpc-workbench"]
CMD ["-config", "/app/cfg/config.yaml", "-open=false"]
