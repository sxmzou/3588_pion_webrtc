// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

//go:build !js
// +build !js

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"golang.org/x/net/websocket"
)

// WebSocketMessage defines the structure of WebSocket messages
type WebSocketMessage struct {
	Type    string      `json:"type"`
	Message interface{} `json:"message"`
}

// ICECandidateMessage ICE候选消息结构（对应客户端发送的格式）
type ICECandidateMessage struct {
	Type          string `json:"type"`
	Candidate     string `json:"candidate"`
	SDPMid        string `json:"sdpMid"`
	SDPMLineIndex string `json:"sdpMLineIndex"`
}

// CreatePeerConnectionMessage 创建PeerConnection的消息结构
type CreatePeerConnectionMessage struct {
	SDP    string              `json:"sdp"`    // SDP 信息
	Config WebRTCConfigMessage `json:"config"` // WebRTC 配置
}

// WebRTCConfigMessage WebRTC配置消息结构
type WebRTCConfigMessage struct {
	InitialBitrate int                `json:"initial_bitrate,omitempty"` // 初始码率（可选，bps）
	NACK           *NACKConfigMessage `json:"nack,omitempty"`            // NACK配置（可选）
	FEC            *FECConfigMessage  `json:"fec,omitempty"`             // FEC配置（可选）
	GCC            *GCCConfigMessage  `json:"gcc,omitempty"`             // GCC配置（可选）
}

// NACKConfigMessage NACK配置
type NACKConfigMessage struct {
	Enabled bool `json:"enabled"`
}

// FECConfigMessage FEC配置
type FECConfigMessage struct {
	Enabled     bool  `json:"enabled"`
	PayloadType uint8 `json:"payload_type"`
}

// GCCConfigMessage GCC配置
type GCCConfigMessage struct {
	Enabled             bool    `json:"enabled"`
	MinBitrate          int     `json:"min_bitrate"`
	MaxBitrate          int     `json:"max_bitrate"`
	EncoderBitrateRatio float64 `json:"encoder_bitrate_ratio"`
}

// WebSocketHandler WebSocket处理器
type WebSocketHandler struct{}

// Global WebSocket connection for sending status messages
// 全局 WebSocket 连接，用于发送状态消息
var (
	globalWSConn *websocket.Conn
	wsMutex      sync.RWMutex
)

// NewWebSocketHandler 创建新的WebSocket处理器
func NewWebSocketHandler() websocket.Server {
	return websocket.Server{
		Handshake: func(config *websocket.Config, r *http.Request) error {
			// 禁用 Origin 校验，允许所有来源的连接
			// 注意：这仅用于开发环境，生产环境中应该限制允许的 Origin
			return nil
		},
		Handler: handleWebSocket,
	}
}

// SendStatus 全局函数，向客户端发送状态消息
// 可以在程序的任何地方调用此函数
func SendStatus(message interface{}) error {
	wsMutex.RLock()
	defer wsMutex.RUnlock()

	if globalWSConn == nil {
		return fmt.Errorf("no active WebSocket connection")
	}

	statusMsg := WebSocketMessage{
		Type:    "SendStatus",
		Message: message,
	}

	return websocket.JSON.Send(globalWSConn, statusMsg)
}

// CloseConnection 关闭 WebSocket 连接并清理资源
func CloseConnection() error {
	wsMutex.Lock()
	defer wsMutex.Unlock()

	if globalWSConn == nil {
		return fmt.Errorf("no active WebSocket connection to close")
	}

	// 发送 close 消息给客户端
	closeMsg := WebSocketMessage{
		Type:    "close",
		Message: "Server is closing the connection",
	}

	// 尝试发送 close 消息（如果连接仍然有效）
	websocket.JSON.Send(globalWSConn, closeMsg)

	// 关闭连接
	err := globalWSConn.Close()
	globalWSConn = nil

	return err
}

// handleWebSocket handles WebSocket connections
func handleWebSocket(ws *websocket.Conn) {

	// 设置全局 WebSocket 连接
	wsMutex.Lock()
	globalWSConn = ws
	wsMutex.Unlock()

	// 当客户端断开连接时清理资源
	defer func() {

		// 清理全局连接
		wsMutex.Lock()
		globalWSConn = nil
		wsMutex.Unlock()

		ws.Close()
		// 清理所有WebRTC资源
		CleanupAllResources()
	}()

	for {
		// Read message from WebSocket
		var msg WebSocketMessage
		err := websocket.JSON.Receive(ws, &msg)
		if err != nil {
			// 当连接关闭时，这是正常的
			break
		}

		// Handle different message types
		switch msg.Type {
		case "createPeerConnection":
			// 解析消息为CreatePeerConnectionMessage格式
			var createMsg CreatePeerConnectionMessage
			var sdp string

			// 尝试将msg.Message解析为新的格式
			msgBytes, err := json.Marshal(msg.Message)
			if err != nil {
				sendErrorResponse(ws, "Invalid message format")
				continue
			}

			if err := json.Unmarshal(msgBytes, &createMsg); err != nil {
				sendErrorResponse(ws, "Invalid message format: expected string SDP or object with sdp and config")
				continue
			} else {
				// 新格式，更新配置并使用SDP
				if err := UpdateWebRTCConfig(createMsg.Config); err != nil {
					sendErrorResponse(ws, fmt.Sprintf("Failed to update WebRTC config: %v", err))
					continue
				}
				sdp = createMsg.SDP
			}

			// Create PeerConnection and get answer
			answer, err := CreatePeerConnection(sdp)
			if err != nil {
				sendErrorResponse(ws, err.Error())
				// 发送失败状态
				SendStatus(map[string]interface{}{
					"event":  "createPeerConnection",
					"status": "failed",
					"error":  err.Error(),
				})
				continue
			}

			// Send answer with SDP as message
			response := WebSocketMessage{
				Type:    "answer",
				Message: answer,
			}
			if err := websocket.JSON.Send(ws, response); err != nil {
				// 发送发送错误状态
				SendStatus(map[string]interface{}{
					"event":   "createPeerConnection",
					"status":  "warning",
					"message": "PeerConnection created but answer send failed",
					"error":   err.Error(),
				})
				continue
			}

			// 发送成功状态
			SendStatus(map[string]interface{}{
				"event":   "createPeerConnection",
				"status":  "success",
				"message": "PeerConnection created successfully",
			})

		case "addVideo":
			// Add video and get answer
			sdp, err := AddVideo(msg.Message)
			if err != nil {
				sendErrorResponse(ws, err.Error())
				// 发送失败状态
				SendStatus(map[string]interface{}{
					"event":  "addVideo",
					"status": "failed",
					"error":  err.Error(),
				})
				continue
			}

			// Send answer with SDP as message
			response := WebSocketMessage{
				Type:    "answer",
				Message: sdp,
			}
			if err := websocket.JSON.Send(ws, response); err != nil {
				// 发送发送错误状态
				SendStatus(map[string]interface{}{
					"event":   "addVideo",
					"status":  "warning",
					"message": "Video added but answer send failed",
					"error":   err.Error(),
				})
				continue
			}

			// 发送成功状态
			SendStatus(map[string]interface{}{
				"event":   "addVideo",
				"status":  "success",
				"message": "Video track added successfully",
			})

		case "removeVideo":
			// Remove video and get answer
			sdp, err := RemoveVideo(msg.Message)
			if err != nil {
				sendErrorResponse(ws, err.Error())
				// 发送失败状态
				SendStatus(map[string]interface{}{
					"event":  "removeVideo",
					"status": "failed",
					"error":  err.Error(),
				})
				continue
			}

			// Send answer with SDP as message
			response := WebSocketMessage{
				Type:    "answer",
				Message: sdp,
			}
			if err := websocket.JSON.Send(ws, response); err != nil {
			}

			// 发送成功状态
			SendStatus(map[string]interface{}{
				"event":   "removeVideo",
				"status":  "success",
				"message": "Video track removed successfully",
			})

		case "switchCamera":
			// Handle camera switch - no parameters needed
			result, err := SwitchCamera()
			if err != nil {
				sendErrorResponse(ws, err.Error())
				// 发送失败状态
				SendStatus(map[string]interface{}{
					"event":  "switchCamera",
					"status": "failed",
					"error":  err.Error(),
				})
				continue
			}

			// Send response
			response := WebSocketMessage{
				Type:    "switchCamera",
				Message: result,
			}
			if err := websocket.JSON.Send(ws, response); err != nil {
				// 发送发送错误状态
				SendStatus(map[string]interface{}{
					"event":   "switchCamera",
					"status":  "warning",
					"message": "Camera switched but response send failed",
					"error":   err.Error(),
				})
				continue
			}

			// 发送成功状态
			SendStatus(map[string]interface{}{
				"event":   "switchCamera",
				"status":  "success",
				"message": "Camera switched successfully",
				"camera":  result["currentCamera"],
			})

		case "ice-candidate":
			// Handle ICE candidate
			iceMsgData, err := json.Marshal(msg.Message)
			if err != nil {
				sendErrorResponse(ws, "Invalid ICE candidate format")
				continue
			}

			var iceMsg ICECandidateMessage
			if err := json.Unmarshal(iceMsgData, &iceMsg); err != nil {
				sendErrorResponse(ws, "Invalid ICE candidate format")
				continue
			}

			// 设置消息类型
			iceMsg.Type = msg.Type
			// 处理ICE候选
			HandleICECandidateMessage(iceMsg)

		case "close":
			// 处理客户端发送的 close 消息（仅关闭 PeerConnection）
			// 清理所有资源但不关闭 WebSocket
			CleanupAllResources()
			// 发送响应告诉客户端资源已清理
			// 不退出循环，保持 WebSocket 连接
			continue

		default:
			sendErrorResponse(ws, fmt.Sprintf("Unknown message type: %s", msg.Type))
		}
	}
}

// sendErrorResponse sends an error response over WebSocket
func sendErrorResponse(ws *websocket.Conn, message string) {
	response := WebSocketMessage{
		Type:    "error",
		Message: message,
	}
	if err := websocket.JSON.Send(ws, response); err != nil {
	}
}
