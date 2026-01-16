// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package flexfec

import (
	"errors"
	"sync"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

// streamState 保存单个流的状态信息
type streamState struct {
	mu             sync.Mutex        // 互斥锁，保护并发访问
	flexFecEncoder FlexEncoder       // FlexFEC 编码器
	packetBuffer   []rtp.Packet      // 媒体包缓冲区，用于收集一定数量的包后生成 FEC
}

// FecInterceptor 实现了 FlexFEC 前向纠错功能的拦截器
// 它拦截发出的 RTP 媒体数据包，并生成对应的 FEC 包
type FecInterceptor struct {
	interceptor.NoOp               // 继承 NoOp 拦截器，提供默认实现
	mu              sync.Mutex      // 互斥锁，保护 streams 映射的并发访问
	streams         map[uint32]*streamState // 流状态映射，key 是媒体流的 SSRC
	numMediaPackets uint32          // 生成 FEC 前需要收集的媒体包数量（默认 5）
	numFecPackets   uint32          // 每批媒体包生成的 FEC 包数量（默认 2）
	encoderFactory  EncoderFactory  // 编码器工厂，用于创建 FEC 编码器实例
}

// FecInterceptorFactory 创建新的 FecInterceptor 实例
type FecInterceptorFactory struct {
	opts []FecOption // 配置选项列表
}

// NewFecInterceptor 创建一个新的 FEC 拦截器工厂
// 接受可变数量的配置选项参数
func NewFecInterceptor(opts ...FecOption) (*FecInterceptorFactory, error) {
	return &FecInterceptorFactory{opts: opts}, nil
}

// NewInterceptor 构造一个新的 FecInterceptor 实例
// 参数 id 是拦截器的标识符，但在此实现中未使用
func (r *FecInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	// 创建拦截器实例并设置默认值
	interceptor := &FecInterceptor{
		streams:         make(map[uint32]*streamState), // 初始化流状态映射
		numMediaPackets: 5,  // 默认收集 5 个媒体包
		numFecPackets:   2,  // 默认生成 2 个 FEC 包
		encoderFactory:  FlexEncoder03Factory{}, // 默认使用 FlexFEC-03 编码器
	}

	// 应用用户提供的配置选项
	for _, opt := range r.opts {
		if err := opt(interceptor); err != nil {
			return nil, err
		}
	}

	return interceptor, nil
}

// UnbindLocalStream 移除特定 SSRC 的流状态
// 当流结束时调用此方法清理资源
func (r *FecInterceptor) UnbindLocalStream(info *interceptor.StreamInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// 从流映射中删除指定的 SSRC
	delete(r.streams, info.SSRC)
}

// BindLocalStream 允许修改发出的 RTP 数据包
// 此方法在每个本地流创建时调用一次，返回的方法将在每个 RTP 包发送时被调用
func (r *FecInterceptor) BindLocalStream(
	info *interceptor.StreamInfo, writer interceptor.RTPWriter,
) interceptor.RTPWriter {
	// 检查是否配置了 FEC 相关的参数，如果没有则直接返回原始 writer
	if info.PayloadTypeForwardErrorCorrection == 0 || info.SSRCForwardErrorCorrection == 0 {
		return writer
	}

	mediaSSRC := info.SSRC // 获取媒体流的 SSRC

	// 创建新的流状态
	r.mu.Lock()
	stream := &streamState{
		// Chromium 支持 flexfec-03 版本的草案，这是我们默认配置的版本
		// 虽然我们也应该支持配置最新的版本（flexfec-20）
		flexFecEncoder: r.encoderFactory.NewEncoder(info.PayloadTypeForwardErrorCorrection, info.SSRCForwardErrorCorrection),
		packetBuffer:   make([]rtp.Packet, 0), // 初始化空的媒体包缓冲区
	}
	r.streams[mediaSSRC] = stream // 将新流状态添加到映射中
	r.mu.Unlock()

	// 返回一个包装的 RTPWriter，它会拦截每个发出的包
	return interceptor.RTPWriterFunc(
		func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
			// 忽略非媒体包（SSRC 不匹配的包）
			if header.SSRC != mediaSSRC {
				return writer.Write(header, payload, attributes)
			}

			var fecPackets []rtp.Packet
			stream.mu.Lock()
			// 将媒体包添加到缓冲区
			stream.packetBuffer = append(stream.packetBuffer, rtp.Packet{
				Header:  *header,
				Payload: payload,
			})

			// 检查是否收集了足够数量的媒体包来生成 FEC
			if len(stream.packetBuffer) == int(r.numMediaPackets) {
				// 生成 FEC 包
				fecPackets = stream.flexFecEncoder.EncodeFec(stream.packetBuffer, r.numFecPackets)
				// 发送完对应的 FEC 包后，重置包缓冲区
				stream.packetBuffer = nil
			}
			stream.mu.Unlock()

			var errs []error
			// 发送原始媒体包
			result, err := writer.Write(header, payload, attributes)
			if err != nil {
				errs = append(errs, err)
			}

			// 发送所有生成的 FEC 包
			for _, packet := range fecPackets {
				header := packet.Header

				_, err = writer.Write(&header, packet.Payload, attributes)
				if err != nil {
					errs = append(errs, err)
				}
			}

			// 返回写入的字节数和可能的错误
			return result, errors.Join(errs...)
		},
	)
}
