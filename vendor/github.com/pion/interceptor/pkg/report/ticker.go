// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package report

import "time"

// Ticker 是 *time.Ticker 的接口，用于与 SenderTicker 选项一起使用
// 这允许在测试中使用模拟的定时器
type Ticker interface {
	Ch() <-chan time.Time // 返回一个通道，用于接收定时器的时钟信号
	Stop()               // 停止定时器
}

// timeTicker 是 Ticker 接口的默认实现，包装了标准库的 time.Ticker
type timeTicker struct {
	*time.Ticker
}

// Ch 返回定时器的通道，用于接收定时器的时钟信号
func (t *timeTicker) Ch() <-chan time.Time {
	return t.C
}
