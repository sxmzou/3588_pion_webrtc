// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

// Package stats 提供了一个用于记录 RTP/RTCP 流统计信息的拦截器
// 它可以收集发送和接收的数据包统计，包括数据包数量、字节数、时间戳等信息
package stats

import (
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// Option 是用于配置统计拦截器的函数类型
type Option func(*Interceptor) error

// SetRecorderFactory 设置用于为新流创建新统计记录器的工厂函数
func SetRecorderFactory(f RecorderFactory) Option {
	return func(i *Interceptor) error {
		i.RecorderFactory = f

		return nil
	}
}

// SetNowFunc 设置拦截器用于获取当前时间戳的函数
// 这主要用于测试，以便可以注入假时间
func SetNowFunc(now func() time.Time) Option {
	return func(i *Interceptor) error {
		i.now = now

		return nil
	}
}

// Getter 提供获取流的最新统计信息的方法
type Getter interface {
	Get(ssrc uint32) *Stats // 根据 SSRC 获取流的统计信息
}

// NewPeerConnectionCallback 是一个回调函数类型
// 在创建新的 PeerConnection 时接收新的 StatsGetter
type NewPeerConnectionCallback func(string, Getter)

// InterceptorFactory 是统计拦截器的工厂
type InterceptorFactory struct {
	opts              []Option                // 配置选项列表
	addPeerConnection NewPeerConnectionCallback // 新建 PeerConnection 时的回调
}

// NewInterceptor 创建一个新的 InterceptorFactory
func NewInterceptor(opts ...Option) (*InterceptorFactory, error) {
	return &InterceptorFactory{
		opts:              opts,
		addPeerConnection: nil,
	}, nil
}

// OnNewPeerConnection 设置在创建新的 PeerConnection 时调用的回调函数
func (r *InterceptorFactory) OnNewPeerConnection(cb NewPeerConnectionCallback) {
	r.addPeerConnection = cb
}

// NewInterceptor 创建一个新的统计拦截器实例
func (r *InterceptorFactory) NewInterceptor(id string) (interceptor.Interceptor, error) {
	// 创建拦截器实例并设置默认值
	interceptor := &Interceptor{
		NoOp: interceptor.NoOp{},
		now:  time.Now, // 默认使用系统时间
		lock: sync.Mutex{},
		// 默认的记录器工厂，创建基本的统计记录器
		RecorderFactory: func(ssrc uint32, clockRate float64) Recorder {
			return newRecorder(ssrc, clockRate)
		},
		recorders: map[uint32]Recorder{}, // 存储每个流的记录器
		wg:        sync.WaitGroup{},      // 用于优雅关闭
	}

	// 应用用户提供的配置选项
	for _, opt := range r.opts {
		if err := opt(interceptor); err != nil {
			return nil, err
		}
	}

	// 如果设置了回调，则调用它
	if r.addPeerConnection != nil {
		r.addPeerConnection(id, interceptor)
	}

	return interceptor, nil
}

// Recorder 定义了统计记录器的接口
type Recorder interface {
	QueueIncomingRTP(ts time.Time, buf []byte, attr interceptor.Attributes)   // 将传入的 RTP 数据包加入队列
	QueueIncomingRTCP(ts time.Time, buf []byte, attr interceptor.Attributes)  // 将传入的 RTCP 数据包加入队列
	QueueOutgoingRTP(ts time.Time, header *rtp.Header, payload []byte, attr interceptor.Attributes) // 将传出的 RTP 数据包加入队列
	QueueOutgoingRTCP(ts time.Time, pkts []rtcp.Packet, attr interceptor.Attributes) // 将传出的 RTCP 数据包加入队列
	GetStats() Stats // 获取当前统计信息
	Stop()           // 停止记录器
	Start()          // 启动记录器
}

// RecorderFactory 创建新的记录器供拦截器使用
type RecorderFactory func(ssrc uint32, clockRate float64) Recorder

// Interceptor 是收集流统计信息的拦截器
type Interceptor struct {
	interceptor.NoOp
	now             func() time.Time          // 获取当前时间的函数
	lock            sync.Mutex               // 保护并发访问的互斥锁
	RecorderFactory RecorderFactory          // 记录器工厂
	recorders       map[uint32]Recorder      // 存储每个 SSRC 对应的记录器
	wg              sync.WaitGroup          // 用于优雅关闭的等待组
}

// Get 返回指定 SSRC 的流的统计信息
func (r *Interceptor) Get(ssrc uint32) *Stats {
	r.lock.Lock()
	defer r.lock.Unlock()
	if rec, ok := r.recorders[ssrc]; ok {
		stats := rec.GetStats()

		return &stats
	}

	return nil
}

// getRecorder 获取或创建指定 SSRC 的记录器
func (r *Interceptor) getRecorder(ssrc uint32, clockRate float64) Recorder {
	r.lock.Lock()
	defer r.lock.Unlock()
	if rec, ok := r.recorders[ssrc]; ok {
		return rec
	}

	// 创建新的记录器
	rec := r.RecorderFactory(ssrc, clockRate)
	r.wg.Add(1)

	// 在新的 goroutine 中启动记录器
	go func() {
		defer r.wg.Done()
		rec.Start()
	}()

	r.recorders[ssrc] = rec

	return rec
}

// Close 关闭拦截器和关联的统计记录器
func (r *Interceptor) Close() error {
	defer r.wg.Wait() // 等待所有 goroutine 完成

	r.lock.Lock()
	defer r.lock.Unlock()

	// 停止所有记录器
	for _, r := range r.recorders {
		r.Stop()
	}

	return nil
}

// BindRTCPReader 允许修改传入的 RTCP 包
// 每个发送者/接收者调用一次，但将来可能会改变
// 返回的方法将在每个包批次时被调用一次
func (r *Interceptor) BindRTCPReader(reader interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(
		func(bytes []byte, attributes interceptor.Attributes) (int, interceptor.Attributes, error) {
			n, attattributes, err := reader.Read(bytes, attributes)
			if err != nil {
				return 0, attattributes, err
			}

			// 将 RTCP 包加入所有记录器的队列
			r.lock.Lock()
			for _, recorder := range r.recorders {
				recorder.QueueIncomingRTCP(r.now(), bytes[:n], attributes)
			}
			r.lock.Unlock()

			return n, attattributes, err
		},
	)
}

// BindRTCPWriter 允许修改发出的 RTCP 包
// 每个 PeerConnection 调用一次，返回的方法将在每个包批次时被调用一次
func (r *Interceptor) BindRTCPWriter(writer interceptor.RTCPWriter) interceptor.RTCPWriter {
	return interceptor.RTCPWriterFunc(func(pkts []rtcp.Packet, attributes interceptor.Attributes) (int, error) {
		// 将 RTCP 包加入所有记录器的队列
		r.lock.Lock()
		for _, recorder := range r.recorders {
			recorder.QueueOutgoingRTCP(r.now(), pkts, attributes)
		}
		r.lock.Unlock()

		return writer.Write(pkts, attributes)
	})
}

// BindLocalStream 允许修改发出的 RTP 包
// 每个 LocalStream 调用一次，返回的方法将在每个 RTP 数据包时被调用一次
func (r *Interceptor) BindLocalStream(
	info *interceptor.StreamInfo, writer interceptor.RTPWriter,
) interceptor.RTPWriter {
	recorder := r.getRecorder(info.SSRC, float64(info.ClockRate))

	return interceptor.RTPWriterFunc(
		func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
			// 将 RTP 包加入记录器的队列
			recorder.QueueOutgoingRTP(r.now(), header, payload, attributes)

			return writer.Write(header, payload, attributes)
		},
	)
}

// BindRemoteStream 允许修改传入的 RTP 包
// 每个 RemoteStream 调用一次，返回的方法将在每个 RTP 数据包时被调用一次
func (r *Interceptor) BindRemoteStream(
	info *interceptor.StreamInfo, reader interceptor.RTPReader,
) interceptor.RTPReader {
	recorder := r.getRecorder(info.SSRC, float64(info.ClockRate))

	return interceptor.RTPReaderFunc(
		func(bytes []byte, attributes interceptor.Attributes) (int, interceptor.Attributes, error) {
			n, attributes, err := reader.Read(bytes, attributes)
			if err != nil {
				return 0, nil, err
			}

			// 将 RTP 包加入记录器的队列
			recorder.QueueIncomingRTP(r.now(), bytes[:n], attributes)

			return n, attributes, nil
		},
	)
}
