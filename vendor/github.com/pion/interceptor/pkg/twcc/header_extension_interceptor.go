// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package twcc

import (
	"errors"
	"sync/atomic"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

var errHeaderIsNil = errors.New("header is nil")

// HeaderExtensionInterceptorFactory 是 HeaderExtensionInterceptor 的工厂
type HeaderExtensionInterceptorFactory struct{}

// NewInterceptor 构造一个新的 HeaderExtensionInterceptor
func (h *HeaderExtensionInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	return &HeaderExtensionInterceptor{}, nil
}

// NewHeaderExtensionInterceptor 返回一个 HeaderExtensionInterceptorFactory
func NewHeaderExtensionInterceptor() (*HeaderExtensionInterceptorFactory, error) {
	return &HeaderExtensionInterceptorFactory{}, nil
}

// HeaderExtensionInterceptor 为每个 RTP 数据包添加传输级序列号作为头部扩展
// 这是 TWCC（传输级拥塞控制）的发送端组件
type HeaderExtensionInterceptor struct {
	interceptor.NoOp
	nextSequenceNr uint32 // 下一个要使用的序列号（使用原子操作保证线程安全）
}

// transportCCURI 是传输级拥塞控制扩展的 URI
const transportCCURI = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"

// BindLocalStream 返回一个写入器，为每个发出的数据包添加带有递增序列号的
// rtp.TransportCCExtension 头部
func (h *HeaderExtensionInterceptor) BindLocalStream(
	info *interceptor.StreamInfo,   // 流信息，包含 RTP 头部扩展配置
	writer interceptor.RTPWriter,   // 底层的 RTP 写入器
) interceptor.RTPWriter {
	var hdrExtID uint8
	// 查找传输级拥塞控制的头部扩展 ID
	for _, e := range info.RTPHeaderExtensions {
		if e.URI == transportCCURI {
			hdrExtID = uint8(e.ID) //nolint:gosec // G115
			break
		}
	}
	// 如果 ID 为 0，则不添加头部扩展，因为 0 是无效的扩展 ID
	if hdrExtID == 0 {
		return writer
	}

	// 返回一个包装的 RTPWriter，它会为每个包添加 TWCC 扩展
	return interceptor.RTPWriterFunc(
		func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
			// 原子地获取下一个序列号，确保线程安全
			sequenceNumber := atomic.AddUint32(&h.nextSequenceNr, 1) - 1
			//nolint:gosec // G115

			// 创建并序列化传输级拥塞控制扩展
			tcc, err := (&rtp.TransportCCExtension{TransportSequence: uint16(sequenceNumber)}).Marshal()
			if err != nil {
				return 0, err
			}

			// 检查头部是否有效
			if header == nil {
				return 0, errHeaderIsNil
			}

			// 将 TWCC 扩展添加到 RTP 头部
			err = header.SetExtension(hdrExtID, tcc)
			if err != nil {
				return 0, err
			}

			// 写入修改后的数据包
			return writer.Write(header, payload, attributes)
		},
	)
}
