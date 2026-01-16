// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package stats

import (
	"fmt"
	"time"
)

// SentRTPStreamStats 包含 RTP 流的通用发送者统计信息
type SentRTPStreamStats struct {
	PacketsSent uint64 // 发送的数据包总数
	BytesSent   uint64 // 发送的总字节数（包括头部和载荷）
}

// String 返回 SentRTPStreamStats 的字符串表示
func (s SentRTPStreamStats) String() string {
	out := fmt.Sprintf("\tPacketsSent: %v\n", s.PacketsSent)
	out += fmt.Sprintf("\tBytesSent: %v\n", s.BytesSent)

	return out
}

// OutboundRTPStreamStats 包含出站 RTP 流的统计信息
type OutboundRTPStreamStats struct {
	SentRTPStreamStats

	HeaderBytesSent uint64 // 发送的 RTP 头部字节数
	NACKCount       uint32 // 发送的 NACK（Negative Acknowledgment）数
	FIRCount        uint32 // 发送的 FIR（Full Intra Request）请求数
	PLICount        uint32 // 发送的 PLI（Picture Loss Indication）指示数
}

// String 返回 OutboundRTPStreamStats 的字符串表示
func (s OutboundRTPStreamStats) String() string {
	out := "OutboundRTPStreamStats\n"
	out += s.SentRTPStreamStats.String()
	out += fmt.Sprintf("\tHeaderBytesSent: %v\n", s.HeaderBytesSent)
	out += fmt.Sprintf("\tNACKCount: %v\n", s.NACKCount)
	out += fmt.Sprintf("\tFIRCount: %v\n", s.FIRCount)
	out += fmt.Sprintf("\tPLICount: %v\n", s.PLICount)

	return out
}

// RemoteOutboundRTPStreamStats 包含远程对等方的出站 RTP 流的统计信息
// 这些统计信息是从远程对等方发送的发送者报告中获取的
type RemoteOutboundRTPStreamStats struct {
	SentRTPStreamStats

	RemoteTimeStamp           time.Time     // 远程对等方的时间戳
	ReportsSent               uint64        // 发送的发送者报告数量
	RoundTripTime             time.Duration // 最后一次往返时间测量值
	TotalRoundTripTime        time.Duration // 累计的往返时间总和
	RoundTripTimeMeasurements uint64        // 往返时间测量次数
}

// String 返回 RemoteOutboundRTPStreamStats 的字符串表示
func (s RemoteOutboundRTPStreamStats) String() string {
	out := "RemoteOutboundRTPStreamStats:\n"
	out += s.SentRTPStreamStats.String()
	out += fmt.Sprintf("\tRemoteTimeStamp: %v\n", s.RemoteTimeStamp)
	out += fmt.Sprintf("\tReportsSent: %v\n", s.ReportsSent)
	out += fmt.Sprintf("\tRoundTripTime: %v\n", s.RoundTripTime)
	out += fmt.Sprintf("\tTotalRoundTripTime: %v\n", s.TotalRoundTripTime)
	out += fmt.Sprintf("\tRoundTripTimeMeasurements: %v\n", s.RoundTripTimeMeasurements)

	return out
}
