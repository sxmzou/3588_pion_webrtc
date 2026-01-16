// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package stats

import (
	"fmt"
	"time"
)

// ReceivedRTPStreamStats 包含 RTP 流的通用接收者统计信息
type ReceivedRTPStreamStats struct {
	PacketsReceived uint64 // 接收到的数据包总数
	PacketsLost     int64  // 丢失的数据包数（可以为负值，表示重复包）
	Jitter          float64 // 延迟抖动（以时间单位为单位）
}

// String 返回 ReceivedRTPStreamStats 的字符串表示
func (s ReceivedRTPStreamStats) String() string {
	out := fmt.Sprintf("\tPacketsReceived: %v\n", s.PacketsReceived)
	out += fmt.Sprintf("\tPacketsLost: %v\n", s.PacketsLost)
	out += fmt.Sprintf("\tJitter: %v\n", s.Jitter)

	return out
}

// InboundRTPStreamStats 包含入站 RTP 流的统计信息
type InboundRTPStreamStats struct {
	ReceivedRTPStreamStats

	LastPacketReceivedTimestamp time.Time // 最后一个数据包的接收时间戳
	HeaderBytesReceived         uint64    // 接收到的 RTP 头部字节数
	BytesReceived               uint64    // 接收到的总字节数（包括头部和载荷）
	FIRCount                    uint32    // 接收到的 FIR（Full Intra Request）请求数
	PLICount                    uint32    // 接收到的 PLI（Picture Loss Indication）指示数
	NACKCount                   uint32    // 接收到的 NACK（Negative Acknowledgment）数
}

// String 返回 InboundRTPStreamStats 的字符串表示
func (s InboundRTPStreamStats) String() string {
	out := "InboundRTPStreamStats:\n"
	out += s.ReceivedRTPStreamStats.String()
	out += fmt.Sprintf("\tLastPacketReceivedTimestamp: %v\n", s.LastPacketReceivedTimestamp)
	out += fmt.Sprintf("\tHeaderBytesReceived: %v\n", s.HeaderBytesReceived)
	out += fmt.Sprintf("\tBytesReceived: %v\n", s.BytesReceived)
	out += fmt.Sprintf("\tFIRCount: %v\n", s.FIRCount)
	out += fmt.Sprintf("\tPLICount: %v\n", s.PLICount)
	out += fmt.Sprintf("\tNACKCount: %v\n", s.NACKCount)

	return out
}

// RemoteInboundRTPStreamStats 包含远程对等方的入站 RTP 流的统计信息
// 这些统计信息是从远程对等方发送的接收者报告中获取的
type RemoteInboundRTPStreamStats struct {
	ReceivedRTPStreamStats

	RoundTripTime             time.Duration // 最后一次往返时间测量值
	TotalRoundTripTime        time.Duration // 累计的往返时间总和
	FractionLost              float64       // 丢包率（以 0-1 范围表示）
	RoundTripTimeMeasurements uint64         // 往返时间测量次数
}

// String 返回 RemoteInboundRTPStreamStats 的字符串表示
func (s RemoteInboundRTPStreamStats) String() string {
	out := "RemoteInboundRTPStreamStats:\n"
	out += s.ReceivedRTPStreamStats.String()
	out += fmt.Sprintf("\tRoundTripTime: %v\n", s.RoundTripTime)
	out += fmt.Sprintf("\tTotalRoundTripTime: %v\n", s.TotalRoundTripTime)
	out += fmt.Sprintf("\tFractionLost: %v\n", s.FractionLost)
	out += fmt.Sprintf("\tRoundTripTimeMeasurements: %v\n", s.RoundTripTimeMeasurements)

	return out
}
