// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package nack

import (
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/logging"
)

// GeneratorOption 是用于配置 GeneratorInterceptor 的函数类型
// 通过这些选项可以定制 NACK 生成器的行为
type GeneratorOption func(r *GeneratorInterceptor) error

// GeneratorSize 设置拦截器的缓冲区大小
// 大小必须是 2 的幂：64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384, 32768
// 这个大小决定了可以跟踪的 RTP 包的数量
func GeneratorSize(size uint16) GeneratorOption {
	return func(r *GeneratorInterceptor) error {
		r.size = size
		return nil
	}
}

// GeneratorSkipLastN 设置在生成 NACK 请求时要忽略的包数量
// 这会忽略最后接收到的 N 个包之前的 n-1 个包
// 通常用于避免对可能还在传输中的包发送 NACK
func GeneratorSkipLastN(skipLastN uint16) GeneratorOption {
	return func(r *GeneratorInterceptor) error {
		r.skipLastN = skipLastN
		return nil
	}
}

// GeneratorMaxNacksPerPacket 设置每个丢失包的最大 NACK 发送次数
// 例如，如果设置为 2，一个丢失的包最多只会被 NACK 两次
// 如果设置为 0（默认值），NACK 次数无限制
func GeneratorMaxNacksPerPacket(maxNacks uint16) GeneratorOption {
	return func(r *GeneratorInterceptor) error {
		r.maxNacksPerPacket = maxNacks
		return nil
	}
}

// GeneratorLog 为拦截器设置日志记录器
// 用于记录 NACK 相关的调试和错误信息
func GeneratorLog(log logging.LeveledLogger) GeneratorOption {
	return func(r *GeneratorInterceptor) error {
		r.log = log
		return nil
	}
}

// GeneratorInterval 设置 NACK 发送间隔
// 控制检查丢失包并发送 NACK 消息的频率
// 较短的间隔可以更快地响应丢包，但会增加开销
func GeneratorInterval(interval time.Duration) GeneratorOption {
	return func(r *GeneratorInterceptor) error {
		r.interval = interval
		return nil
	}
}

// GeneratorStreamsFilter 设置生成器的流过滤器
// 用于决定哪些流应该启用 NACK 功能
// 可以根据流的属性（如编解码器、SSRC 等）进行过滤
func GeneratorStreamsFilter(filter func(info *interceptor.StreamInfo) bool) GeneratorOption {
	return func(r *GeneratorInterceptor) error {
		r.streamsFilter = filter
		return nil
	}
}
