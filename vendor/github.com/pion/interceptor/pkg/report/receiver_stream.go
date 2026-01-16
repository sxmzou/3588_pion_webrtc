// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package report

import (
	"math/rand"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

const (
	// packetsPerHistoryEntry 表示接收者流中 `packets` 切片的每个条目中的位数
	// 因为我们使用 uint64，所以每个条目可以跟踪 64 个数据包
	packetsPerHistoryEntry = 64
)

// receiverStream 表示一个 RTP 接收流的状态
// 它跟踪数据包接收情况、延迟抖动、丢包率等信息，用于生成接收者报告
type receiverStream struct {
	ssrc         uint32    // 媒体流的 SSRC（同步源标识符）
	receiverSSRC uint32    // 接收者的 SSRC
	clockRate    float64   // 时钟频率（Hz）

	m                    sync.Mutex  // 互斥锁，保护共享状态
	size                 uint16      // 历史记录大小
	packets              []uint64    // 数据包接收历史，使用位图记录
	started              bool        // 是否已开始接收数据包
	seqnumCycles         uint16      // 序列号回绕计数
	lastSeqnum           uint16      // 最后接收到的序列号
	lastReportSeqnum     uint16      // 上次报告时的序列号
	lastRTPTimeRTP       uint32      // 最后一个数据包的 RTP 时间戳
	lastRTPTimeTime      time.Time   // 最后一个数据包的接收时间
	jitter               float64     // 延迟抖动（以时间单位为单位）
	lastSenderReport     uint32      // 最后接收到的发送者报告时间戳
	lastSenderReportTime time.Time   // 最后接收发送者报告的时间
	totalLost            uint32      // 总丢失数据包数
}

// newReceiverStream 创建一个新的接收者流实例
func newReceiverStream(ssrc uint32, clockRate uint32) *receiverStream {
	receiverSSRC := rand.Uint32() // #nosec

	return &receiverStream{
		ssrc:         ssrc,
		receiverSSRC: receiverSSRC,
		clockRate:    float64(clockRate),
		size:         128,               // 历史记录大小，可存储 128 * 64 = 8192 个数据包的历史
		packets:      make([]uint64, 128), // 初始化位图数组
	}
}

// processRTP 处理接收到的 RTP 数据包，更新接收统计信息
func (stream *receiverStream) processRTP(now time.Time, pktHeader *rtp.Header) {
	stream.m.Lock()
	defer stream.m.Unlock()

	//nolint:nestif
	if !stream.started { // 第一个数据包
		stream.started = true
		stream.setReceived(pktHeader.SequenceNumber)
		stream.lastSeqnum = pktHeader.SequenceNumber
		stream.lastReportSeqnum = pktHeader.SequenceNumber - 1
		stream.lastRTPTimeRTP = pktHeader.Timestamp
		stream.lastRTPTimeTime = now
	} else { // 后续数据包
		stream.setReceived(pktHeader.SequenceNumber)

		diff := pktHeader.SequenceNumber - stream.lastSeqnum
		if diff > 0 && diff < (1<<15) {
			// 处理序列号回绕
			if pktHeader.SequenceNumber < stream.lastSeqnum {
				stream.seqnumCycles++
			}

			// 将丢失的数据包标记为未接收
			for i := stream.lastSeqnum + 1; i != pktHeader.SequenceNumber; i++ {
				stream.delReceived(i)
			}

			stream.lastSeqnum = pktHeader.SequenceNumber
		}

		// 计算延迟抖动
		// 参考: https://tools.ietf.org/html/rfc3550#page-39
		D := now.Sub(stream.lastRTPTimeTime).Seconds()*stream.clockRate -
			(float64(pktHeader.Timestamp) - float64(stream.lastRTPTimeRTP))
		if D < 0 {
			D = -D
		}
		// 使用指数加权移动平均更新抖动值
		stream.jitter += (D - stream.jitter) / 16
		stream.lastRTPTimeRTP = pktHeader.Timestamp
		stream.lastRTPTimeTime = now
	}
}

// setReceived 在位图中标记指定序列号的数据包为已接收
func (stream *receiverStream) setReceived(seq uint16) {
	pos := seq % (stream.size * packetsPerHistoryEntry)
	stream.packets[pos/packetsPerHistoryEntry] |= 1 << (pos % packetsPerHistoryEntry)
}

// delReceived 在位图中标记指定序列号的数据包为未接收（丢失）
func (stream *receiverStream) delReceived(seq uint16) {
	pos := seq % (stream.size * packetsPerHistoryEntry)
	stream.packets[pos/packetsPerHistoryEntry] &^= 1 << (pos % packetsPerHistoryEntry)
}

// getReceived 检查指定序列号的数据包是否已被接收
func (stream *receiverStream) getReceived(seq uint16) bool {
	pos := seq % (stream.size * packetsPerHistoryEntry)

	return (stream.packets[pos/packetsPerHistoryEntry] & (1 << (pos % packetsPerHistoryEntry))) != 0
}

// processSenderReport 处理接收到的发送者报告
func (stream *receiverStream) processSenderReport(now time.Time, sr *rtcp.SenderReport) {
	stream.m.Lock()
	defer stream.m.Unlock()

	// 保存 NTP 时间戳的高 32 位（用于计算往返延迟）
	stream.lastSenderReport = uint32(sr.NTPTime >> 16) //nolint:gosec // G115
	stream.lastSenderReportTime = now
}

// generateReport 生成接收者报告，包含接收质量统计信息
func (stream *receiverStream) generateReport(now time.Time) *rtcp.ReceiverReport {
	stream.m.Lock()
	defer stream.m.Unlock()

	// 计算自上次报告以来的总数据包数
	totalSinceReport := stream.lastSeqnum - stream.lastReportSeqnum

	// 计算自上次报告以来丢失的数据包数
	totalLostSinceReport := func() uint32 {
		if stream.lastSeqnum == stream.lastReportSeqnum {
			return 0
		}

		ret := uint32(0)
		for i := stream.lastReportSeqnum + 1; i != stream.lastSeqnum; i++ {
			if !stream.getReceived(i) {
				ret++
			}
		}

		return ret
	}()

	// 更新总丢失数
	stream.totalLost += totalLostSinceReport

	// 限制为 24 位（RTCP 规范要求）
	if totalLostSinceReport > 0xFFFFFF {
		totalLostSinceReport = 0xFFFFFF
	}
	if stream.totalLost > 0xFFFFFF {
		stream.totalLost = 0xFFFFFF
	}

	// 创建接收者报告
	receiverReport := &rtcp.ReceiverReport{
		SSRC: stream.receiverSSRC,
		Reports: []rtcp.ReceptionReport{
			{
				SSRC:               stream.ssrc,
				// 最高序列号（包括回绕）
				LastSequenceNumber: uint32(stream.seqnumCycles)<<16 | uint32(stream.lastSeqnum),
				LastSenderReport:   stream.lastSenderReport,
				// 丢包率（以 1/256 为单位）
				FractionLost:       uint8(float64(totalLostSinceReport*256) / float64(totalSinceReport)),
				TotalLost:          stream.totalLost,
				// 自最后发送者报告以来的延迟（以 1/65536 秒为单位）
				Delay: func() uint32 {
					if stream.lastSenderReportTime.IsZero() {
						return 0
					}

					return uint32(now.Sub(stream.lastSenderReportTime).Seconds() * 65536)
				}(),
				// 延迟抖动（以时间单位为单位）
				Jitter: uint32(stream.jitter),
			},
		},
	}

	// 更新最后报告的序列号
	stream.lastReportSeqnum = stream.lastSeqnum

	return receiverReport
}
