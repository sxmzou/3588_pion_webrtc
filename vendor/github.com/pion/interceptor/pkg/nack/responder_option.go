// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package nack

import (
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/internal/rtpbuffer"
	"github.com/pion/logging"
)

// ResponderOption 是用于配置 ResponderInterceptor 的函数类型
// 通过这些选项可以定制 NACK 响应器的行为
type ResponderOption func(s *ResponderInterceptor) error

// ResponderSize 设置拦截器的 RTP 包缓冲区大小
// 大小必须是 2 的幂：1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384, 32768
// 这个大小决定了可以缓存用于重传的 RTP 包的数量
func ResponderSize(size uint16) ResponderOption {
	return func(r *ResponderInterceptor) error {
		r.size = size

		return nil
	}
}

// ResponderLog 为拦截器设置日志记录器
// 用于记录 NACK 响应相关的调试和错误信息
func ResponderLog(log logging.LeveledLogger) ResponderOption {
	return func(r *ResponderInterceptor) error {
		r.log = log

		return nil
	}
}

// DisableCopy 禁用 RTP 包的复制操作
// 只有在你确定不会重用已发送包的底层缓冲区时才应该使用此选项
// 使用此选项可以提高性能，但需要确保包缓冲区在重传前不会被修改
func DisableCopy() ResponderOption {
	return func(s *ResponderInterceptor) error {
		s.packetFactory = &rtpbuffer.PacketFactoryNoOp{}

		return nil
	}
}

// ResponderStreamsFilter 设置响应器的流过滤器
// 用于决定哪些本地流应该启用 NACK 响应功能
// 可以根据流的属性（如编解码器、SSRC 等）进行过滤
func ResponderStreamsFilter(filter func(info *interceptor.StreamInfo) bool) ResponderOption {
	return func(r *ResponderInterceptor) error {
		r.streamsFilter = filter

		return nil
	}
}
