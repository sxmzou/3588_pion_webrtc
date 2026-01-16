// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package report

import (
	"sync"
	"time"

	"github.com/pion/interceptor/internal/ntp"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// senderStream 表示一个 RTP 发送流的状态
// 它跟踪发送的数据包数量、字节数和时间戳等信息，用于生成发送者报告
type senderStream struct {
	ssrc      uint32    // 媒体流的 SSRC（同步源标识符）
	clockRate float64   // 时钟频率（Hz）
	m         sync.Mutex // 互斥锁，保护共享状态

	useLatestPacket bool // 是否使用最新数据包的时间戳

	// 来自 RTP 数据包的数据
	lastRTPTimeRTP  uint32    // 最后一个数据包的 RTP 时间戳
	lastRTPTimeTime time.Time // 最后一个数据包的发送时间
	lastRTPSN       uint16    // 最后一个数据包的序列号
	packetCount     uint32    // 总发送数据包数
	octetCount      uint32    // 总发送字节数
}

// newSenderStream 创建一个新的发送者流实例
func newSenderStream(ssrc uint32, clockRate uint32, useLatestPacket bool) *senderStream {
	return &senderStream{
		ssrc:            ssrc,
		clockRate:       float64(clockRate),
		useLatestPacket: useLatestPacket,
	}
}

// processRTP 处理发送的 RTP 数据包，更新发送统计信息
func (stream *senderStream) processRTP(now time.Time, header *rtp.Header, payload []byte) {
	stream.m.Lock()
	defer stream.m.Unlock()

	diff := header.SequenceNumber - stream.lastRTPSN
	if stream.useLatestPacket || stream.packetCount == 0 || (diff > 0 && diff < (1<<15)) {
		// 被要求考虑每个数据包，或者是第一个数据包，或者是按顺序的数据包
		stream.lastRTPSN = header.SequenceNumber
		// 仅在帧的第一个数据包上更新，确保发送者报告不会受到
		// 推送可能跨越多个数据包的大帧的处理延迟的影响
		if header.Timestamp != stream.lastRTPTimeRTP {
			stream.lastRTPTimeRTP = header.Timestamp
			stream.lastRTPTimeTime = now
		}
	}

	// 更新数据包和字节计数
	stream.packetCount++
	stream.octetCount += uint32(len(payload)) //nolint:gosec // G115
}

// generateReport 生成发送者报告，包含发送质量统计信息
func (stream *senderStream) generateReport(now time.Time) *rtcp.SenderReport {
	stream.m.Lock()
	defer stream.m.Unlock()

	return &rtcp.SenderReport{
		SSRC:        stream.ssrc,
		NTPTime:     ntp.ToNTP(now), // 当前时间的 NTP 时间戳
		// 计算当前 RTP 时间戳：基于最后的数据包时间戳加上经过的时间
		RTPTime:     stream.lastRTPTimeRTP + uint32(now.Sub(stream.lastRTPTimeTime).Seconds()*stream.clockRate),
		PacketCount: stream.packetCount, // 总发送数据包数
		OctetCount:  stream.octetCount,  // 总发送字节数
	}
}
