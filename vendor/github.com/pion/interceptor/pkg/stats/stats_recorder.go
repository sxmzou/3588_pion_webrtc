// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package stats

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/internal/ntp"
	"github.com/pion/interceptor/internal/sequencenumber"
	"github.com/pion/logging"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// Stats 包含 RTP 流的所有可用统计信息
type Stats struct {
	InboundRTPStreamStats        // 入站 RTP 流统计（本地接收的流）
	OutboundRTPStreamStats       // 出站 RTP 流统计（本地发送的流）
	RemoteInboundRTPStreamStats  // 远程入站 RTP 流统计（远程接收的流）
	RemoteOutboundRTPStreamStats // 远程出站 RTP 流统计（远程发送的流）
}

// internalStats 包含内部统计信息，用于中间计算
type internalStats struct {
	// 入站序列号相关
	inboundSequencerNumber           sequencenumber.Unwrapper // 序列号解包装器，处理回绕
	inboundSequenceNumberInitialized bool                     // 是否已初始化入站序列号
	inboundFirstSequenceNumber       int64                    // 第一个入站序列号
	inboundHighestSequenceNumber     int64                    // 最高的入站序列号

	// 抖动计算相关
	inboundLastArrivalInitialized bool      // 是否已初始化到达时间
	inboundLastArrival            time.Time // 上次到达时间
	inboundLastArrivalRTP         uint32    // 上次到达时的 RTP 时间戳
	inboundLastTransit            int       // 上次传输时间差

	// 远程入站序列号相关
	remoteInboundFirstSequenceNumberInitialized bool // 是否已初始化远程入站序列号
	remoteInboundFirstSequenceNumber            int64 // 远程入站流的第一个序列号

	// 发送者报告时间戳列表，用于往返时间计算
	lastSenderReports []uint64

	// 接收者参考时间报告块列表，用于往返时间计算
	lastReceiverReferenceTimes []uint64

	// 嵌入的统计信息结构
	InboundRTPStreamStats
	OutboundRTPStreamStats
	RemoteInboundRTPStreamStats
	RemoteOutboundRTPStreamStats
}

// incomingRTP 表示传入的 RTP 数据包
type incomingRTP struct {
	ts         time.Time             // 接收时间戳
	header     rtp.Header            // RTP 头部
	payloadLen int                   // 载荷长度
	attr       interceptor.Attributes // 属性信息
}

// incomingRTCP 表示传入的 RTCP 数据包
type incomingRTCP struct {
	ts   time.Time             // 接收时间戳
	pkts []rtcp.Packet         // RTCP 包列表
	attr interceptor.Attributes // 属性信息
}

// outgoingRTP 表示传出的 RTP 数据包
type outgoingRTP struct {
	ts         time.Time             // 发送时间戳
	header     rtp.Header            // RTP 头部
	payloadLen int                   // 载荷长度
	attr       interceptor.Attributes // 属性信息
}

// outgoingRTCP 表示传出的 RTCP 数据包
type outgoingRTCP struct {
	ts   time.Time             // 发送时间戳
	pkts []rtcp.Packet         // RTCP 包列表
	attr interceptor.Attributes // 属性信息
}

// recorder 是统计记录器的实现
type recorder struct {
	logger logging.LeveledLogger // 日志记录器

	ssrc      uint32    // 流的 SSRC
	clockRate float64   // 时钟频率（Hz）

	maxLastSenderReports          int // 保存的最近发送者报告的最大数量
	maxLastReceiverReferenceTimes int // 保存的最近接收者参考时间的最大数量

	latestStats *internalStats // 最新的统计信息
	ms          *sync.Mutex   // 保护 latestStats 的互斥锁
	running     uint32        // 是否正在运行的标志（原子操作）
}

// newRecorder 创建一个新的统计记录器
func newRecorder(ssrc uint32, clockRate float64) *recorder {
	return &recorder{
		logger:                        logging.NewDefaultLoggerFactory().NewLogger("stats_recorder"),
		ssrc:                          ssrc,
		clockRate:                     clockRate,
		maxLastSenderReports:          5,  // 保存最近 5 个发送者报告
		maxLastReceiverReferenceTimes: 5,  // 保存最近 5 个接收者参考时间
		latestStats:                   &internalStats{},
		ms:                            &sync.Mutex{},
	}
}

// Stop 停止记录器
func (r *recorder) Stop() {
	atomic.StoreUint32(&r.running, 0)
}

// GetStats 返回当前的统计信息
func (r *recorder) GetStats() Stats {
	r.ms.Lock()
	defer r.ms.Unlock()

	return Stats{
		InboundRTPStreamStats:        r.latestStats.InboundRTPStreamStats,
		OutboundRTPStreamStats:       r.latestStats.OutboundRTPStreamStats,
		RemoteInboundRTPStreamStats:  r.latestStats.RemoteInboundRTPStreamStats,
		RemoteOutboundRTPStreamStats: r.latestStats.RemoteOutboundRTPStreamStats,
	}
}

// recordIncomingRTP 记录传入的 RTP 数据包的统计信息
func (r *recorder) recordIncomingRTP(latestStats internalStats, incoming *incomingRTP) internalStats {
	if incoming.header.SSRC != r.ssrc {
		return latestStats
	}

	// 解包装序列号，处理回绕
	sequenceNumber := latestStats.inboundSequencerNumber.Unwrap(incoming.header.SequenceNumber)
	if !latestStats.inboundSequenceNumberInitialized {
		latestStats.inboundFirstSequenceNumber = sequenceNumber
		latestStats.inboundSequenceNumberInitialized = true
	}
	if sequenceNumber > latestStats.inboundHighestSequenceNumber {
		latestStats.inboundHighestSequenceNumber = sequenceNumber
	}

	// 更新接收包数和丢包数
	latestStats.InboundRTPStreamStats.PacketsReceived++
	expectedPackets := latestStats.inboundHighestSequenceNumber - latestStats.inboundFirstSequenceNumber + 1
	//nolint:gosec // G115
	latestStats.InboundRTPStreamStats.PacketsLost = expectedPackets -
		int64(latestStats.InboundRTPStreamStats.PacketsReceived)

	// 计算抖动（基于 RFC 3550 附录 A.8）
	if !latestStats.inboundLastArrivalInitialized {
		// 第一个包
		latestStats.inboundLastArrival = incoming.ts
		latestStats.inboundLastArrivalRTP = incoming.header.Timestamp
		latestStats.inboundLastArrivalInitialized = true
	} else {
		// 计算相对传输时间
		rtpUnitsSinceLastArrival := incoming.ts.Sub(latestStats.inboundLastArrival).Seconds() * r.clockRate
		arrival := latestStats.inboundLastArrivalRTP + uint32(rtpUnitsSinceLastArrival)
		transit := int(arrival) - int(incoming.header.Timestamp)
		d := transit - latestStats.inboundLastTransit
		if d < 0 {
			d = -d
		}
		// 使用指数加权移动平均更新抖动
		dSec := float64(d) / r.clockRate
		latestStats.inboundLastTransit = transit
		latestStats.InboundRTPStreamStats.Jitter += (1.0 / 16.0) * (dSec - latestStats.InboundRTPStreamStats.Jitter)
		latestStats.inboundLastArrival = incoming.ts
		latestStats.inboundLastArrivalRTP = incoming.header.Timestamp
	}

	// 更新接收时间戳和字节数统计
	latestStats.LastPacketReceivedTimestamp = incoming.ts
	latestStats.HeaderBytesReceived += uint64(incoming.header.MarshalSize())                 //nolint:gosec // G115
	latestStats.BytesReceived += uint64(incoming.header.MarshalSize() + incoming.payloadLen) //nolint:gosec // G115

	return latestStats
}

// recordOutgoingRTCP 记录传出的 RTCP 数据包的统计信息
//nolint:cyclop
func (r *recorder) recordOutgoingRTCP(latestStats internalStats, v *outgoingRTCP) internalStats {
	for _, pkt := range v.pkts {
		// 对大多数情况执行 SSRC 检查，但不是所有情况
		// 原因是 ReceiverReferenceTimeReportBlocks 没有目标 SSRC，但仍需要记录
		switch rtcpPkt := pkt.(type) {
		case *rtcp.FullIntraRequest:
			if !contains(pkt.DestinationSSRC(), r.ssrc) {
				r.logger.Debugf("skipping outgoing RTCP pkt: %v", pkt)

				continue
			}
			latestStats.InboundRTPStreamStats.FIRCount++
		case *rtcp.PictureLossIndication:
			if !contains(pkt.DestinationSSRC(), r.ssrc) {
				r.logger.Debugf("skipping outgoing RTCP pkt: %v", pkt)

				continue
			}
			latestStats.InboundRTPStreamStats.PLICount++
		case *rtcp.TransportLayerNack:
			if !contains(pkt.DestinationSSRC(), r.ssrc) {
				r.logger.Debugf("skipping outgoing RTCP pkt: %v", pkt)

				continue
			}
			latestStats.InboundRTPStreamStats.NACKCount++
		case *rtcp.SenderReport:
			if !contains(pkt.DestinationSSRC(), r.ssrc) {
				r.logger.Debugf("skipping outgoing RTCP pkt: %v", pkt)

				continue
			}
			latestStats.lastSenderReports = append(latestStats.lastSenderReports, rtcpPkt.NTPTime)
			if len(latestStats.lastSenderReports) > r.maxLastSenderReports {
				latestStats.lastSenderReports = latestStats.lastSenderReports[len(
					latestStats.lastSenderReports,
				)-r.maxLastSenderReports:]
			}
		case *rtcp.ExtendedReport:
			for _, block := range rtcpPkt.Reports {
				if xr, ok := block.(*rtcp.ReceiverReferenceTimeReportBlock); ok {
					latestStats.lastReceiverReferenceTimes = append(latestStats.lastReceiverReferenceTimes, xr.NTPTimestamp)
					if len(latestStats.lastReceiverReferenceTimes) > r.maxLastReceiverReferenceTimes {
						latestStats.lastReceiverReferenceTimes = latestStats.lastReceiverReferenceTimes[len(
							latestStats.lastReceiverReferenceTimes,
						)-r.maxLastReceiverReferenceTimes:]
					}
				}
			}
		}
	}

	return latestStats
}

// recordOutgoingRTP 记录传出的 RTP 数据包的统计信息
func (r *recorder) recordOutgoingRTP(latestStats internalStats, v *outgoingRTP) internalStats {
	if v.header.SSRC != r.ssrc {
		return latestStats
	}

	// 更新发送包数和字节数统计
	headerSize := v.header.MarshalSize()
	latestStats.OutboundRTPStreamStats.PacketsSent++
	latestStats.OutboundRTPStreamStats.BytesSent += uint64(headerSize + v.payloadLen) //nolint:gosec // G115
	latestStats.HeaderBytesSent += uint64(headerSize)                                 //nolint:gosec // G115

	// 记录第一个序列号（用于远程统计）
	if !latestStats.remoteInboundFirstSequenceNumberInitialized {
		latestStats.remoteInboundFirstSequenceNumber = int64(v.header.SequenceNumber)
		latestStats.remoteInboundFirstSequenceNumberInitialized = true
	}

	return latestStats
}

// recordIncomingRR 记录接收到的接收者报告
func (r *recorder) recordIncomingRR(latestStats internalStats, pkt *rtcp.ReceiverReport, ts time.Time) internalStats {
	for _, report := range pkt.Reports {
		// 计算远程端的接收包数
		if latestStats.remoteInboundFirstSequenceNumberInitialized {
			cycles := uint64(report.LastSequenceNumber&0xFFFF0000) >> 16
			nr := uint64(report.LastSequenceNumber & 0x0000FFFF)
			highest := cycles*(0xFFFF+1) + nr
			//nolint:gosec // G115
			latestStats.RemoteInboundRTPStreamStats.PacketsReceived = highest - uint64(report.TotalLost) -
				uint64(latestStats.remoteInboundFirstSequenceNumber) + 1
		}

		// 更新丢包数和抖动
		latestStats.RemoteInboundRTPStreamStats.PacketsLost = int64(report.TotalLost)
		latestStats.RemoteInboundRTPStreamStats.Jitter = float64(report.Jitter) / r.clockRate

		// 计算往返时间（RTT）
		if report.Delay != 0 && report.LastSenderReport != 0 {
			for i := min(r.maxLastSenderReports, len(latestStats.lastSenderReports)) - 1; i >= 0; i-- {
				lastReport := latestStats.lastSenderReports[i]
				if (lastReport&0x0000FFFFFFFF0000)>>16 == uint64(report.LastSenderReport) {
					dlsr := time.Duration(float64(report.Delay) / 65536.0 * float64(time.Second))
					latestStats.RemoteInboundRTPStreamStats.RoundTripTime = (ts.Add(-dlsr)).Sub(ntp.ToTime(lastReport))
					latestStats.RemoteInboundRTPStreamStats.TotalRoundTripTime += latestStats.RemoteInboundRTPStreamStats.RoundTripTime
					latestStats.RemoteInboundRTPStreamStats.RoundTripTimeMeasurements++

					break
				}
			}
		}
		latestStats.FractionLost = float64(report.FractionLost) / 256.0
	}

	return latestStats
}

func (r *recorder) recordIncomingXR(latestStats internalStats, pkt *rtcp.ExtendedReport, ts time.Time) internalStats {
	for _, report := range pkt.Reports {
		if xr, ok := report.(*rtcp.DLRRReportBlock); ok {
			for _, xrReport := range xr.Reports {
				if xrReport.LastRR != 0 && xrReport.DLRR != 0 {
					for i := min(r.maxLastReceiverReferenceTimes, len(latestStats.lastReceiverReferenceTimes)) - 1; i >= 0; i-- {
						lastRR := latestStats.lastReceiverReferenceTimes[i]
						if (lastRR&0x0000FFFFFFFF0000)>>16 == uint64(xrReport.LastRR) {
							dlrr := time.Duration(float64(xrReport.DLRR) / 65536.0 * float64(time.Second))
							latestStats.RemoteOutboundRTPStreamStats.RoundTripTime = (ts.Add(-dlrr)).Sub(ntp.ToTime(lastRR))
							//nolint:lll
							latestStats.RemoteOutboundRTPStreamStats.TotalRoundTripTime += latestStats.RemoteOutboundRTPStreamStats.RoundTripTime
							latestStats.RemoteOutboundRTPStreamStats.RoundTripTimeMeasurements++
						}
					}
				}
			}
		}
	}

	return latestStats
}

// contains 检查切片是否包含指定元素
func contains(ls []uint32, e uint32) bool {
	return slices.Contains(ls, e)
}

// recordIncomingRTCP 记录传入的 RTCP 数据包的统计信息
func (r *recorder) recordIncomingRTCP(latestStats internalStats, incoming *incomingRTCP) internalStats {
	for _, pkt := range incoming.pkts {
		if !contains(pkt.DestinationSSRC(), r.ssrc) {
			r.logger.Debugf("skipping incoming RTCP pkt: %v", pkt)

			continue
		}
		switch pkt := pkt.(type) {
		case *rtcp.TransportLayerNack:
			latestStats.OutboundRTPStreamStats.NACKCount++
		case *rtcp.FullIntraRequest:
			latestStats.OutboundRTPStreamStats.FIRCount++
		case *rtcp.PictureLossIndication:
			latestStats.OutboundRTPStreamStats.PLICount++
		case *rtcp.ReceiverReport:
			latestStats = r.recordIncomingRR(latestStats, pkt, incoming.ts)
		case *rtcp.SenderReport:
			latestStats.RemoteOutboundRTPStreamStats.PacketsSent = uint64(pkt.PacketCount)
			latestStats.RemoteOutboundRTPStreamStats.BytesSent = uint64(pkt.OctetCount)
			latestStats.RemoteTimeStamp = ntp.ToTime(pkt.NTPTime)
			latestStats.ReportsSent++

		case *rtcp.ExtendedReport:
			return r.recordIncomingXR(latestStats, pkt, incoming.ts)
		}
	}

	return latestStats
}

// Start 启动记录器
func (r *recorder) Start() {
	atomic.StoreUint32(&r.running, 1)
}

// QueueIncomingRTP 将传入的 RTP 数据包加入队列以进行统计
func (r *recorder) QueueIncomingRTP(ts time.Time, buf []byte, attr interceptor.Attributes) {
	if atomic.LoadUint32(&r.running) == 0 {
		return
	}
	if attr == nil {
		attr = make(interceptor.Attributes)
	}
	header, err := attr.GetRTPHeader(buf)
	if err != nil {
		r.logger.Warnf("failed to get RTP Header, skipping incoming RTP packet in stats calculation: %v", err)

		return
	}
	hdr := header.Clone()
	r.ms.Lock()
	*r.latestStats = r.recordIncomingRTP(*r.latestStats, &incomingRTP{
		ts:         ts,
		header:     hdr,
		payloadLen: len(buf) - hdr.MarshalSize(),
		attr:       attr,
	})
	r.ms.Unlock()
}

// QueueIncomingRTCP 将传入的 RTCP 数据包加入队列以进行统计
func (r *recorder) QueueIncomingRTCP(ts time.Time, buf []byte, attr interceptor.Attributes) {
	if atomic.LoadUint32(&r.running) == 0 {
		return
	}
	if attr == nil {
		attr = make(interceptor.Attributes)
	}
	pkts, err := attr.GetRTCPPackets(buf)
	if err != nil {
		r.logger.Warnf("failed to get RTCP packets, skipping incoming RTCP packet in stats calculation: %v", err)

		return
	}
	r.ms.Lock()
	*r.latestStats = r.recordIncomingRTCP(*r.latestStats, &incomingRTCP{
		ts:   ts,
		pkts: pkts,
		attr: attr,
	})
	r.ms.Unlock()
}

// QueueOutgoingRTP 将传出的 RTP 数据包加入队列以进行统计
func (r *recorder) QueueOutgoingRTP(ts time.Time, header *rtp.Header, payload []byte, attr interceptor.Attributes) {
	if atomic.LoadUint32(&r.running) == 0 {
		return
	}
	hdr := header.Clone()
	r.ms.Lock()
	*r.latestStats = r.recordOutgoingRTP(*r.latestStats, &outgoingRTP{
		ts:         ts,
		header:     hdr,
		payloadLen: len(payload),
		attr:       attr,
	})
	r.ms.Unlock()
}

// QueueOutgoingRTCP 将传出的 RTCP 数据包加入队列以进行统计
func (r *recorder) QueueOutgoingRTCP(ts time.Time, pkts []rtcp.Packet, attr interceptor.Attributes) {
	if atomic.LoadUint32(&r.running) == 0 {
		return
	}
	r.ms.Lock()
	*r.latestStats = r.recordOutgoingRTCP(*r.latestStats, &outgoingRTCP{
		ts:   ts,
		pkts: pkts,
		attr: attr,
	})
	r.ms.Unlock()
}
