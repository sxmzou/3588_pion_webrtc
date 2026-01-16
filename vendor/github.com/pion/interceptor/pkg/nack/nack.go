// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

// Package nack 提供了实现否定确认（NACK）发送和接收的拦截器
// NACK (Negative Acknowledgement) 是 RTP/RTCP 的一种机制，用于请求重传丢失的数据包
// 当接收方检测到数据包丢失时，会发送 NACK 消息给发送方，请求重传特定序列号的数据包
package nack

import "github.com/pion/interceptor"

// streamSupportNack 检查流是否支持 NACK 机制
// 通过检查流的 RTCP 反馈配置来判断是否支持 NACK
func streamSupportNack(info *interceptor.StreamInfo) bool {
	for _, fb := range info.RTCPFeedback {
		// 查找类型为 "nack" 且没有参数的反馈机制
		// 这是标准 NACK 的标识
		if fb.Type == "nack" && fb.Parameter == "" {
			return true
		}
	}

	return false
}
