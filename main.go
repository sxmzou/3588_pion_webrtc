// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

//go:build !js
// +build !js

package main

import (
	"fmt"
	"log"
	"net/http"
)

func main() {
	// 初始化配置
	InitConfig()

	// 初始化WebRTC处理器
	if err := InitializeWebRTCHandler(); err != nil {
		log.Fatalf("Failed to initialize WebRTC handler: %v", err)
	}

	// 设置WebSocket处理程序
	http.Handle(AppConfig.WebSocket.Path, NewWebSocketHandler())

	// 启动WebSocket服务器
	addr := fmt.Sprintf("%s:%d", AppConfig.WebSocket.Host, AppConfig.WebSocket.Port)
	fmt.Printf("WebSocket server starting on %s\n", addr)
	fmt.Printf("Connect WebSocket client to ws://localhost:%d%s\n",
		AppConfig.WebSocket.Port, AppConfig.WebSocket.Path)
	log.Fatal(http.ListenAndServe(addr, nil))
}
