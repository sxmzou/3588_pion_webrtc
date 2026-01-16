#!/bin/bash
go build -ldflags="-s -w" -o websocket_server main.go websocket_server.go webrtc_handler.go uds.go config.go