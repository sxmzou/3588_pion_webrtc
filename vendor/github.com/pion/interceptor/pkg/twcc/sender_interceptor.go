// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package twcc

import (
	"errors"
	"math/rand"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/logging"
	"github.com/pion/rtp"
)

// SenderInterceptorFactory 是 SenderInterceptor 的工厂
type SenderInterceptorFactory struct {
	opts []Option // 配置选项列表
}

var errClosed = errors.New("interceptor is closed")

// NewInterceptor 构造一个新的 SenderInterceptor
func (s *SenderInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	// 创建发送端拦截器实例并设置默认值
	senderInterceptor := &SenderInterceptor{
		log:        logging.NewDefaultLoggerFactory().NewLogger("twcc_sender_interceptor"),
		packetChan: make(chan packet),    // 用于接收数据包的通道
		close:      make(chan struct{}),  // 用于关闭的通道
		interval:   100 * time.Millisecond, // 反馈包发送间隔
		startTime:  time.Now(),           // 启动时间
	}

	// 应用用户提供的配置选项
	for _, opt := range s.opts {
		err := opt(senderInterceptor)
		if err != nil {
			return nil, err
		}
	}

	return senderInterceptor, nil
}

// NewSenderInterceptor 返回一个使用给定选项配置的新 SenderInterceptorFactory
func NewSenderInterceptor(opts ...Option) (*SenderInterceptorFactory, error) {
	return &SenderInterceptorFactory{opts: opts}, nil
}

// SenderInterceptor 发送传输级拥塞控制报告
// 基于以下规范：
// https://datatracker.ietf.org/doc/html/draft-holmer-rmcat-transport-wide-cc-extensions-01
// 这是 TWCC 的接收端组件，负责收集数据包信息并发送反馈
type SenderInterceptor struct {
	interceptor.NoOp

	log logging.LeveledLogger // 日志记录器

	m     sync.Mutex        // 互斥锁，保护共享状态
	wg    sync.WaitGroup    // 等待组，用于优雅关闭
	close chan struct{}     // 关闭信号通道

	interval  time.Duration // 反馈包发送间隔
	startTime time.Time     // 启动时间

	recorder   *Recorder     // TWCC 记录器，用于跟踪数据包
	packetChan chan packet   // 数据包通道，用于接收和记录
}

// Option 是用于配置 SenderInterceptor 的函数类型
type Option func(*SenderInterceptor) error

// SendInterval 设置拦截器发送新反馈报告的间隔
func SendInterval(interval time.Duration) Option {
	return func(s *SenderInterceptor) error {
		s.interval = interval
		return nil
	}
}

// BindRTCPWriter 允许修改发出的 RTCP 包
// 每个 PeerConnection 调用一次，返回的方法将在每个包批次时被调用一次
func (s *SenderInterceptor) BindRTCPWriter(writer interceptor.RTCPWriter) interceptor.RTCPWriter {
	s.m.Lock()
	defer s.m.Unlock()

	// 创建新的记录器，使用随机的 SSRC
	s.recorder = NewRecorder(rand.Uint32()) // #nosec

	// 如果已经关闭，直接返回原始 writer
	if s.isClosed() {
		return writer
	}

	// 增加等待组计数
	s.wg.Add(1)

	// 启动后台循环，定期发送反馈
	go s.loop(writer)

	return writer
}

// packet 表示一个接收到的 RTP 数据包及其相关信息
type packet struct {
	hdr            *rtp.Header
	sequenceNumber uint16
	arrivalTime    int64
	ssrc           uint32
}

// BindRemoteStream lets you modify any incoming RTP packets.
// It is called once for per RemoteStream. The returned method
// will be called once per rtp packet.
//
//nolint:cyclop
func (s *SenderInterceptor) BindRemoteStream(
	info *interceptor.StreamInfo, reader interceptor.RTPReader,
) interceptor.RTPReader {
	var hdrExtID uint8
	for _, e := range info.RTPHeaderExtensions {
		if e.URI == transportCCURI {
			hdrExtID = uint8(e.ID) //nolint:gosec // G115

			break
		}
	}
	if hdrExtID == 0 { // Don't try to read header extension if ID is 0, because 0 is an invalid extension ID
		return reader
	}

	return interceptor.RTPReaderFunc(
		func(buf []byte, attributes interceptor.Attributes) (int, interceptor.Attributes, error) {
			i, attr, err := reader.Read(buf, attributes)
			if err != nil {
				return 0, nil, err
			}

			if attr == nil {
				attr = make(interceptor.Attributes)
			}
			header, err := attr.GetRTPHeader(buf[:i])
			if err != nil {
				return 0, nil, err
			}
			var tccExt rtp.TransportCCExtension
			if ext := header.GetExtension(hdrExtID); ext != nil {
				err = tccExt.Unmarshal(ext)
				if err != nil {
					return 0, nil, err
				}

				p := packet{
					hdr:            header,
					sequenceNumber: tccExt.TransportSequence,
					arrivalTime:    time.Since(s.startTime).Microseconds(),
					ssrc:           info.SSRC,
				}
				select {
				case <-s.close:
					return 0, nil, errClosed
				case s.packetChan <- p:
				}
			}

			return i, attr, nil
		},
	)
}

// Close closes the interceptor.
func (s *SenderInterceptor) Close() error {
	defer s.wg.Wait()
	s.m.Lock()
	defer s.m.Unlock()

	if !s.isClosed() {
		close(s.close)
	}

	return nil
}

func (s *SenderInterceptor) isClosed() bool {
	select {
	case <-s.close:
		return true
	default:
		return false
	}
}

func (s *SenderInterceptor) loop(writer interceptor.RTCPWriter) {
	defer s.wg.Done()

	select {
	case <-s.close:
		return
	case p := <-s.packetChan:
		s.recorder.Record(p.ssrc, p.sequenceNumber, p.arrivalTime)
	}

	ticker := time.NewTicker(s.interval)
	for {
		select {
		case <-s.close:
			ticker.Stop()

			return
		case p := <-s.packetChan:
			s.recorder.Record(p.ssrc, p.sequenceNumber, p.arrivalTime)

		case <-ticker.C:
			// build and send twcc
			pkts := s.recorder.BuildFeedbackPacket()
			if len(pkts) == 0 {
				continue
			}
			if _, err := writer.Write(pkts, nil); err != nil {
				s.log.Error(err.Error())
			}
		}
	}
}
