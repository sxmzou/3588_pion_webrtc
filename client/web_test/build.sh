#!/bin/bash
# 编译HTTP服务器

# 设置输出文件名
OUTPUT="http_server"

# 编译
echo "编译HTTP服务器..."
go build -ldflags="-s -w" -o "$OUTPUT" server.go

# 检查编译结果
if [ $? -eq 0 ]; then
    echo "编译成功: $OUTPUT"
    echo "运行命令: ./http_server"
    echo "默认端口: 8080"
    echo "可通过环境变量 PORT 修改端口: PORT=8080 ./http_server"
else
    echo "编译失败"
    exit 1
fi