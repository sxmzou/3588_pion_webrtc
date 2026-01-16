//go:build !js
// +build !js

package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// UDSServer 管理 Unix Domain Socket 服务器
type UDSServer struct {
	 SocketPath    string
	 IsRunning     bool
	 udsConn       net.PacketConn         // UDS 连接
	 udsBuffer     []byte                 // UDS 接收缓冲区
	 udsMutex      sync.Mutex             // UDS 操作互斥锁
	 lastClientAddr net.Addr              // 最后一个发送消息的客户端地址
}

// 全局 UDS 服务器实例
var globalUDSServer *UDSServer

// GetGlobalUDSServer 获取全局 UDS 服务器实例
func GetGlobalUDSServer() *UDSServer {
	if globalUDSServer == nil {
		globalUDSServer = &UDSServer{
			SocketPath: AppConfig.UDS.SocketPath,
			IsRunning:  false,
			udsBuffer:  make([]byte, AppConfig.UDS.BufferSize),
		}
	}
	return globalUDSServer
}

// NewUDSServer 创建新的 UDS 服务器实例（已弃用，使用 GetGlobalUDSServer）
func NewUDSServer() *UDSServer {
	return GetGlobalUDSServer()
}

// Start 启动 UDS 服务器
func (uds *UDSServer) Start() error {
	if uds.IsRunning {
		return nil // 已经运行中
	}

	// 清理可能存在的旧 socket 文件
	os.Remove(uds.SocketPath)

	// 创建 Unix Domain Socket (UDP-like)
	var err error
	uds.udsConn, err = net.ListenPacket("unixgram", uds.SocketPath)
	if err != nil {
		return fmt.Errorf("failed to create UDS: %v", err)
	}

	// 设置 socket 权限，允许其他用户访问
	os.Chmod(uds.SocketPath, 0777)

	uds.IsRunning = true
	fmt.Printf("UDS server listening on: %s\n", uds.SocketPath)

	return nil
}

// Stop 停止 UDS 服务器
func (uds *UDSServer) Stop() {
	if uds.udsConn != nil {
		uds.udsConn.Close()
		uds.udsConn = nil
	}
	uds.IsRunning = false
	fmt.Println("UDS server stopped")
}

// SendToUDS 发送数据到 UDS 客户端
func (uds *UDSServer) SendToUDS(data []byte) error {
	if uds.udsConn == nil {
		return fmt.Errorf("UDS not initialized")
	}

	uds.udsMutex.Lock()
	defer uds.udsMutex.Unlock()

	if uds.lastClientAddr == nil {
		return fmt.Errorf("no client connected yet")
	}

	_, err := uds.udsConn.WriteTo(data, uds.lastClientAddr)
	if err != nil {
		return fmt.Errorf("failed to send to UDS: %v", err)
	}

	return nil
}

// ReadLoop 读取 WebRTC 数据通道的数据并发送到 UDS
func (uds *UDSServer) ReadLoop(d io.Reader) {
	// 确保 UDS 连接已初始化
	if uds.udsConn == nil {
		fmt.Println("UDS not initialized, waiting for UDS server to start...")
		// 等待 UDS 初始化
		for uds.udsConn == nil {
			time.Sleep(100 * time.Millisecond)
		}
	}

	for {
		buffer := make([]byte, 1024) // 创建 1KB 缓冲区
		n, err := d.Read(buffer)     // 从数据通道读取数据
		if err != nil {
			fmt.Println("Datachannel closed; Exit the readloop:", err) // 数据通道关闭时退出循环
			return
		}

		// 打印接收到的消息
		fmt.Printf("Message from DataChannel: %s\n", string(buffer[:n]))

		// 转发到 UDS
		if err := uds.SendToUDS(buffer[:n]); err != nil {
			fmt.Printf("Failed to forward to UDS: %v\n", err)
		}
	}
}

// WriteLoop 创建 UDS 服务器并持续读取 UDS 数据发送到 WebRTC
func (uds *UDSServer) WriteLoop(d io.Writer) {
	// 启动 UDS 服务器
	if err := uds.Start(); err != nil {
		fmt.Printf("Failed to start UDS server: %v\n", err)
		return
	}
	defer uds.Stop()

	// 循环读取 UDS 数据
	for {
		// 检查停止信号
		if dataChannelDone != nil {
			select {
			case <-dataChannelDone:
				fmt.Println("WriteLoop received stop signal, exiting")
				return
			default:
				// 继续处理
			}
		}

		// 从 UDS 接收数据
		n, addr, err := uds.udsConn.ReadFrom(uds.udsBuffer)
		if err != nil {
			fmt.Printf("UDS read error: %v\n", err)
			// 如果是正常关闭，退出循环
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			return
		}

		// 保存客户端地址
		uds.udsMutex.Lock()
		uds.lastClientAddr = addr
		uds.udsMutex.Unlock()

		// 安全检查：确保 addr 和 d 不为 nil
		if addr == nil {
			fmt.Println("Warning: received data with nil address, skipping")
			continue
		}

		// 打印接收到的信息
		fmt.Printf("Received from UDS (%s): %s\n", addr.String(), string(uds.udsBuffer[:n]))

		// 安全检查：确保 Writer 可用
		if d == nil {
			fmt.Println("Warning: data channel writer is nil, skipping forward to data channel")
			continue
		}

		// 转发到数据通道
		if _, err := d.Write(uds.udsBuffer[:n]); err != nil {
			fmt.Printf("Failed to forward to data channel: %v\n", err)
			continue
		}

		// 发送确认回执到 UDS 客户端
		ackMsg := fmt.Sprintf("ACK: Received %d bytes at %s", n, time.Now().Format("15:04:05"))
		uds.udsConn.WriteTo([]byte(ackMsg), addr)
	}
}

// ReadLoop 读取 WebRTC 数据通道的数据并发送到 UDS (包装函数)
func ReadLoop(d io.Reader) {
	udsServer := GetGlobalUDSServer()
	udsServer.ReadLoop(d)
}

// WriteLoop 创建 UDS 服务器并持续读取 UDS 数据发送到 WebRTC (包装函数)
func WriteLoop(d io.Writer) {
	udsServer := GetGlobalUDSServer()
	udsServer.WriteLoop(d)
}

// StopUDS 停止全局UDS服务器
func StopUDS() {
	if globalUDSServer != nil {
		globalUDSServer.Stop()
	}
}