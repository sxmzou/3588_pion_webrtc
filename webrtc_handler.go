// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

//go:build !js
// +build !js

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/pion/interceptor" // Pion 拦截器库，用于处理 RTP 包的中间件
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/randutil"            // 随机数生成工具
	"github.com/pion/webrtc/v4"           // Pion WebRTC 核心库
	"github.com/pion/webrtc/v4/pkg/media" // 媒体处理相关功能
)

var peerConnection *webrtc.PeerConnection //nolint // 全局 PeerConnection 实例
var dataChannelIO io.ReadWriteCloser      //nolint // 全局数据通道 IO 变量
var dataChannelDone chan bool             //nolint // 用于停止数据通道协程的信号

var (
	activeCamera       int                   // 当前活跃的相机：0=/dev/video0，1=/dev/video2
	ProcessingActive   bool                  // 视频处理是否活跃
	ProcessingDone     chan bool             // 用于停止视频处理循环的信号
	bandwidthEstimator cc.BandwidthEstimator // GCC 带宽估计器
	cmd                *exec.Cmd             // C程序进程
	stdinPipe          io.WriteCloser        // C程序的stdin管道
)

// InitializeWebRTCHandler 初始化WebRTC处理器
func InitializeWebRTCHandler() error {
	var err error

	// 创建媒体引擎并注册默认编解码器
	// Create media engine and register default codecs
	mediaEngine := &webrtc.MediaEngine{}
	if err = mediaEngine.RegisterDefaultCodecs(); err != nil {
		return err
	}

	// 创建拦截器注册表
	// Create interceptor registry
	interceptorRegistry := &interceptor.Registry{}

	// 根据配置决定是否启用 FEC
	// Configure FlexFEC-03 forward error correction based on config
	if AppConfig.WebRTC.FEC.Enabled {
		fmt.Printf("Enabling FEC with PayloadType: %d\n", AppConfig.WebRTC.FEC.PayloadType)
		if err = webrtc.ConfigureFlexFEC03(webrtc.PayloadType(AppConfig.WebRTC.FEC.PayloadType), mediaEngine, interceptorRegistry); err != nil {
			fmt.Printf("Warning: Failed to configure FlexFEC: %v\n", err)
			// 继续执行，FEC 不是必需的
		}
	} else {
		fmt.Println("FEC is disabled in configuration")
	}
	// 根据配置决定是否启用 NACK
	// Register default interceptors based on NACK config
	if AppConfig.WebRTC.NACK.Enabled {
		fmt.Println("Enabling NACK")
		if err = webrtc.RegisterDefaultInterceptors(mediaEngine, interceptorRegistry); err != nil {
			return err
		}
	} else {
		fmt.Println("NACK is disabled in configuration")
		// 不注册默认拦截器，避免启用 NACK
		// Do not register default interceptors to avoid enabling NACK
	}
	// 根据配置决定是否启用 GCC 拥塞控制
	// Configure GCC congestion control based on config
	if AppConfig.WebRTC.GCC.Enabled {
		fmt.Printf("Enabling GCC with initial bitrate: %d kbps\n", AppConfig.Camera.GStreamer.InitialBitrate)

		// 创建拥塞控制器
		congestionController, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
			// 根据配置创建带参数的 GCC
			options := []gcc.Option{
				gcc.SendSideBWEInitialBitrate(AppConfig.Camera.GStreamer.InitialBitrate * 1000), // Convert kbps to bps for GCC
				gcc.SendSideBWEMinBitrate(AppConfig.WebRTC.GCC.MinBitrate * 1000),
				gcc.SendSideBWEMaxBitrate(AppConfig.WebRTC.GCC.MaxBitrate * 1000),
			}
			return gcc.NewSendSideBWE(options...)
		})
		if err != nil {
			return fmt.Errorf("failed to create GCC interceptor: %v", err)
		}

		// 回调将 BandwidthEstimator 实例保存到全局变量，以便后续可以：
		// 查询当前估计带宽（estimator.GetTargetBitrate()）
		// 手动调整编码码率
		// 记录或监控网络状况
		congestionController.OnNewPeerConnection(func(id string, estimator cc.BandwidthEstimator) { //nolint: revive
			bandwidthEstimator = estimator
			// 启动定期打印带宽统计信息的协程
			go printBandwidthStats()
		})

		// 配置 TWCC（Transport-Wide Congestion Control）头部扩展
		interceptorRegistry.Add(congestionController)
		if err = webrtc.ConfigureTWCCHeaderExtensionSender(mediaEngine, interceptorRegistry); err != nil {
			panic(err)
		}
	}
	// 创建 SettingEngine 来配置网络接口和 IP 过滤器
	// Create SettingEngine to configure network interface and IP filters
	settingEngine := webrtc.SettingEngine{}

	// 启用数据通道分离
	// Enable data channel detach
	settingEngine.DetachDataChannels()

	// 设置网络接口过滤器（暂时保留原有逻辑）
	// Set network interface filter
	settingEngine.SetInterfaceFilter(func(interfaceName string) bool {
		keep := interfaceName == "enp3s0-ovs" || interfaceName == "enp3s0"
		return keep
	})

	// 创建 API 并应用自定义的媒体引擎、拦截器注册表和 SettingEngine
	// Create API with custom media engine, interceptor registry and SettingEngine
	api := webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(interceptorRegistry),
		webrtc.WithSettingEngine(settingEngine),
	)

	// 配置 ICE 服务器
	// Configure ICE servers
	config := webrtc.Configuration{}

	// 如果启用TURN服务器，添加配置
	// Add TURN servers if enabled
	if AppConfig.TURN.Enabled {
		for _, turnServer := range AppConfig.TURN.Servers {
			config.ICEServers = append(config.ICEServers, webrtc.ICEServer{
				URLs:       []string{turnServer.URL},
				Username:   turnServer.Username,
				Credential: turnServer.Credential,
			})
		}
	}

	// 使用配置的 API 创建 PeerConnection
	// Create PeerConnection using the configured API
	if peerConnection, err = api.NewPeerConnection(config); err != nil {
		return err
	}

	// 设置Peer连接状态处理程序
	setupPeerConnectionHandlers()

	return nil
}

// setupPeerConnectionHandlers 设置PeerConnection事件处理器
func setupPeerConnectionHandlers() {
	// Set the handler for Peer connection state
	// 设置 Peer 连接状态的处理程序
	peerConnection.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		fmt.Printf("Peer Connection State has changed: %s\n", state.String())

		if state == webrtc.PeerConnectionStateFailed {
			fmt.Println("Peer Connection has gone to failed")
			// 只有在真正失败时才退出，而不是在没有连接时
		}

		// 不要在closed状态时退出，因为这是正常的断开连接过程
		if state == webrtc.PeerConnectionStateClosed {
			fmt.Println("Peer Connection has been closed")
			// 重置PeerConnection，准备下一次连接
		}
	})

	// Set ICE candidate handler
	peerConnection.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate == nil {
			fmt.Println("ICE Candidate gathering complete")
			return
		}
		fmt.Printf("ICE Candidate: %s\n", candidate.ToJSON().Candidate)
	})

	// Register data channel creation handling
	peerConnection.OnDataChannel(func(dataChannel *webrtc.DataChannel) {
		fmt.Printf("New DataChannel %s %d\n", dataChannel.Label(), dataChannel.ID())

		dataChannel.OnOpen(func() {
			fmt.Printf("Data channel '%s'-'%d' open.\n", dataChannel.Label(), dataChannel.ID())

			raw, dErr := dataChannel.Detach()
			if dErr != nil {
				fmt.Printf("Failed to detach data channel: %v\n", dErr)
				return
			}

			dataChannelIO = raw
			dataChannelDone = make(chan bool, 1)

			go ReadLoop(raw)
			go WriteLoop(raw)
		})

		dataChannel.OnClose(func() {
			fmt.Printf("Data channel '%s'-'%d' closed.\n", dataChannel.Label(), dataChannel.ID())

			if dataChannelIO != nil {
				dataChannelIO.Close()
				dataChannelIO = nil
			}

			if dataChannelDone != nil {
				select {
				case dataChannelDone <- true:
				default:
				}
			}
		})
	})
}

// UpdateWebRTCConfig 动态更新WebRTC配置
func UpdateWebRTCConfig(config WebRTCConfigMessage) error {
	// 更新初始码率配置（独立于GCC）

	if config.InitialBitrate != 0 {
		AppConfig.Camera.GStreamer.InitialBitrate = config.InitialBitrate
	}
	// 更新NACK配置
	if config.NACK != nil {
		AppConfig.WebRTC.NACK.Enabled = config.NACK.Enabled
		fmt.Printf("📝 Updated NACK config: Enabled=%v\n", config.NACK.Enabled)
	}

	// 更新FEC配置
	if config.FEC != nil {
		AppConfig.WebRTC.FEC.Enabled = config.FEC.Enabled
		AppConfig.WebRTC.FEC.PayloadType = config.FEC.PayloadType
		fmt.Printf("📝 Updated FEC config: Enabled=%v, PayloadType=%d\n",
			config.FEC.Enabled, config.FEC.PayloadType)
	}

	// 更新GCC配置
	if config.GCC != nil {
		AppConfig.WebRTC.GCC.Enabled = config.GCC.Enabled
		// 注意：InitialBitrate 不再在这里处理，它现在是独立的配置项
		if config.GCC.MinBitrate > 0 {
			AppConfig.WebRTC.GCC.MinBitrate = config.GCC.MinBitrate
		}
		if config.GCC.MaxBitrate > 0 {
			AppConfig.WebRTC.GCC.MaxBitrate = config.GCC.MaxBitrate
		}
		if config.GCC.EncoderBitrateRatio > 0 {
			AppConfig.WebRTC.GCC.EncoderBitrateRatio = config.GCC.EncoderBitrateRatio
		}
		fmt.Printf("📝 Updated GCC config: Enabled=%v, MinBitrate=%d, MaxBitrate=%d, Ratio=%.2f\n",
			config.GCC.Enabled, AppConfig.WebRTC.GCC.MinBitrate,
			AppConfig.WebRTC.GCC.MaxBitrate, AppConfig.WebRTC.GCC.EncoderBitrateRatio)
	}

	return nil
}

// CreatePeerConnection 创建新的PeerConnection并执行信令交换
func CreatePeerConnection(offer interface{}) (string, error) {
	fmt.Println("\n[CreatePeerConnection] 检查 PeerConnection 状态...")

	// 检查是否已存在 PeerConnection
	if peerConnection != nil {
		state := peerConnection.ConnectionState()
		// 如果连接状态是 new，检查是否已有轨道
		if state == webrtc.PeerConnectionStateConnecting ||
			state == webrtc.PeerConnectionStateConnected {
			SendStatus(map[string]interface{}{
				"event":  "createPeerConnection",
				"status": "haveexit",
				"error":  0,
			})
			return "", fmt.Errorf("PeerConnection already exists and is active (state: %s)", state)
		}
	}

	// 重新初始化WebRTC处理器
	// Re-initialize WebRTC handler
	if err := InitializeWebRTCHandler(); err != nil {
		fmt.Printf("[CreatePeerConnection] ❌ 初始化失败: %v\n", err)
		return "", fmt.Errorf("failed to initialize WebRTC handler: %v", err)
	}

	// Convert to webrtc.SessionDescription
	rtcOffer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  fmt.Sprintf("%v", offer),
	}

	// Ensure we only call this in the 'new' state
	if peerConnection == nil {
		return "", fmt.Errorf("peerConnection is nil after initialization")
	}

	// Perform signaling
	answer, err := handOffer(rtcOffer)
	if err != nil {
		return "", err
	}
	fmt.Println("PeerConnection has been created")

	fmt.Printf("[CreatePeerConnection] ✅ PeerConnection 创建完成，返回 Answer\n\n")
	return answer.SDP, nil
}

// AddVideo 添加视频和音频轨道
func AddVideo(offer interface{}) (string, error) {
	// 检查 track 是否已经存在且 GStreamer 已经启动
	if ProcessingActive {
		// 发送状态提示相机已经启动
		SendStatus(map[string]interface{}{
			"event":   "addVideo",
			"status":  "info",
			"message": "Video track already exists and GStreamer is already running",
		})
		return "", nil
	}

	// Convert to webrtc.SessionDescription
	rtcOffer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  fmt.Sprintf("%v", offer),
	}

	// Reset audio track to nil since we're recreating it

	// Create video track
	var err error
	videoTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264},
		fmt.Sprintf("video-%d", randutil.NewMathRandomGenerator().Uint32()),
		fmt.Sprintf("video-%d", randutil.NewMathRandomGenerator().Uint32()),
	)
	if err != nil {
		return "", err
	}

	// Add video track
	rtpVideoSender, err := peerConnection.AddTrack(videoTrack)
	if err != nil {
		return "", err
	}
	go func() {
		rtcpBuf := make([]byte, 1500)
		for {
			if _, _, rtcpErr := rtpVideoSender.Read(rtcpBuf); rtcpErr != nil {
				return
			}
		}
	}()

	// Create audio track
	audioTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus},
		fmt.Sprintf("audio-%d", randutil.NewMathRandomGenerator().Uint32()),
		fmt.Sprintf("audio-%d", randutil.NewMathRandomGenerator().Uint32()),
	)
	if err != nil {
		return "", err
	}

	// Add audio track
	rtpAudioSender, err := peerConnection.AddTrack(audioTrack)
	if err != nil {
		return "", err
	}
	go func() {
		rtcpBuf := make([]byte, 1500)
		for {
			if _, _, rtcpErr := rtpAudioSender.Read(rtcpBuf); rtcpErr != nil {
				return
			}
		}
	}()

	// Perform signaling
	answer, err := handOffer(rtcOffer)
	if err != nil {
		return "", err
	}
	fmt.Println("Video and audio tracks have been added")

	// Start audio GStreamer
	go func() {
		fmt.Println("Starting audio GStreamer")
		if err := startAudioGStreamerAndStream(audioTrack); err != nil {
			fmt.Printf("Audio GStreamer streaming error: %v\n", err)
		}
	}()
	activeCamera = 0 // 默认使用第一个相机（ID: 0）
	// Start video processing
	ProcessingActive = true
	ProcessingDone = make(chan bool, 1)
	go func() {
		fmt.Println("Starting video processing loop")
		if err := startVideoProcessingLoop(videoTrack); err != nil {
			fmt.Printf("Video processing error: %v\n", err)
		}
	}()

	// Convert response
	return answer.SDP, nil
}

// RemoveVideo 移除视频和音频轨道
func RemoveVideo(offer interface{}) (string, error) {
	// Convert to webrtc.SessionDescription
	rtcOffer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  fmt.Sprintf("%v", offer),
	}
	// Stop GStreamer
	stopMedia()

	// Remove tracks
	if senders := peerConnection.GetSenders(); len(senders) != 0 {
		for _, sender := range senders {
			if sender == nil {
				continue
			}
			track := sender.Track()
			if track == nil {
				continue
			}
			if track.Kind() == webrtc.RTPCodecTypeVideo || track.Kind() == webrtc.RTPCodecTypeAudio {
				if err := peerConnection.RemoveTrack(sender); err != nil {
					fmt.Printf("Failed to remove %s track: %v\n", track.Kind(), err)
				} else {
					fmt.Printf("Removed %s track\n", track.Kind())
				}
			}
		}
	}

	// Perform signaling
	answer, err := handOffer(rtcOffer)
	if err != nil {
		return "", err
	}
	fmt.Println("Video and audio tracks have been removed")

	// 重置为默认摄像头（ID: 0）
	activeCamera = 0

	// Convert response
	return answer.SDP, nil
}

// SwitchCamera 切换相机
func SwitchCamera() (map[string]interface{}, error) {
	// 通过stdin发送相机切换命令到C程序（格式：D:）
	if stdinPipe != nil {
		cameraCmd := "D:\n"
		fmt.Printf("📤 Sending camera switch command: %s", cameraCmd)

		_, err := stdinPipe.Write([]byte(cameraCmd))
		if err != nil {
			return nil, fmt.Errorf("Failed to send camera switch command: %v", err)
		}

		// 更新活跃相机ID（0 <-> 1 切换）
		activeCamera = 1 - activeCamera

		fmt.Printf("✅ Camera switch command sent, active camera is now ID: %d\n", activeCamera)

		return map[string]interface{}{
			"success":       true,
			"currentCamera": activeCamera,
			"message":       fmt.Sprintf("Camera switched to ID: %d", activeCamera),
		}, nil
	}

	return nil, fmt.Errorf("stdin pipe not available for camera switching")
}

// HandleICECandidateMessage 处理ICE候选消息
func HandleICECandidateMessage(iceMsg ICECandidateMessage) {
	fmt.Printf("📥 收到ICE候选消息: %+v\n", iceMsg)

	// 验证消息类型
	if iceMsg.Type != "ice" && iceMsg.Type != "ice-candidate" {
		fmt.Printf("❌ ICE候选消息类型错误: %s\n", iceMsg.Type)
		return
	}

	// 验证候选内容
	if iceMsg.Candidate == "" {
		fmt.Printf("⚠️ ICE候选内容为空，忽略\n")
		return
	}

	fmt.Printf("📥 收到ICE候选: %s\n", iceMsg.Candidate)

	// 确保PeerConnection存在
	if peerConnection == nil {
		fmt.Printf("❌ PeerConnection为空，无法添加ICE候选\n")
		return
	}

	// 创建webrtc.ICECandidateInit
	candidateInit := webrtc.ICECandidateInit{
		Candidate: iceMsg.Candidate,
	}

	// 设置SDPMid
	if iceMsg.SDPMid != "" {
		candidateInit.SDPMid = &iceMsg.SDPMid
	}

	// 设置SDPMLineIndex
	if iceMsg.SDPMLineIndex != "" {
		if sdpMLineIndex, err := strconv.Atoi(iceMsg.SDPMLineIndex); err == nil {
			sdpMLineIndexUint16 := uint16(sdpMLineIndex)
			candidateInit.SDPMLineIndex = &sdpMLineIndexUint16
		}
	}

	// 添加ICE候选
	if err := peerConnection.AddICECandidate(candidateInit); err != nil {
		fmt.Printf("❌ 添加ICE候选失败: %v\n", err)
	} else {
		fmt.Printf("✅ ICE候选已添加到PeerConnection\n")
	}
}

func handOffer(offer webrtc.SessionDescription) (*webrtc.SessionDescription, error) {
	if err := peerConnection.SetRemoteDescription(offer); err != nil {
		return nil, err
	}

	gatherComplete := webrtc.GatheringCompletePromise(peerConnection)

	answer, err := peerConnection.CreateAnswer(nil)
	if err != nil {
		return nil, err
	} else if err = peerConnection.SetLocalDescription(answer); err != nil {
		return nil, err
	}

	<-gatherComplete

	return peerConnection.LocalDescription(), nil
}

// createCProgramAndSetupPipes 启动命令并设置管道
func createCProgramAndSetupPipes() (*exec.Cmd, io.WriteCloser, io.ReadCloser, error) {
	// 从配置文件获取命令
	command := AppConfig.Camera.GStreamer.Command
	if command == "" {
		return nil, nil, nil, fmt.Errorf("Command not configured in camera.gstreamer.command")
	}

	fmt.Printf("🚀 Starting command: %s\n", command)

	// 统一使用 shell 执行命令
	cmd := exec.Command("/bin/sh", "-c", command)

	// 创建stdin管道
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to create stdin pipe: %v", err)
	}

	// 获取stdout管道
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, nil, nil, fmt.Errorf("failed to create stdout pipe: %v", err)
	}

	// stderr输出到系统stderr，以便调试
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, nil, nil, fmt.Errorf("failed to start C program: %v", err)
	}

	fmt.Printf("🎬 C program started with PID: %d\n", cmd.Process.Pid)

	return cmd, stdin, stdout, nil
}

func startVideoProcessingLoop(videoTrack *webrtc.TrackLocalStaticSample) error {
	for videoTrack == nil {
		time.Sleep(100 * time.Millisecond)
	}

	buffer := make([]byte, 1024*1024)

	fmt.Printf("🚀 Starting video processing loop with stdout input\n")

	// 创建C程序并设置管道
	var stdout io.ReadCloser
	var err error
	cmd, stdinPipe, stdout, err = createCProgramAndSetupPipes()
	if err != nil {
		return fmt.Errorf("failed to create C program and setup pipes: %v", err)
	}
	defer stdout.Close()
	defer cmd.Process.Kill()

	for {
		select {
		case <-ProcessingDone:
			fmt.Println("stop video processing loop")
			// 检查 cmd 是否为 nil，避免空指针解引用
			if cmd != nil && cmd.Process != nil {
				cmd.Process.Kill()
			}
			return nil
		default:
		}

		// 从stdout读取H.264数据
		n, err := stdout.Read(buffer)
		if err != nil {
			if errors.Is(err, io.EOF) {
				fmt.Println("🔚 C program ended (EOF)")
				return fmt.Errorf("C program ended")
			} else if errors.Is(err, io.ErrClosedPipe) {
				fmt.Println("⚠️ Pipe closed")
				return fmt.Errorf("Pipe closed")
			}
			fmt.Printf("❌ Failed to read from stdout: %v\n", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}

		if n > 0 {
			// 获取全局的FPS配置
			var frameDuration time.Duration
			if AppConfig.Camera.GStreamer.FPS > 0 {
				frameDuration = time.Second / time.Duration(AppConfig.Camera.GStreamer.FPS)
			} else {
				frameDuration = time.Millisecond * 33 // 默认30fps
			}

			// 检查 videoTrack 是否仍然有效
			if videoTrack == nil {
				fmt.Println("⚠️ Video track is nil, stopping video processing")
				return nil
			}

			// 发送H.264数据到WebRTC track
			if err := videoTrack.WriteSample(media.Sample{Data: buffer[:n], Duration: frameDuration}); err != nil {
				if errors.Is(err, io.ErrClosedPipe) {
					fmt.Println("⚠️ PeerConnection has been closed")
					return fmt.Errorf("PeerConnection closed")
				}
				fmt.Printf("❌ Failed to write H.264 data to WebRTC track: %v\n", err)
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
}

func startAudioGStreamerAndStream(audioTrack *webrtc.TrackLocalStaticSample) error {
	fmt.Println("🎵 Starting audio GStreamer...")

	// 验证音频命令不为空
	// Validate audio command is not empty
	if AppConfig.Audio.GStreamer.Command == "" {
		return fmt.Errorf("Audio GStreamer command not configured")
	}

	fmt.Printf("Audio GStreamer command: %s\n", AppConfig.Audio.GStreamer.Command)

	// 使用 shell 执行命令字符串
	// Use shell to execute command string
	cmd := exec.Command("/bin/sh", "-c", AppConfig.Audio.GStreamer.Command)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("gstreamer audio stdout error: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start gstreamer audio: %w", err)
	}

	buf := make([]byte, 1024)
	fmt.Println("🎵 Starting to read audio samples from GStreamer...")

	for {
		select {
		case <-ProcessingDone:
			fmt.Println("stop audio processing loop")
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
			return nil
		default:
			n, err := stdout.Read(buf)
			if errors.Is(err, io.EOF) {
				fmt.Println("🔚 Audio GStreamer ended (EOF)")
				if err := cmd.Wait(); err != nil {
					return fmt.Errorf("gstreamer audio wait error: %w", err)
				}
				return nil
			} else if err != nil {
				if cmd.Process != nil {
					cmd.Process.Kill()
				}
				return fmt.Errorf("gstreamer audio stdout read error: %w", err)
			}

			// 使用配置的音频采样间隔
			sampleDuration := time.Duration(AppConfig.Audio.GStreamer.SampleInterval) * time.Millisecond
			if err := audioTrack.WriteSample(media.Sample{
				Data:     buf[:n],
				Duration: sampleDuration,
			}); err != nil {
				if errors.Is(err, io.ErrClosedPipe) {
					fmt.Println("🔇 Audio track closed, stopping audio streaming")
					return nil
				}
				return fmt.Errorf("write audio sample error: %w", err)
			}
		}
	}
}

// printBandwidthStats 定期打印 GCC 带宽估计信息
func printBandwidthStats() {
	// 等待确保带宽估计器已经初始化
	for bandwidthEstimator == nil {
		time.Sleep(100 * time.Millisecond)
	}

	ticker := time.NewTicker(1 * time.Second) // 每秒打印一次
	defer ticker.Stop()

	for range ticker.C {
		if bandwidthEstimator != nil {
			targetBitrate := bandwidthEstimator.GetTargetBitrate()
			targetBitrateKbps := float64(targetBitrate) / 1000.0

			// // 获取详细的统计信息
			// stats := bandwidthEstimator.GetStats()

			// // 打印网络状况信息
			// fmt.Printf("[GCC Stats] Target Bitrate: %.2f kbps (%.2f Mbps)\n",
			// 	targetBitrateKbps, targetBitrateKbps/1000.0)

			// // 打印详细的统计数据
			// if stats != nil {
			// 	// 基于丢包的统计
			// 	if lossBitrate, ok := stats["lossTargetBitrate"].(int); ok {
			// 		fmt.Printf("[GCC Stats] Loss-based Target: %d kbps\n", lossBitrate/1000)
			// 	}
			// 	if avgLoss, ok := stats["averageLoss"].(float64); ok {
			// 		fmt.Printf("[GCC Stats] Average Loss: %.2f%%\n", avgLoss*100)
			// 	}

			// 	// 基于延迟的统计
			// 	if delayBitrate, ok := stats["delayTargetBitrate"].(int); ok {
			// 		fmt.Printf("[GCC Stats] Delay-based Target: %d kbps\n", delayBitrate/1000)
			// 	}
			// 	if delayMs, ok := stats["delayMeasurement"].(float64); ok {
			// 		fmt.Printf("[GCC Stats] Delay Measurement: %.2f ms\n", delayMs)
			// 	}
			// 	if delayEstimate, ok := stats["delayEstimate"].(float64); ok {
			// 		fmt.Printf("[GCC Stats] Delay Estimate: %.2f ms\n", delayEstimate)
			// 	}
			// 	if delayThreshold, ok := stats["delayThreshold"].(float64); ok {
			// 		fmt.Printf("[GCC Stats] Delay Threshold: %.2f ms\n", delayThreshold)
			// 	}

			// 	// 状态信息
			// 	if usage, ok := stats["usage"].(string); ok {
			// 		fmt.Printf("[GCC Stats] Bandwidth Usage: %s\n", usage)
			// 	}
			// 	if state, ok := stats["state"].(string); ok {
			// 		fmt.Printf("[GCC Stats] Delay Control State: %s\n", state)
			// 	}
			// }

			// 设置C程序的码率，基于GCC目标码率
			if stdinPipe != nil {
				// 使用配置中的编码码率比例，默认为0.8
				ratio := AppConfig.WebRTC.GCC.EncoderBitrateRatio
				if ratio <= 0 {
					ratio = 0.8 // 如果配置无效，使用默认值
				}
				encoderBitrate := int(targetBitrateKbps * ratio)
				encoderBitrate = max(encoderBitrate, 250)
				// 发送B:格式的码率命令
				bitrateCmd := fmt.Sprintf("B:%d\n", encoderBitrate)
				fmt.Printf("[GCC Stats] set brite %d\n", encoderBitrate)
				_, err := stdinPipe.Write([]byte(bitrateCmd))
				if err != nil {
					fmt.Printf("[GCC Stats] ❌ Failed to send bitrate command: %v\n", err)
				}
			}
		}
	}
}
func stopMedia() {

	// 关闭通道，所有监听的协程都会收到退出信号
	if ProcessingDone != nil && ProcessingActive {
		close(ProcessingDone)
		ProcessingActive = false
		fmt.Println("📤 Closed ProcessingDone channel, all loops will exit")
	} else {
		fmt.Println("⚠️ ProcessingDone is nil, no processing loops to stop")
	}

	// 清理进程和管道
	if cmd != nil && cmd.Process != nil {
		cmd.Process.Kill()
		cmd = nil
	}
	if stdinPipe != nil {
		stdinPipe.Close()
		stdinPipe = nil
	}
}

// CleanupAllResources 清理所有WebRTC相关资源
// CleanupAllResources cleans up all WebRTC related resources
func CleanupAllResources() {
	fmt.Println("🧹 Starting cleanup of all WebRTC resources...")

	// 1. 停止GStreamer进程和协程
	// 1. Stop GStreamer processes and goroutines
	stopMedia()

	// 2. 关闭数据通道
	// 2. Close data channel
	if dataChannelIO != nil {
		dataChannelIO.Close()
		dataChannelIO = nil
	}

	// 3. 停止数据通道处理协程
	// 3. Stop data channel processing goroutines
	if dataChannelDone != nil {
		select {
		case dataChannelDone <- true:
		default:
		}
		dataChannelDone = nil
	}

	// 4. 关闭PeerConnection
	// 4. Close PeerConnection
	if peerConnection != nil {
		// 关闭PeerConnection
		// Close PeerConnection
		if err := peerConnection.Close(); err != nil {
			fmt.Printf("❌ Failed to close PeerConnection: %v\n", err)
		} else {
			fmt.Println("✅ PeerConnection closed successfully")
		}
		peerConnection = nil
	}

	// 5. 停止UDS
	// 5. Stop UDS
	StopUDS()

	// 6. 重置状态变量
	// 6. Reset state variables
	bandwidthEstimator = nil

	fmt.Printf("✅ All WebRTC resources have been cleaned up, camera reset to default: %d\n", activeCamera)
}
