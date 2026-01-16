// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package nack

import (
	"sync"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/internal/rtpbuffer"
	"github.com/pion/logging"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// ResponderInterceptorFactory 是 ResponderInterceptor 的工厂类
// 用于创建 NACK 响应器拦截器实例
type ResponderInterceptorFactory struct {
	opts []ResponderOption // 配置选项列表
}

// NewInterceptor 创建一个新的 NACK 响应器拦截器
// 参数 id 是拦截器的标识符（未使用）
func (r *ResponderInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	responderInterceptor := &ResponderInterceptor{
		streamsFilter: streamSupportNack, // 检查流是否支持 NACK 的函数
		size:          1024,              // RTP 包缓冲区大小
		log:           logging.NewDefaultLoggerFactory().NewLogger("nack_responder"),
		streams:       map[uint32]*localStream{}, // 按 SSRC 存储本地流
	}

	// 应用配置选项
	for _, opt := range r.opts {
		if err := opt(responderInterceptor); err != nil {
			return nil, err
		}
	}

	// 设置默认的包工厂（用于创建 RTP 包副本）
	if responderInterceptor.packetFactory == nil {
		responderInterceptor.packetFactory = rtpbuffer.NewPacketFactoryCopy()
	}

	// 验证 RTP 缓冲区大小是否有效
	if _, err := rtpbuffer.NewRTPBuffer(responderInterceptor.size); err != nil {
		return nil, err
	}

	return responderInterceptor, nil
}

// ResponderInterceptor 响应 NACK 反馈消息
// 当收到 NACK 请求时，会从缓冲区中查找并重传请求的包
type ResponderInterceptor struct {
	interceptor.NoOp
	streamsFilter func(info *interceptor.StreamInfo) bool // 流过滤器函数
	size          uint16                                  // RTP 包缓冲区大小
	log           logging.LeveledLogger                   // 日志记录器
	packetFactory rtpbuffer.PacketFactory                 // RTP 包工厂

	streams   map[uint32]*localStream // 按 SSRC 存储的本地流
	streamsMu sync.Mutex              // 保护 streams 的互斥锁

	// NACK 功能开关
	enabled   bool         // NACK 响应功能是否启用
	enabledMu sync.RWMutex // 保护 enabled 字段的读写锁
}

// localStream 表示一个本地发送流
// 维护 RTP 包缓冲区和写入器
type localStream struct {
	rtpBuffer      *rtpbuffer.RTPBuffer  // RTP 包缓冲区，用于缓存已发送的包
	rtpBufferMutex sync.RWMutex          // 保护 rtpBuffer 的读写锁
	rtpWriter      interceptor.RTPWriter // RTP 写入器，用于重传包
}

// NewResponderInterceptor returns a new ResponderInterceptorFactor.
func NewResponderInterceptor(opts ...ResponderOption) (*ResponderInterceptorFactory, error) {
	return &ResponderInterceptorFactory{opts}, nil
}

// BindRTCPReader 绑定 RTCP 读取器，允许修改传入的 RTCP 包
// 每个 PeerConnection 调用一次，返回的方法将在每个 RTCP 包批次时被调用
// 主要用于监听和处理传入的 NACK 消息
func (n *ResponderInterceptor) BindRTCPReader(reader interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		i, attr, err := reader.Read(b, a)
		if err != nil {
			return 0, nil, err
		}

		// 确保属性存在
		if attr == nil {
			attr = make(interceptor.Attributes)
		}
		// 从属性中获取 RTCP 包列表
		pkts, err := attr.GetRTCPPackets(b[:i])
		if err != nil {
			return 0, nil, err
		}
		// 遍历所有 RTCP 包，查找 NACK 消息
		for _, rtcpPacket := range pkts {
			nack, ok := rtcpPacket.(*rtcp.TransportLayerNack)
			if !ok {
				continue
			}

			// 异步处理 NACK 消息，重传请求的包
			go n.resendPackets(nack)
		}

		return i, attr, err
	})
}

// BindLocalStream 绑定本地流，允许修改传出的 RTP 包
// 每个本地流调用一次，返回的方法将在每个 RTP 包时被调用
// 主要用于缓存发送的 RTP 包，以便响应 NACK 请求时重传
func (n *ResponderInterceptor) BindLocalStream(
	info *interceptor.StreamInfo, writer interceptor.RTPWriter,
) interceptor.RTPWriter {
	// 检查流是否支持 NACK
	if !n.streamsFilter(info) {
		return writer
	}

	// 创建 RTP 包缓冲区（错误已在 NewGeneratorInterceptor 中检查）
	rtpBuffer, _ := rtpbuffer.NewRTPBuffer(n.size)
	stream := &localStream{
		rtpBuffer: rtpBuffer,
		rtpWriter: writer,
	}
	// 将新创建的流添加到流映射中
	n.streamsMu.Lock()
	n.streams[info.SSRC] = stream
	n.streamsMu.Unlock()

	// 返回一个新的 RTP 写入器函数，用于处理传出的 RTP 包
	return interceptor.RTPWriterFunc(
		func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
			// 如果这个包不属于主 SSRC，不添加到缓冲区（如 RTX 重传包）
			if header.SSRC != info.SSRC {
				return writer.Write(header, payload, attributes)
			}

			// 创建 RTP 包的副本，用于后续重传
			pkt, err := n.packetFactory.NewPacket(header, payload, info.SSRCRetransmission, info.PayloadTypeRetransmission)
			if err != nil {
				return 0, err
			}
			// 将包添加到缓冲区，以便后续重传
			stream.rtpBufferMutex.Lock()
			defer stream.rtpBufferMutex.Unlock()

			rtpBuffer.Add(pkt)

			// 发送原始包
			return writer.Write(header, payload, attributes)
		},
	)
}

// UnbindLocalStream 当流被移除时调用
// 用于清理与该流相关的数据（如 RTP 包缓冲区）
func (n *ResponderInterceptor) UnbindLocalStream(info *interceptor.StreamInfo) {
	// 从流映射中删除该流，释放相关资源
	n.streamsMu.Lock()
	delete(n.streams, info.SSRC)
	n.streamsMu.Unlock()
}

// resendPackets 处理 NACK 消息，重传请求的包
// 根据 NACK 消息中的序列号列表，从缓冲区中查找对应的包并重新发送
func (n *ResponderInterceptor) resendPackets(nack *rtcp.TransportLayerNack) {
	// 查找对应的流
	n.streamsMu.Lock()
	stream, ok := n.streams[nack.MediaSSRC]
	n.streamsMu.Unlock()
	if !ok {
		return // 流不存在，忽略该 NACK
	}

	// 遍历 NACK 中所有请求重传的包
	for i := range nack.Nacks {
		// Range 方法会遍历该 NACK 对中的所有序列号
		nack.Nacks[i].Range(func(seq uint16) bool {
			// 加锁保护缓冲区访问
			stream.rtpBufferMutex.Lock()
			defer stream.rtpBufferMutex.Unlock()

			// 从缓冲区中查找请求的包
			if p := stream.rtpBuffer.Get(seq); p != nil {
				// 找到包，重传它
				if _, err := stream.rtpWriter.Write(p.Header(), p.Payload(), interceptor.Attributes{}); err != nil {
					n.log.Warnf("failed resending nacked packet: %+v", err)
				}
				// 释放包资源（某些包工厂可能需要引用计数）
				p.Release()
			}

			return true // 继续处理下一个序列号
		})
	}
}
