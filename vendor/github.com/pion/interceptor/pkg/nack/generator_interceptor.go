// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package nack

import (
	"math/rand"
	"slices"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/logging"
	"github.com/pion/rtcp"
)

// GeneratorInterceptorFactory 是 GeneratorInterceptor 的工厂类
// 用于创建 NACK 生成器拦截器实例
type GeneratorInterceptorFactory struct {
	opts []GeneratorOption // 配置选项列表
}

// NewInterceptor constructs a new ReceiverInterceptor.
func (g *GeneratorInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	generatorInterceptor := &GeneratorInterceptor{
		streamsFilter:     streamSupportNack,              // 检查流是否支持 NACK 的函数
		size:              512,                            // 接收日志的缓冲区大小（包数量）
		skipLastN:         0,                              // 跳过最后 N 个包（不发送 NACK）
		maxNacksPerPacket: 0,                              // 每个 RTCP 包中最大 NACK 数量（0=无限制）
		interval:          time.Millisecond * 100,         // NACK 发送间隔
		receiveLogs:       map[uint32]*receiveLog{},       // 按 SSRC 存储接收日志
		nackCountLogs:     map[uint32]map[uint16]uint16{}, // 记录每个包的 NACK 次数
		close:             make(chan struct{}),            // 关闭信号通道
		log:               logging.NewDefaultLoggerFactory().NewLogger("nack_generator"),
	}

	// 应用配置选项
	for _, opt := range g.opts {
		if err := opt(generatorInterceptor); err != nil {
			return nil, err
		}
	}

	// 验证接收日志大小是否有效
	if _, err := newReceiveLog(generatorInterceptor.size); err != nil {
		return nil, err
	}

	return generatorInterceptor, nil
}

// GeneratorInterceptor 拦截器生成 NACK 反馈消息
// 当检测到 RTP 包丢失时，会生成并发送 NACK 消息请求重传
type GeneratorInterceptor struct {
	interceptor.NoOp
	streamsFilter     func(info *interceptor.StreamInfo) bool // 流过滤器函数
	size              uint16                                  // 接收日志大小
	skipLastN         uint16                                  // 跳过最后 N 个包
	maxNacksPerPacket uint16                                  // 每个 RTCP 包的最大 NACK 数量
	interval          time.Duration                           // NACK 发送间隔
	m                 sync.Mutex                              // 保护 close 字段的互斥锁
	wg                sync.WaitGroup                          // 等待组，用于优雅关闭
	close             chan struct{}                           // 关闭信号通道
	log               logging.LeveledLogger                   // 日志记录器
	nackCountLogs     map[uint32]map[uint16]uint16            // 记录 NACK 计数

	receiveLogs   map[uint32]*receiveLog // 按 SSRC 存储的接收日志
	receiveLogsMu sync.Mutex             // 保护 receiveLogs 的互斥锁

}

// NewGeneratorInterceptor 创建一个新的 GeneratorInterceptorFactory
// 可接受配置选项来定制 NACK 生成器的行为
func NewGeneratorInterceptor(opts ...GeneratorOption) (*GeneratorInterceptorFactory, error) {
	return &GeneratorInterceptorFactory{opts}, nil
}

// BindRTCPWriter 绑定 RTCP 写入器，允许修改发出的 RTCP 包
// 每个 PeerConnection 调用一次，返回的方法将在每个 RTCP 包批次时被调用
// 这里启动一个 goroutine 来定期发送 NACK 消息
func (n *GeneratorInterceptor) BindRTCPWriter(writer interceptor.RTCPWriter) interceptor.RTCPWriter {
	n.m.Lock()
	defer n.m.Unlock()

	if n.isClosed() {
		return writer
	}

	// 启动 NACK 发送循环
	n.wg.Add(1)
	go n.loop(writer)

	return writer
}

// BindRemoteStream 绑定远程流，允许修改传入的 RTP 包
// 每个远程流调用一次，返回的方法将在每个 RTP 包时被调用
// 为支持 NACK 的流创建接收日志来跟踪包的接收情况
func (n *GeneratorInterceptor) BindRemoteStream(
	info *interceptor.StreamInfo, reader interceptor.RTPReader,
) interceptor.RTPReader {
	// 检查流是否支持 NACK
	if !n.streamsFilter(info) {
		return reader
	}

	// 为该流创建接收日志（错误已在 NewGeneratorInterceptor 中检查）
	receiveLog, _ := newReceiveLog(n.size)
	n.receiveLogsMu.Lock()
	n.receiveLogs[info.SSRC] = receiveLog
	n.receiveLogsMu.Unlock()

	// 返回一个新的 RTP 读取器函数，用于处理传入的 RTP 包
	return interceptor.RTPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		i, attr, err := reader.Read(b, a)
		if err != nil {
			return 0, nil, err
		}

		// 确保属性存在
		if attr == nil {
			attr = make(interceptor.Attributes)
		}
		// 从属性中获取 RTP 头部
		header, err := attr.GetRTPHeader(b[:i])
		if err != nil {
			return 0, nil, err
		}
		// 将序列号添加到接收日志中
		receiveLog.add(header.SequenceNumber)

		return i, attr, nil
	})
}

// UnbindRemoteStream 当流被移除时调用
// 用于清理与该流相关的数据（如接收日志）
func (n *GeneratorInterceptor) UnbindRemoteStream(info *interceptor.StreamInfo) {
	n.receiveLogsMu.Lock()
	delete(n.receiveLogs, info.SSRC)
	n.receiveLogsMu.Unlock()
}

// Close 关闭拦截器，停止所有相关 goroutine
func (n *GeneratorInterceptor) Close() error {
	// 等待所有 goroutine 完成
	defer n.wg.Wait()
	n.m.Lock()
	defer n.m.Unlock()

	if !n.isClosed() {
		close(n.close)
	}

	return nil
}

// nolint:gocognit,cyclop
func (n *GeneratorInterceptor) loop(rtcpWriter interceptor.RTCPWriter) {
	defer n.wg.Done()

	senderSSRC := rand.Uint32() // #nosec

	missingPacketSeqNums := make([]uint16, n.size)
	filteredMissingPacket := make([]uint16, n.size)

	ticker := time.NewTicker(n.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			func() {
				n.receiveLogsMu.Lock()
				defer n.receiveLogsMu.Unlock()

				for ssrc, receiveLog := range n.receiveLogs {
					missing := receiveLog.missingSeqNumbers(n.skipLastN, missingPacketSeqNums)

					if len(missing) == 0 || n.nackCountLogs[ssrc] == nil {
						n.nackCountLogs[ssrc] = map[uint16]uint16{}
					}
					if len(missing) == 0 {
						continue
					}

					nack := &rtcp.TransportLayerNack{} // nolint:ineffassign,wastedassign

					c := 0 // nolint:varnamelen,
					if n.maxNacksPerPacket > 0 {
						for _, missingSeq := range missing {
							if n.nackCountLogs[ssrc][missingSeq] < n.maxNacksPerPacket {
								filteredMissingPacket[c] = missingSeq
								c++
							}
							n.nackCountLogs[ssrc][missingSeq]++
						}

						if c == 0 {
							continue
						}

						nack = &rtcp.TransportLayerNack{
							SenderSSRC: senderSSRC,
							MediaSSRC:  ssrc,
							Nacks:      rtcp.NackPairsFromSequenceNumbers(filteredMissingPacket[:c]),
						}
					} else {
						nack = &rtcp.TransportLayerNack{
							SenderSSRC: senderSSRC,
							MediaSSRC:  ssrc,
							Nacks:      rtcp.NackPairsFromSequenceNumbers(missing),
						}
					}

					for nackSeq := range n.nackCountLogs[ssrc] {
						isMissing := slices.Contains(missing, nackSeq)
						if !isMissing {
							delete(n.nackCountLogs[ssrc], nackSeq)
						}
					}

					if _, err := rtcpWriter.Write([]rtcp.Packet{nack}, interceptor.Attributes{}); err != nil {
						n.log.Warnf("failed sending nack: %+v", err)
					}
				}
			}()
		case <-n.close:
			return
		}
	}
}

func (n *GeneratorInterceptor) isClosed() bool {
	select {
	case <-n.close:
		return true
	default:
		return false
	}
}
