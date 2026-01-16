// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package report

import (
	"time"

	"github.com/pion/logging"
)

// ReceiverOption 是用于配置 ReceiverInterceptor 的函数类型
type ReceiverOption func(r *ReceiverInterceptor) error

// ReceiverLog 为拦截器设置日志记录器
func ReceiverLog(log logging.LeveledLogger) ReceiverOption {
	return func(r *ReceiverInterceptor) error {
		r.log = log

		return nil
	}
}

// ReceiverInterval 设置拦截器发送接收者报告的时间间隔
func ReceiverInterval(interval time.Duration) ReceiverOption {
	return func(r *ReceiverInterceptor) error {
		r.interval = interval

		return nil
	}
}

// ReceiverNow 设置一个替代 time.Now 函数的函数（主要用于测试）
func ReceiverNow(f func() time.Time) ReceiverOption {
	return func(r *ReceiverInterceptor) error {
		r.now = f

		return nil
	}
}
