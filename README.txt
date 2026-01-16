# WebRTC 项目结构说明

## Web 测试界面
- 路径：`client/web_test`
- 访问端口：`8080`

## 动态码率控制插件（GStreamer）
- **MPP 版本**  
  文件路径：`gstreamer-plugin/dynamic_bitrate/dynamic_bitrate_mpp.c`

- **libx264 版本**  
  文件路径：`gstreamer-plugin/dynamic_bitrate/dynamic_bitrate.c`

## WebRTC DataChannel 通信
- **UDS 客户端**  
  文件路径：`uds/uds_client.cpp`  
  功能：实现 UDS ↔ WebRTC 接收端 ↔ Web 界面 的数据通道通信

## 信令服务
- **WebSocket 信令服务器**  
  文件：`websocket_server.go`  
  信令地址：`ws://<host>:8083`

## WebRTC 核心逻辑
- **主处理模块**  
  文件：`webrtc_handler.go`

## 编译说明
- 构建命令：
  ```bash
  go build .