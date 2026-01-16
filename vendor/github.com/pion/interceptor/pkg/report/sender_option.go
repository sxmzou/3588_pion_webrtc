// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package report

import (
	"time"

	"github.com/pion/logging"
)

// SenderOption 是用于配置 SenderInterceptor 的函数类型
type SenderOption func(r *SenderInterceptor) error

// SenderLog 为拦截器设置日志记录器
func SenderLog(log logging.LeveledLogger) SenderOption {
	return func(r *SenderInterceptor) error {
		r.log = log

		return nil
	}
}

// SenderInterval 设置拦截器发送发送者报告的时间间隔
func SenderInterval(interval time.Duration) SenderOption {
	return func(r *SenderInterceptor) error {
		r.interval = interval

		return nil
	}
}

// SenderNow 设置一个替代 time.Now 函数的函数（主要用于测试）
func SenderNow(f func() time.Time) SenderOption {
	return func(r *SenderInterceptor) error {
		r.now = f

		return nil
	}
}

// SenderTicker 设置一个替代 time.NewTicker 函数的工厂函数
func SenderTicker(f TickerFactory) SenderOption {
	return func(r *SenderInterceptor) error {
		r.newTicker = f

		return nil
	}
}

// SenderUseLatestPacket 设置拦截器始终使用最新的数据包，即使它看起来是乱序的
func SenderUseLatestPacket() SenderOption {
	return func(r *SenderInterceptor) error {
		r.useLatestPacket = true

		return nil
	}
}

// enableStartTracker 用于测试中同步 loop() 是否已经开始，
// 以及是否可以安全地向定时器发送时钟信号
func enableStartTracking(startedCh chan struct{}) SenderOption {
	return func(r *SenderInterceptor) error {
		r.started = startedCh

		return nil
	}
}
