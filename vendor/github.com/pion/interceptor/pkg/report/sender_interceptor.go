// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package report

import (
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/logging"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// TickerFactory 是用于创建定时器的工厂函数
type TickerFactory func(d time.Duration) Ticker

// SenderInterceptorFactory 是 SenderInterceptor 的工厂
type SenderInterceptorFactory struct {
	opts []SenderOption // 发送者报告的配置选项列表
}

// NewInterceptor 构造一个新的 SenderInterceptor 实例
func (s *SenderInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	// 创建发送者拦截器实例并设置默认值
	senderInterceptor := &SenderInterceptor{
		interval: 1 * time.Second, // 默认每秒发送一次发送者报告
		now:      time.Now,        // 获取当前时间的函数，便于测试
		newTicker: func(d time.Duration) Ticker {
			return &timeTicker{time.NewTicker(d)}
		},
		log:   logging.NewDefaultLoggerFactory().NewLogger("sender_interceptor"),
		close: make(chan struct{}),
	}

	// 应用用户提供的配置选项
	for _, opt := range s.opts {
		if err := opt(senderInterceptor); err != nil {
			return nil, err
		}
	}

	return senderInterceptor, nil
}

// NewSenderInterceptor 返回一个新的 SenderInterceptorFactory
func NewSenderInterceptor(opts ...SenderOption) (*SenderInterceptorFactory, error) {
	return &SenderInterceptorFactory{opts}, nil
}

// SenderInterceptor 拦截器生成发送者报告
// 发送者报告包含关于传输质量的统计信息，如发送包数、字节数、时间戳等
type SenderInterceptor struct {
	interceptor.NoOp
	interval  time.Duration        // 发送发送者报告的时间间隔
	now       func() time.Time     // 获取当前时间的函数，便于测试
	newTicker TickerFactory        // 定时器工厂函数
	streams   sync.Map            // 存储所有流信息的映射表，使用并发安全的 Map
	log       logging.LeveledLogger // 日志记录器
	m         sync.Mutex          // 互斥锁，保护共享状态
	wg        sync.WaitGroup     // 等待组，用于优雅关闭
	close     chan struct{}       // 关闭信号通道
	started   chan struct{}       // 启动完成信号通道（主要用于测试）

	useLatestPacket bool           // 是否使用最新数据包的时间戳
}

// isClosed 检查拦截器是否已关闭
func (s *SenderInterceptor) isClosed() bool {
	select {
	case <-s.close:
		return true
	default:
		return false
	}
}

// Close 关闭拦截器，等待所有 goroutine 完成
func (s *SenderInterceptor) Close() error {
	defer s.wg.Wait() // 等待所有 goroutine 完成
	s.m.Lock()
	defer s.m.Unlock()

	if !s.isClosed() {
		close(s.close) // 发送关闭信号
	}

	return nil
}

// BindRTCPWriter 允许修改发出的 RTCP 包
// 每个 PeerConnection 调用一次，返回的方法将在每个包批次时被调用一次
func (s *SenderInterceptor) BindRTCPWriter(writer interceptor.RTCPWriter) interceptor.RTCPWriter {
	s.m.Lock()
	defer s.m.Unlock()

	if s.isClosed() {
		return writer
	}

	s.wg.Add(1) // 增加等待组计数

	// 启动后台循环，定期发送发送者报告
	go s.loop(writer)

	return writer
}

// loop 是后台循环，定期生成并发送发送者报告
func (s *SenderInterceptor) loop(rtcpWriter interceptor.RTCPWriter) {
	defer s.wg.Done()

	ticker := s.newTicker(s.interval)
	defer ticker.Stop()
	if s.started != nil {
		// 这允许我们在测试中同步以知道循环是否已经开始
		// 只有在 started 被初始化时才会发生，这在非测试中不应该出现
		close(s.started)
	}

	for {
		select {
		case <-ticker.Ch():
			now := s.now()
			// 遍历所有流，为每个流生成并发送发送者报告
			s.streams.Range(func(_, value any) bool {
				if stream, ok := value.(*senderStream); !ok {
					s.log.Warnf("failed to cast SenderInterceptor stream")
				} else if _, err := rtcpWriter.Write(
					[]rtcp.Packet{stream.generateReport(now)}, interceptor.Attributes{},
				); err != nil {
					s.log.Warnf("failed sending: %+v", err)
				}

				return true
			})

		case <-s.close:
			return
		}
	}
}

// BindLocalStream 允许修改发出的 RTP 包
// 每个 LocalStream 调用一次，返回的方法将在每个 RTP 数据包时被调用一次
func (s *SenderInterceptor) BindLocalStream(
	info *interceptor.StreamInfo, writer interceptor.RTPWriter,
) interceptor.RTPWriter {
	// 为每个流创建新的发送者流实例
	stream := newSenderStream(info.SSRC, info.ClockRate, s.useLatestPacket)
	s.streams.Store(info.SSRC, stream)

	return interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, a interceptor.Attributes) (int, error) {
		// 处理 RTP 数据包，收集统计信息
		stream.processRTP(s.now(), header, payload)

		return writer.Write(header, payload, a)
	})
}

// UnbindLocalStream 在流被移除时调用，用于清理与该流相关的数据
func (s *SenderInterceptor) UnbindLocalStream(info *interceptor.StreamInfo) {
	s.streams.Delete(info.SSRC)
}
