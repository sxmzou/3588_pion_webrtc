package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
)

func main() {
	// 获取当前工作目录
	wd, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}

	// 配置静态文件服务器
	fs := http.FileServer(http.Dir(wd))
	http.Handle("/", fs)

	// 配置端口
	port := "8080"
	if envPort := os.Getenv("PORT"); envPort != "" {
		port = envPort
	}

	// 启动服务器
	addr := fmt.Sprintf(":%s", port)
	fmt.Printf("HTTP服务器启动在端口 %s\n", port)
	fmt.Printf("访问 http://localhost%s\n", addr)
	fmt.Printf("HTML文件路径: %s/websocket_server.html\n", wd)

	log.Fatal(http.ListenAndServe(addr, nil))
}