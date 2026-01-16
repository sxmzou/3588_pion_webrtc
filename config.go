// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

//go:build !js
// +build !js

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config 应用程序配置
type Config struct {
	// WebSocket 配置
	WebSocket WebSocketConfig `json:"websocket"`

	// 音频配置
	Audio AudioConfig `json:"audio"`

	// 相机配置
	Camera CameraConfig `json:"camera"`

	// TURN 服务器配置
	TURN TURNConfig `json:"turn"`

	// UDS 配置
	UDS UDSConfig `json:"uds"`

	// WebRTC 配置
	WebRTC WebRTCConfig `json:"webrtc"`
}

// WebSocketConfig WebSocket 配置
type WebSocketConfig struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	Path string `json:"path"`
}

// AudioConfig 音频配置
type AudioConfig struct {
	// GStreamer 配置
	GStreamer AudioGStreamerConfig `json:"gstreamer"`
}

// CameraGStreamerConfig 相机专用GStreamer配置
type CameraGStreamerConfig struct {
	Command string `json:"command"`
	// 帧率
	FPS int    `json:"fps"`
	UDS string `json:"uds"`
	// 初始码率 (bps)
	InitialBitrate int `json:"initial_bitrate"`
}

// AudioGStreamerConfig 音频专用GStreamer配置
type AudioGStreamerConfig struct {
	Command string `json:"command"`
	// 采样间隔（毫秒）
	SampleInterval int `json:"sample_interval"`
}

// CameraConfig 相机配置
type CameraConfig struct {
	DefaultCamera int                   `json:"default_camera"`
	GStreamer     CameraGStreamerConfig `json:"gstreamer"`
}

// TURNServerConfig TURN服务器配置
type TURNServerConfig struct {
	URL        string `json:"url"`
	Username   string `json:"username"`
	Credential string `json:"credential"`
}

// TURNConfig TURN 服务器配置
type TURNConfig struct {
	Enabled bool               `json:"enabled"`
	Servers []TURNServerConfig `json:"servers"`
}

// UDSConfig UDS 配置
type UDSConfig struct {
	SocketPath string `json:"socket_path"`
	BufferSize int    `json:"buffer_size"`
}

// WebRTCConfig WebRTC 配置
type WebRTCConfig struct {
	// NACK 配置
	NACK NACKConfig `json:"nack"`

	// FEC 配置
	FEC FECConfig `json:"fec"`

	// GCC 配置
	GCC GCCConfig `json:"gcc"`
}

// NACKConfig NACK 配置
type NACKConfig struct {
	Enabled bool `json:"enabled"`
}

// FECConfig FEC 配置
type FECConfig struct {
	Enabled     bool  `json:"enabled"`
	PayloadType uint8 `json:"payload_type"`
}

// GCCConfig GCC 拥塞控制配置
type GCCConfig struct {
	// 是否启用 GCC
	Enabled bool `json:"enabled"`

	// 最小码率 (bps)
	MinBitrate int `json:"min_bitrate"`

	// 最大码率 (bps)
	MaxBitrate int `json:"max_bitrate"`

	// 编码码率比例（目标码率的百分比，0.0-1.0）
	EncoderBitrateRatio float64 `json:"encoder_bitrate_ratio"`
}

// LoadConfig 从JSON文件加载配置
func LoadConfig(configPath string) (*Config, error) {
	// 读取配置文件
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("配置文件 %s 不存在，请创建配置文件后再启动程序", configPath)
		}
		return nil, fmt.Errorf("读取配置文件失败: %v", err)
	}

	// 解析JSON
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %v", err)
	}

	return &config, nil
}

// SaveConfig 保存配置到JSON文件
func SaveConfig(config *Config, configPath string) error {
	// 格式化JSON（缩进2个空格）
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化配置失败: %v", err)
	}

	// 确保目录存在
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		return fmt.Errorf("创建配置目录失败: %v", err)
	}

	// 写入文件
	if err := os.WriteFile(configPath, data, 0644); err != nil {
		return fmt.Errorf("写入配置文件失败: %v", err)
	}

	return nil
}


// PrintConfig 打印配置信息
func (c *Config) PrintConfig() {
	fmt.Println("=== 应用配置 ===")
	fmt.Printf("WebSocket: %s:%d%s\n", c.WebSocket.Host, c.WebSocket.Port, c.WebSocket.Path)
	fmt.Printf("默认相机ID: %d, FPS: %d, 初始码率: %d kbps\n",
		c.Camera.DefaultCamera,
		c.Camera.GStreamer.FPS,
		c.Camera.GStreamer.InitialBitrate)
	fmt.Printf("UDS Socket: %s\n", c.UDS.SocketPath)
	if c.TURN.Enabled {
		fmt.Printf("TURN 服务器: \n")
		for _, server := range c.TURN.Servers {
			fmt.Printf("  - %s\n", server.URL)
		}
	} else {
		fmt.Println("TURN 服务器: 未启用")
	}

	// 打印 WebRTC 配置
	fmt.Printf("\n--- WebRTC 配置 ---\n")
	fmt.Printf("NACK: %s\n", map[bool]string{true: "启用", false: "禁用"}[c.WebRTC.NACK.Enabled])
	fmt.Printf("FEC: %s\n", map[bool]string{true: "启用", false: "禁用"}[c.WebRTC.FEC.Enabled])
	fmt.Printf("GCC: %s\n", map[bool]string{true: "启用", false: "禁用"}[c.WebRTC.GCC.Enabled])
	if c.WebRTC.GCC.Enabled {
		fmt.Printf("  码率范围: %d - %d kbps\n", c.WebRTC.GCC.MinBitrate/1000, c.WebRTC.GCC.MaxBitrate/1000)
		fmt.Printf("  编码码率比例: %.1f%%\n", c.WebRTC.GCC.EncoderBitrateRatio*100)
	}
}

// 全局配置实例
var AppConfig *Config

// InitConfig 初始化配置
func InitConfig() {
	configPath := "config.json"
	var err error

	// 加载配置文件
	AppConfig, err = LoadConfig(configPath)
	if err != nil {
		fmt.Printf("错误: %v\n", err)
		os.Exit(1)
	}

	// 打印当前配置
	AppConfig.PrintConfig()
}
